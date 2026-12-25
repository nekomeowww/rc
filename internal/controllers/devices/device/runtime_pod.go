/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package devicectrl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func desiredState(dev *devicesv1alpha1.Device) devicesv1alpha1.DeviceDesiredState {
	if dev.Spec.DesiredState == "" {
		return devicesv1alpha1.DeviceDesiredStateRunning
	}

	return dev.Spec.DesiredState
}

// RuntimePhase owns RuntimeReady: the Device Pod and its guest.
type RuntimePhase struct {
	newLifecycleClient func(podIP, token string) (LifecycleClient, error)
}

// NewRuntimePhaseParams are the dependencies of RuntimePhase.
type NewRuntimePhaseParams struct {
	// NewLifecycleClient opens the lifecycle client of a Device Pod.
	NewLifecycleClient func(podIP, token string) (LifecycleClient, error)
}

// NewRuntimePhase returns the constructor of RuntimePhase.
func NewRuntimePhase() func(params NewRuntimePhaseParams) (*RuntimePhase, error) {
	return func(params NewRuntimePhaseParams) (*RuntimePhase, error) {
		return &RuntimePhase{
			newLifecycleClient: params.NewLifecycleClient,
		}, nil
	}
}

// Observe reports the Device Pod from the cache. Only the act step
// asks the guest; until then a Ready Pod keeps what status last recorded.
func (p *RuntimePhase) Observe(run *pass) (reconcilex.Observation, error) {
	run.runtimeObserved = run.runtimeObservation()

	return run.runtimeObserved, nil
}

func (s *pass) runtimeObservation() reconcilex.Observation {
	dev := s.Object()
	pod := s.pod

	if pod != nil {
		dev.Status.RuntimePodName = pod.Name
		dev.Status.RuntimePodIP = pod.Status.PodIP
	}

	switch {
	case desiredState(dev) == devicesv1alpha1.DeviceDesiredStateSuspended:
		if pod != nil || s.oldPod != nil {
			return reconcilex.Unhealthy(reasonSuspending, "Suspending Device")
		}

		return reconcilex.Unhealthy(reasonSuspended, "Device is suspended")
	case pod == nil && s.claimInFlight != "":
		return reconcilex.Unknown(reasonClaimInFlight, "Waiting for the cache to show warm Pod %s as claimed", s.claimInFlight)
	case pod == nil && s.oldPod != nil:
		return reconcilex.Unhealthy(reasonPodTerminating, "Waiting for Device Pod %s to terminate", s.oldPod.Name)
	case pod == nil:
		return reconcilex.Unhealthy(reasonPodMissing, "Device has no Pod")
	case !conditions.IsPodReady(pod):
		if msg, unschedulable := conditions.PodUnschedulable(pod); unschedulable {
			return reconcilex.Unhealthy(corev1.PodReasonUnschedulable, "%s", msg)
		}

		if failure := deviceobj.DescribeModuleFailure(pod); failure != "" {
			return reconcilex.Unhealthy(reasonPodNotReady, "Waiting for Device Pod to become Ready: %s", failure)
		}

		return reconcilex.Unhealthy(reasonPodNotReady, "Waiting for Device Pod to become Ready")
	case desiredState(dev) == devicesv1alpha1.DeviceDesiredStatePaused && dev.Status.Phase == devicesv1alpha1.DevicePhasePaused:
		return reconcilex.Healthy(reasonPaused, "Device is paused at ~0%% CPU")
	case dev.Status.Phase == devicesv1alpha1.DevicePhaseRunning:
		return reconcilex.Healthy(reasonRunning, "Device runtime is Ready")
	default:
		return reconcilex.Unhealthy(reasonBooting, "Waiting for Device guest")
	}
}

// Blocked keeps status.phase meaningful while RuntimeReady cannot act; see
// runtimeBlocked.
func (p *RuntimePhase) Blocked(s *pass, need metav1.Condition) reconcilex.Observation {
	return runtimeBlocked(s, need)
}

// runtimeBlocked keeps status.phase meaningful while RuntimeReady cannot
// act. A Device that has a Pod keeps it as it is (ADR 0016 Hold). A Device
// without one that cannot be planned is Failed (ADR 0016 Block).
func runtimeBlocked(s *pass, need metav1.Condition) reconcilex.Observation {
	dev := s.Object()

	switch {
	case s.pod != nil || s.oldPod != nil:
	case desiredState(dev) == devicesv1alpha1.DeviceDesiredStateSuspended:
		dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspended

		return reconcilex.Unhealthy(reasonSuspended, "Device is suspended")
	case s.definition == nil || s.rejection != nil:
		dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
	case dev.Status.Phase == "" || dev.Status.Phase == devicesv1alpha1.DevicePhaseFailed:
		dev.Status.Phase = devicesv1alpha1.DevicePhaseProvisioning
	}

	if need.Message == "" {
		return reconcilex.Unhealthy(reconcilex.ReasonBlocked, "Waiting for %s", need.Type)
	}

	return reconcilex.Unhealthy(reconcilex.ReasonBlocked, "Waiting for %s: %s", need.Type, need.Message)
}

// Act moves the Device Pod and its guest toward spec.desiredState.
func (p *RuntimePhase) Act(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()

	switch {
	case desiredState(dev) == devicesv1alpha1.DeviceDesiredStateSuspended:
		// Suspension does not need healthy storage: a terminating state PVC
		// waits for this Pod to go, so waiting for the PVC would deadlock.
		return p.suspend(run)
	case !run.storageReady():
		return run.waitForStorage(), nil
	case run.claimInFlight != "":
		return reconcilex.Observation{}, nil
	case run.pod == nil:
		return run.startPod()
	}

	run.recordRuntime()

	if run.claimedWarmPod {
		// A warm replica usually waits paused; resume it below. pause()
		// does not trust this for a pool that keeps its guests running.
		dev.Status.Phase = devicesv1alpha1.DevicePhasePaused
	}

	if !conditions.IsPodReady(run.pod) {
		dev.Status.Phase = devicesv1alpha1.DevicePhaseProvisioning
		dev.Status.SuspendedAt = nil

		return reconcilex.Observation{}, nil
	}

	if desiredState(dev) == devicesv1alpha1.DeviceDesiredStatePaused {
		return p.pause(run)
	}

	if dev.Status.Phase == devicesv1alpha1.DevicePhasePaused && run.pod.Status.PodIP != "" {
		err := p.resume(run)
		if err != nil {
			return reconcilex.Unhealthy(reasonBooting, "Resuming Device guest"), err
		}
	}

	if run.pod.Status.PodIP == "" {
		return run.running(nil)
	}

	return p.pollGuest(run)
}

// storageReady reports whether StorageReady is healthy for the current
// generation, which starting and running the guest need.
func (s *pass) storageReady() bool {
	c := meta.FindStatusCondition(s.Object().Status.Conditions, devicesv1alpha1.DeviceConditionStorageReady)

	return c != nil && c.ObservedGeneration == s.Generation() && conditionSet.IsHealthy(*c)
}

// waitForStorage reports RuntimeReady while storage is not ready, as the
// runner reports a phase whose need is unhealthy: a healthy observation
// stays, anything else is blocked.
func (s *pass) waitForStorage() reconcilex.Observation {
	if s.runtimeObserved.IsHealthy() {
		return reconcilex.Observation{}
	}

	need := metav1.Condition{Type: devicesv1alpha1.DeviceConditionStorageReady}
	if c := meta.FindStatusCondition(s.Object().Status.Conditions, need.Type); c != nil {
		need = *c
	}

	return runtimeBlocked(s, need)
}

// suspend stops the guest, deletes the Pod, and reports Suspended once the
// Pod is gone. The state PVC stays. The Pod deletion wakes the next pass.
func (p *RuntimePhase) suspend(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()

	if run.pod != nil {
		dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspending

		run.stopGuest(run.pod, p.newLifecycleClient)

		err := run.Delete(run.pod)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("delete Device Pod %s: %w", run.pod.Name, err)
		}

		return reconcilex.Unhealthy(reasonSuspending, "Suspending Device"), nil
	}

	if run.oldPod != nil {
		dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspending

		return reconcilex.Observation{}, run.deleteTerminal(run.oldPod)
	}

	dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspended
	dev.Status.RuntimePodName = ""
	dev.Status.RuntimePodIP = ""
	dev.Status.RunningSince = nil

	if dev.Status.SuspendedAt == nil {
		dev.Status.SuspendedAt = new(metav1.NewTime(run.Now()))
	}

	return reconcilex.Unhealthy(reasonSuspended, "Device is suspended"), nil
}

// stopGuest asks the guest to shut down cleanly before its Pod is deleted.
// A failure is logged: the Pod is deleted either way.
func (s *pass) stopGuest(pod *corev1.Pod, open lifecycleOpener) {
	if pod.Status.PodIP == "" || !conditions.IsPodReady(pod) {
		return
	}

	lc, err := s.lifecycle(pod, open)
	if err == nil {
		_, err = lc.Stop(s, new(devicev1alpha1.StopRequest))
	}

	if err != nil {
		log.FromContext(s).Error(err, "Graceful Stop RPC failed before deleting Device Pod", "pod", pod.Name)
	}
}

// deleteTerminal deletes a terminal Pod the Device controls, so a crashed
// Pod is replaced instead of wedging the Device. A terminating Pod is left
// to finish; its deletion wakes the next pass.
func (s *pass) deleteTerminal(pod *corev1.Pod) error {
	if !pod.DeletionTimestamp.IsZero() || !conditions.IsPodTerminal(pod) {
		return nil
	}

	err := s.Delete(pod)
	if err != nil {
		return fmt.Errorf("delete terminal Device Pod %s: %w", pod.Name, err)
	}

	return nil
}

// startPod creates the cold Device Pod from the plan, and records the
// Resolved Runtime it was created from.
func (s *pass) startPod() (reconcilex.Observation, error) {
	dev := s.Object()

	if s.oldPod != nil {
		return reconcilex.Observation{}, s.deleteTerminal(s.oldPod)
	}

	if s.plan.DesiredGPUTemplate != nil {
		o, err := s.ensureGPUTemplate(s.plan.DesiredGPUTemplate)
		if err != nil || !o.IsZero() {
			return o, err
		}
	}

	// NOTICE: uncached read before an irreversible act. The Pod mounts the
	// ReadWriteOnce state PVC; a cache that missed a claimed warm Pod or the
	// previous Pod would let a second Pod mount it.
	live, err := s.ListLive[corev1.PodList](
		client.InNamespace(dev.Namespace),
		client.MatchingLabels{deviceobj.LabelDeviceName: dev.Name},
	)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if i := slices.IndexFunc(live.Items, func(p corev1.Pod) bool { return metav1.IsControlledBy(&p, dev) }); i >= 0 {
		return reconcilex.Unknown(reasonPodTerminating, "Waiting for the cache to show Device Pod %s", live.Items[i].Name), nil
	}

	pod, err := deviceobj.BuildPod(
		dev.Namespace,
		deviceobj.DevicePodName(dev.Name),
		s.stateClaimName(),
		deviceobj.DeviceInternalTokenSecretName(dev.Name),
		deviceobj.DeviceTokenSecretName(dev.Name),
		s.plan,
		map[string]string{
			deviceobj.LabelDeviceName:       dev.Name,
			deviceobj.LabelDeviceDefinition: s.plan.DefinitionName,
		},
		map[string]string{
			deviceobj.AnnotationPoolKeyDigest: s.plan.PoolKeyDigest,
		},
		false,
	)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("build Device Pod: %w", err)
	}

	err = s.Create(pod)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("create Device Pod %s: %w", pod.Name, err)
	}

	s.pod = pod
	s.recordRuntime()

	dev.Status.Phase = devicesv1alpha1.DevicePhaseProvisioning
	dev.Status.SuspendedAt = nil
	dev.Status.RuntimePodName = pod.Name
	dev.Status.RuntimePodIP = ""

	return reconcilex.Unhealthy(reasonPodNotReady, "Created Device Pod %s", pod.Name), nil
}

func (s *pass) ensureGPUTemplate(desired *resourcev1.ResourceClaimTemplate) (reconcilex.Observation, error) {
	dev := s.Object()

	tmpl, err := s.Get[resourcev1.ResourceClaimTemplate](client.ObjectKeyFromObject(desired))
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("get ResourceClaimTemplate %s: %w", desired.Name, err)
	}

	switch {
	case tmpl == nil:
		err = s.Create(desired.DeepCopy())
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("create ResourceClaimTemplate %s: %w", desired.Name, err)
		}
	case !tmpl.DeletionTimestamp.IsZero():
		return reconcilex.Unhealthy(reasonGPUTemplate, "Waiting for ResourceClaimTemplate %s to finish terminating", desired.Name), nil
	case !metav1.IsControlledBy(tmpl, dev):
		return reconcilex.Unhealthy(reasonGPUTemplate, "ResourceClaimTemplate %s is controlled by another owner", desired.Name), nil
	}

	return reconcilex.Observation{}, nil
}

// recordRuntime writes the Resolved Runtime the Device Pod runs into
// status.runtime, when the resolver's Action says the Pod runs the resolved
// plan: a Pod it just created or claimed, a Pod without a recorded
// fingerprint (first pass after an upgrade), or an equal fingerprint. Under
// ReplaceWhenIdle and Pin the Pod keeps its recorded runtime.
func (s *pass) recordRuntime() {
	decision := s.plan.Resolution

	switch decision.Action {
	case runtimedefinition.ActionCreate, runtimedefinition.ActionAdopt, runtimedefinition.ActionKeep:
	default:
		return
	}

	dev := s.Object()
	previous := dev.Status.Runtime
	next := decision.Runtime()

	if equality.Semantic.DeepEqual(previous, next) {
		return
	}

	dev.Status.Runtime = next

	if s.deletedDefinition != "" {
		s.Eventf(nil, corev1.EventTypeWarning, "RuntimeDefinitionDeleted", "ResolveRuntime",
			"The recorded RuntimeDefinition %q was deleted; the Device resolved %s afresh", s.deletedDefinition, describeApplied(next.Definition))
	}

	if previous == nil || previous.Fingerprint != next.Fingerprint || !equality.Semantic.DeepEqual(previous.Definition, next.Definition) {
		s.Eventf(nil, corev1.EventTypeNormal, "RuntimeResolved", "ResolveRuntime",
			"The Device Pod runs %s, fingerprint %s", describeApplied(next.Definition), next.Fingerprint)
	}

	if len(next.Skipped) > 0 && (previous == nil || !equality.Semantic.DeepEqual(previous.Skipped, next.Skipped)) {
		skipped := lo.Map(next.Skipped, func(def runtimedef.SkippedDefinition, _ int) string {
			return fmt.Sprintf("%q (%s)", def.Name, def.Reason)
		})

		s.Eventf(nil, corev1.EventTypeWarning, "RuntimeDefinitionSkipped", "ResolveRuntime",
			"Skipped RuntimeDefinitions that are not accepted: %s", strings.Join(skipped, ", "))
	}
}

func describeApplied(def *runtimedef.AppliedDefinition) string {
	if def == nil {
		return "the built-in preset"
	}

	return fmt.Sprintf("RuntimeDefinition %q generation %d", def.Name, def.Generation)
}

func (p *RuntimePhase) pause(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()

	// A just-claimed warm guest is recorded as Paused but runs when its pool
	// sets pauseWhenReady: false, so it is always asked to pause. Pause is
	// a no-op for a paused guest.
	if (dev.Status.Phase != devicesv1alpha1.DevicePhasePaused || run.claimedWarmPod) && run.pod.Status.PodIP != "" {
		lc, err := run.lifecycle(run.pod, p.newLifecycleClient)
		if err != nil {
			return reconcilex.Observation{}, err
		}

		_, err = lc.Pause(run, new(devicev1alpha1.PauseRequest))
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("pause Device %s: %w", dev.Name, err)
		}
	}

	dev.Status.SuspendedAt = nil
	dev.Status.Phase = devicesv1alpha1.DevicePhasePaused

	return reconcilex.Healthy(reasonPaused, "Device is paused at ~0%% CPU"), nil
}

func (p *RuntimePhase) resume(run *pass) error {
	lc, err := run.lifecycle(run.pod, p.newLifecycleClient)
	if err != nil {
		return err
	}

	_, err = lc.Resume(run, new(devicev1alpha1.ResumeRequest))
	if err != nil {
		return fmt.Errorf("resume Device %s: %w", run.Object().Name, err)
	}

	return nil
}

// pollGuest asks the lifecycle service for the guest state and drives the
// guest to Running.
func (p *RuntimePhase) pollGuest(run *pass) (reconcilex.Observation, error) {
	dev := run.Object()
	logger := log.FromContext(run)

	lifecycleClient, err := run.lifecycle(run.pod, p.newLifecycleClient)

	var resp *devicev1alpha1.GetStatusResponse
	if err == nil {
		resp, err = lifecycleClient.GetStatus(run, new(devicev1alpha1.GetStatusRequest))
	}

	if err != nil {
		if dev.Status.RunningSince == nil {
			return run.booting("Waiting for Device lifecycle service"), nil
		}

		logger.Info("Could not query Device activity; will retry", "error", err.Error())
		// NOTICE: the in-guest lifecycle service is reached over RPC and has
		// no Kubernetes object to watch, so poll it at the boot interval.
		run.RequeueAt(run.Now().Add(bootPollInterval))

		return reconcilex.Observation{}, nil
	}

	switch resp.GetState() {
	case devicev1alpha1.GuestState_GUEST_STATE_STOPPED:
		started, err := lifecycleClient.Start(run, new(devicev1alpha1.StartRequest))

		switch {
		case err != nil && isTransientStartError(err):
			logger.Info("Could not start Device guest yet; will retry", "error", err.Error())
			return run.booting("Waiting for Device guest start"), nil
		case err != nil:
			return run.guestFailed(fmt.Sprintf("Failed to start Device guest: %v", err)), nil
		case started.GetState() != devicev1alpha1.GuestState_GUEST_STATE_RUNNING:
			return run.booting("Booting Device guest"), nil
		}
	case devicev1alpha1.GuestState_GUEST_STATE_BOOTING:
		return run.booting(cmp.Or(resp.GetMessage(), "Booting Device guest")), nil
	case devicev1alpha1.GuestState_GUEST_STATE_FAILED:
		msg := cmp.Or(resp.GetMessage(), "Device guest process failed")
		logger.Info("Device guest reported failure", "message", msg)

		return run.guestFailed(msg), nil
	case devicev1alpha1.GuestState_GUEST_STATE_PAUSED:
		err := p.resume(run)
		if err != nil {
			return reconcilex.Unhealthy(reasonBooting, "Resuming Device guest"), err
		}

		return run.booting("Resuming Device guest"), nil
	case devicev1alpha1.GuestState_GUEST_STATE_STOPPING:
		return run.booting("Waiting for Device guest transition"), nil
	case devicev1alpha1.GuestState_GUEST_STATE_RUNNING, devicev1alpha1.GuestState_GUEST_STATE_UNSPECIFIED:
	}

	return run.running(resp)
}

// running records a running guest, its activity, and the idle deadline.
func (s *pass) running(resp *devicev1alpha1.GetStatusResponse) (reconcilex.Observation, error) {
	dev := s.Object()
	now := s.Now()

	s.guest = resp

	if dev.Status.RunningSince == nil {
		dev.Status.RunningSince = new(metav1.NewTime(now))
	}

	dev.Status.SuspendedAt = nil
	dev.Status.Phase = devicesv1alpha1.DevicePhaseRunning

	healthy := reconcilex.Healthy(reasonRunning, "Device runtime is Ready")
	if resp == nil {
		return healthy, nil
	}

	if t := resp.GetLastActivityTime(); t != nil {
		dev.Status.LastActivityTime = new(metav1.NewTime(t.AsTime()))
	}

	// TODO: enforce DeviceSpec.MaxRunDuration once the max-session policy is
	// final; only IdleTimeout suspends a Device today.
	deadline, ok := deviceobj.IdleDeadline(
		dev.Status.RunningSince,
		dev.Status.LastActivityTime,
		s.plan.IdleTimeout.ToValue().Duration,
		resp.GetActiveStreams(),
	)
	if ok && !now.Before(deadline) {
		log.FromContext(s).Info("Suspending idle Device")

		// The spec patch wakes the next pass, which suspends the Device.
		err := s.PatchObject(func(d *devicesv1alpha1.Device) {
			d.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended
		})

		return healthy, err
	}

	// NOTICE: deadline requeue. The idle deadline, and otherwise the health
	// poll of the lifecycle service, which cannot be watched.
	s.RequeueAt(now.Add(healthPollInterval))

	if ok {
		s.RequeueAt(deadline)
	}

	return healthy, nil
}

// booting reports a guest on its way to Running and polls it again.
func (s *pass) booting(message string) reconcilex.Observation {
	dev := s.Object()
	dev.Status.Phase = devicesv1alpha1.DevicePhaseBooting
	dev.Status.SuspendedAt = nil

	// NOTICE: deadline requeue. The lifecycle service cannot be watched, so
	// a booting guest is polled.
	s.RequeueAt(s.Now().Add(bootPollInterval))

	return reconcilex.Unhealthy(reasonBooting, "%s", deviceobj.TrimGuestMessage(message))
}

// guestFailed reports a guest that cannot recover on its own. It is not
// polled again until the Device or its Pod changes.
func (s *pass) guestFailed(message string) reconcilex.Observation {
	dev := s.Object()
	dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
	dev.Status.SuspendedAt = nil

	return reconcilex.Unhealthy(reasonGuestFailed, "%s", deviceobj.TrimGuestMessage(message))
}

// isTransientStartError reports whether a Start RPC error may pass on its own,
// for example while x86sim provisioning or auto-start holds the driver lock.
func isTransientStartError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}

	switch status.Code(err) {
	case codes.DeadlineExceeded,
		codes.Unavailable,
		codes.Canceled,
		codes.ResourceExhausted:
		return true
	default:
		return false
	}
}
