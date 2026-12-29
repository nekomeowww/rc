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

package workspacectrl

import (
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	reasonRuntimeRunning = "Running"

	startingMessage = "Workspace runtime Pod is starting"
)

// RuntimePhase owns RuntimeReady: the runtime Pod.
type RuntimePhase struct {
	archiver         *workspace.Archiver
	hotMounter       *workspace.HotMounter
	admissionRetries *reconcilex.AdmissionRetries
}

// NewRuntimePhaseParams are the dependencies of RuntimePhase.
type NewRuntimePhaseParams struct {
	// Archiver restores, archives, and cleans up the Home.
	Archiver *workspace.Archiver

	// HotMounter runs the Worktree hot-mount helper Pods.
	HotMounter *workspace.HotMounter

	// AdmissionRetries backs off a create the API server rejected.
	AdmissionRetries *reconcilex.AdmissionRetries
}

// NewRuntimePhase returns the constructor of RuntimePhase.
func NewRuntimePhase() func(params NewRuntimePhaseParams) (*RuntimePhase, error) {
	return func(params NewRuntimePhaseParams) (*RuntimePhase, error) {
		if params.Archiver == nil {
			return nil, errors.New("the RuntimeReady phase needs Archiver")
		}

		if params.HotMounter == nil {
			return nil, errors.New("the RuntimeReady phase needs HotMounter")
		}

		if params.AdmissionRetries == nil {
			return nil, errors.New("the RuntimeReady phase needs AdmissionRetries")
		}

		return &RuntimePhase{
			archiver:         params.Archiver,
			hotMounter:       params.HotMounter,
			admissionRetries: params.AdmissionRetries,
		}, nil
	}
}

// Observe reports the runtime Pod from the cache.
func (p *RuntimePhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	ws, raw := state.ws, state.raw()
	pod := ws.Pod

	switch {
	case state.warmClaim != nil:
		raw.Status.PodName = state.warmClaim.PodName
		if raw.Status.RuntimeImage == "" {
			raw.Status.RuntimeImage = ws.Plan.Image
		}

		if decision := state.decision(); decision != nil {
			state.recordRuntime(decision.Runtime())
		}

		return reconcilex.Unhealthy(workspaceobj.ReasonStarting, "Adopted warm pool Pod %s", state.warmClaim.PodName), nil

	case state.terminal != nil:
		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, "%s", state.terminal.Message), nil

	case pod == nil && ws.DesiredSuspended():
		return reconcilex.Unhealthy(workspaceobj.ReasonSuspended, suspendedMessage), nil

	case pod == nil && state.runtimeWasReady():
		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonRuntimeMissing,
			"Workspace runtime Pod %s is missing; creating a replacement", raw.Status.PodName), nil

	case pod == nil:
		return reconcilex.Unhealthy(workspaceobj.ReasonStarting, startingMessage), nil

	case !state.podOwned():
		return reconcilex.Unhealthy(workspaceobj.ReasonRuntimePodConflict, "A Pod with the Workspace runtime name exists but is not owned by this Workspace"), nil
	}

	raw.Status.PodName = pod.Name

	if !pod.DeletionTimestamp.IsZero() || ws.DesiredSuspended() {
		return reconcilex.Unhealthy(workspaceobj.ReasonStopping, "Workspace runtime Pod is stopping"), nil
	}

	if reason, message := workspaceobj.WorkspaceInitializationFailure(pod); reason != "" {
		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	if reason, message := workspaceobj.WorkspaceSidecarFailure(pod); reason != "" {
		return reconcilex.Unhealthy(reason, "%s", message), nil
	}

	if message, unschedulable := conditions.PodUnschedulable(pod); unschedulable {
		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonUnschedulable, "Workspace runtime Pod cannot be scheduled: %s", message), nil
	}

	if !conditions.IsPodReady(pod) {
		recorded := state.recordedCondition(workspacesv1alpha1.WorkspaceConditionRuntimeReady)
		if recorded != nil && (recorded.Status == metav1.ConditionTrue || recorded.Reason == workspaceobj.ReasonNotReady) {
			return reconcilex.Unhealthy(workspaceobj.ReasonNotReady, "Workspace runtime Pod is not ready"), nil
		}

		return reconcilex.Unhealthy(workspaceobj.ReasonStarting, startingMessage), nil
	}

	return reconcilex.Healthy(reasonRuntimeRunning, "Workspace runtime is ready"), nil
}

// runtimeWasReady reports whether the persisted status shows a Ready runtime
// Pod that the Workspace still records.
func (s *workspaceState) runtimeWasReady() bool {
	recorded := s.recordedCondition(workspacesv1alpha1.WorkspaceConditionRuntimeReady)

	return recorded != nil && recorded.Status == metav1.ConditionTrue && s.raw().Status.PodName != ""
}

// Blocked keeps the diagnosis of a terminal runtime Pod: its recovery
// runs whatever the dependencies report, so Ready names the exit first.
func (p *RuntimePhase) Blocked(state *workspaceState, need metav1.Condition) reconcilex.Observation {
	if state.terminal != nil {
		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, "%s", state.terminal.Message)
	}

	return blockedByNeed(state, need)
}

// blockedByNeed reports the reason of the need that blocks a phase. Ready
// copies only the conditions that count toward it, so a counted condition
// carries the reason of an uncounted need such as RuntimeResolved, and Ready
// names the real cause.
func blockedByNeed(_ *workspaceState, need metav1.Condition) reconcilex.Observation {
	if need.Reason == "" {
		return reconcilex.Observation{}
	}

	if need.Status == metav1.ConditionUnknown {
		return reconcilex.Unknown(need.Reason, "%s", need.Message)
	}

	return reconcilex.Unhealthy(need.Reason, "%s", need.Message)
}

// Act creates the runtime Pod or keeps the running one in line with
// the plan.
func (p *RuntimePhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	ws := state.ws
	if state.warmClaim != nil || state.terminal != nil {
		return reconcilex.Observation{}, nil
	}

	err := ws.SyncInfra(state, state.Kube().Client(), state.Kube().LiveReader())
	state.publishInfra()
	if err != nil {
		return state.blocked(err)
	}

	if ws.Pod == nil {
		return p.createRuntimePod(state)
	}

	if !state.podOwned() || !ws.Pod.DeletionTimestamp.IsZero() {
		return reconcilex.Observation{}, nil
	}

	return p.syncRunningPod(state)
}

func (s *workspaceState) publishInfra() {
	raw, plan := s.raw(), s.ws.Plan

	raw.Status.DataPlane = plan.DataPlaneStatus
	workspaceobj.ApplyDockerStatus(raw, plan)
}

func (p *RuntimePhase) createRuntimePod(state *workspaceState) (reconcilex.Observation, error) {
	ws, raw := state.ws, state.raw()
	log := logf.FromContext(state)

	// A Ready runtime vanished without this controller deleting it. Report it
	// once before replacing it.
	if state.runtimeWasReady() {
		raw.Status.PodName = ""
		raw.Status.AllocatedResources = nil

		return reconcilex.Observation{}, nil
	}

	// NOTICE: confirm live that no runtime Pod exists before creating one, so
	// a ReadWriteOnce Home volume is never mounted by two Pods. The cache may
	// not show a Pod adopted or created by another writer yet.
	live, err := state.GetLive[corev1.Pod](runtimepods.KeyOf(raw))
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if live != nil {
		ws.Pod = live
		return p.Observe(state)
	}

	released, err := state.releaseClaims(p.hotMounter)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !released {
		return reconcilex.Unhealthy(workspaceobj.ReasonUnmounting, "Previous Workspace Worktree mounts are stopping"), nil
	}

	retryKey := reconcilex.FormatAdmissionRetryKey(raw.UID, raw.Generation, admissionSubjectRuntime)
	if retryAfter, pending := p.admissionRetries.Pending(retryKey); pending {
		// NOTICE: an admission rejection leaves no object to watch, so the
		// backoff deadline is the only signal to try the Pod create again.
		state.RequeueAt(state.Now().Add(retryAfter))

		return state.recordedRuntimeObservation(), nil
	}

	for _, step := range []func() error{
		func() error { return ws.CreateEnvironmentClaims(state, state.Kube().Client()) },
		func() error {
			return ws.SyncEnvironmentConfigMap(state, state.Kube().Client(), childAccess{state.workspacePass})
		},
		func() error {
			return ws.SyncCredentialsConfigMap(state, state.Kube().Client(), childAccess{state.workspacePass})
		},
		func() error {
			return p.archiver.PrepareWake(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
		},
		func() error { return ws.AdmitAllMountClaims(state, state.Kube().Client(), state.Kube().LiveReader()) },
	} {
		err = step()

		state.publishArchive()

		if err != nil {
			return state.blocked(err)
		}
	}

	pod, err := workspaceobj.BuildRuntimePod(raw, ws.Plan)
	if err != nil {
		return state.blocked(err)
	}

	archiveobj.InjectRestoreInitContainer(pod, ws.Plan.RestoreArchive)

	err = state.Create(pod)

	switch {
	case apierrors.IsAlreadyExists(err):
		return reconcilex.Unhealthy(workspaceobj.ReasonStarting, startingMessage), nil

	case err != nil && reconcilex.IsAdmissionRejected(err):
		log.Info("API server rejected Workspace runtime Pod", "name", pod.Name, "message", err.Error())
		message := reconcilex.FormatAdmissionRejection("Workspace runtime Pod", apiStatusError(err))

		// Release admitted holders so a rejected Workspace does not block others.
		_, err = workspace.ReleaseAllClaims(state, state.Kube().Client(), state.Kube().LiveReader(), raw, p.hotMounter, childAccess{state.workspacePass}, ws.RunnerImage())
		if err != nil {
			return reconcilex.Observation{}, err
		}

		// NOTICE: the rejected create produced no object to watch, so retry at
		// the admission backoff deadline.
		state.RequeueAt(state.Now().Add(p.admissionRetries.Record(retryKey)))

		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonAdmissionRejected, "%s", message), nil

	case err != nil:
		return reconcilex.Observation{}, fmt.Errorf("create Workspace runtime Pod: %w", err)
	}

	p.admissionRetries.Clear(retryKey)
	log.Info("Created Workspace runtime Pod", "name", pod.Name)

	// Later phases observe the Pod this pass created, so the next pass, which
	// the Pod event starts, does not rewrite their conditions.
	ws.Pod = pod
	raw.Status.PodName = pod.Name
	raw.Status.RuntimeImage = ws.Plan.Image
	// The Pod was just built from the spec, so its resources match it and the
	// kubelet has allocated nothing yet. Reporting that now saves the next
	// pass a status write that would only change the ResourcesResizing message.
	ws.Plan.ResourcesResizing = nil
	ws.Plan.AllocatedResources = nil
	ws.Plan.ResourcesResizingChecked = true

	if decision := state.decision(); decision != nil {
		state.recordRuntime(decision.Runtime())
	}

	return reconcilex.Unhealthy(workspaceobj.ReasonStarting, startingMessage), nil
}

// recordedRuntimeObservation repeats the persisted RuntimeReady condition,
// for a pass that waits on a backoff without new information.
func (s *workspaceState) recordedRuntimeObservation() reconcilex.Observation {
	// Without a recorded condition, the zero Observation keeps what Observe saw.
	recorded, _ := reconcilex.NewObservationFromCondition(s.recordedCondition(workspacesv1alpha1.WorkspaceConditionRuntimeReady), reconcilex.TrueIsHealthy)

	return recorded
}

func (p *RuntimePhase) syncRunningPod(state *workspaceState) (reconcilex.Observation, error) {
	ws := state.ws

	fingerprint, err := workspaceobj.ComputePlanFingerprint(ws.Raw, ws.Plan)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	for _, step := range []func() error{
		func() error { return ws.AdoptPlanFingerprint(state, state.Kube().Client(), fingerprint) },
		func() error {
			return ws.EnforceRunningWriteClaims(state, state.Kube().Client(), state.Kube().LiveReader(), fingerprint, p.hotMounter, childAccess{state.workspacePass})
		},
		func() error { return ws.SyncPodMetadata(state, state.Kube().Client()) },
	} {
		err = step()
		if err != nil {
			return state.blocked(err)
		}
	}

	replaced, obs, err := p.replaceOutdatedPod(state, fingerprint)
	if err != nil || replaced {
		return obs, err
	}

	for _, step := range []func() error{
		func() error {
			return ws.SyncEnvironmentConfigMap(state, state.Kube().Client(), childAccess{state.workspacePass})
		},
		func() error {
			return ws.SyncCredentialsConfigMap(state, state.Kube().Client(), childAccess{state.workspacePass})
		},
		func() error { return ws.SyncPodResources(state, state.Kube().Client()) },
	} {
		err = step()
		if err != nil {
			return state.blocked(err)
		}
	}

	archiver := p.archiver

	if ws.Pod.Spec.NodeName != "" || conditions.IsPodReady(ws.Pod) {
		err = archiver.ReleaseHoldOnScheduledPod(state, state.Kube().Client(), ws)
		if err != nil {
			return reconcilex.Observation{}, err
		}
	}

	refreshAfter, err := archiver.EnsureRestoreCredsFresh(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if refreshAfter > 0 {
		// NOTICE: scoped restore credentials expire on a clock that no
		// watch reports.
		state.RequeueAt(state.Now().Add(refreshAfter))
	}

	if !conditions.IsPodReady(ws.Pod) {
		stuckAt, err := ws.CheckEnvironmentClaims(state, state.Kube().Client(), state.Now())
		if err != nil {
			return state.blocked(err)
		}

		// NOTICE: a Pending environment volume is reported as stuck after a
		// timeout, which no watch reports.
		state.requeueAtDeadline(stuckAt)

		return reconcilex.Observation{}, nil
	}

	err = archiver.MarkActive(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
	state.publishArchive()

	return reconcilex.Observation{}, err
}

// replaceOutdatedPod acts on the runtime decision and replaces a running Pod
// whose resources, plan fingerprint, or devices mount no longer match the
// plan.
func (p *RuntimePhase) replaceOutdatedPod(state *workspaceState, fingerprint string) (bool, reconcilex.Observation, error) {
	ws := state.ws
	decision := state.decision()
	outdated := decision != nil && decision.Outdated()

	if decision != nil {
		switch decision.Action {
		case runtimedefinition.ActionAdopt, runtimedefinition.ActionKeep:
			state.recordRuntime(decision.Runtime())
		case runtimedefinition.ActionReplaceWhenIdle:
			if !state.active() {
				return p.replaceRunningPod(state, "RuntimeDefinition plan")
			}
		case runtimedefinition.ActionPin, runtimedefinition.ActionCreate, runtimedefinition.ActionHold, runtimedefinition.ActionBlock:
		}
	}

	planChanged, resourcesChanged := ws.PodNeedsRebuild(fingerprint, ws.Plan.GPUPlan.Resources)
	if resourcesChanged {
		return p.replaceRunningPod(state, "resources")
	}

	// NOTICE: the plan fingerprint covers fields the RuntimeDefinition sets,
	// such as hostUsers and the Docker mode. While the decision is Outdated, a
	// difference may come from the definition alone, so its update policy
	// decides when the Pod is replaced, and a spec change waits with it.
	if planChanged && !outdated {
		return p.replaceRunningPod(state, "plan")
	}

	devicesMountNeeded, err := ws.PodNeedsDevicesMount(state, state.Kube().Client())
	if err != nil || !devicesMountNeeded {
		return false, reconcilex.Observation{}, err
	}

	if state.active() {
		logf.FromContext(state).V(1).Info("Deferring Workspace runtime Pod replacement for devices mount while processes are active", "workspace", ws.Raw.Name)

		return false, reconcilex.Observation{}, nil
	}

	return p.replaceRunningPod(state, "devices mount")
}

func (p *RuntimePhase) replaceRunningPod(state *workspaceState, subject string) (bool, reconcilex.Observation, error) {
	ws := state.ws

	// ADR 0016: a Pod with active processes keeps running, and
	// RuntimeReady keeps what was observed of it. Outdated reports the
	// replacement that waits for idle.
	if state.active() {
		state.pendingReplacement = subject

		return true, reconcilex.Observation{}, nil
	}

	removed, err := p.hotMounter.RemoveAll(state, childAccess{state.workspacePass}, state.Kube().LiveReader(), ws.Raw, ws.RunnerImage())
	if err != nil {
		return true, reconcilex.Observation{}, err
	}

	if !removed {
		return true, reconcilex.Unhealthy(workspaceobj.ReasonUnmounting, "Workspace Worktree mounts are stopping"), nil
	}

	err = state.deletePod(ws.Pod)
	if err != nil {
		return true, reconcilex.Observation{}, fmt.Errorf("replace Workspace runtime Pod: %w", err)
	}

	ws.Raw.Status.AllocatedResources = nil

	return true, reconcilex.Unhealthy(workspaceobj.ReasonReplacing, "Workspace runtime Pod %s changed", subject), nil
}

// RecoverTerminalRuntimePhase is the RecoverTerminalRuntime housekeeping
// phase: it replaces a runtime Pod that finished or failed.
type RecoverTerminalRuntimePhase struct {
	hotMounter *workspace.HotMounter
}

// NewRecoverTerminalRuntimePhaseParams are the dependencies of RecoverTerminalRuntimePhase.
type NewRecoverTerminalRuntimePhaseParams struct {
	// HotMounter runs the Worktree hot-mount helper Pods.
	HotMounter *workspace.HotMounter
}

// NewRecoverTerminalRuntimePhase returns the constructor of RecoverTerminalRuntimePhase.
func NewRecoverTerminalRuntimePhase() func(params NewRecoverTerminalRuntimePhaseParams) (*RecoverTerminalRuntimePhase, error) {
	return func(params NewRecoverTerminalRuntimePhaseParams) (*RecoverTerminalRuntimePhase, error) {
		if params.HotMounter == nil {
			return nil, errors.New("the RecoverTerminalRuntime phase needs HotMounter")
		}

		return &RecoverTerminalRuntimePhase{
			hotMounter: params.HotMounter,
		}, nil
	}
}

// Act diagnoses a runtime Pod that finished or failed and
// deletes it so RuntimeReady can start a replacement. It runs before the
// dependency checks matter, so a lost Worktree or Environment never hides a
// terminal runtime or blocks its cleanup.
//
// The diagnosis is the only record of why the Pod exited, so the deletion is
// a two-pass protocol: the first pass reports RuntimeReady=False with reason
// RuntimeTerminal, and a later pass that sees it persisted deletes the Pod.
func (p *RecoverTerminalRuntimePhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	pod := state.ws.Pod
	if state.ws.DesiredSuspended() || !state.podOwned() || !conditions.IsPodTerminal(pod) {
		return reconcilex.Observation{}, nil
	}

	plan := workspaceobj.PlanTerminalRuntime(pod, workspaceexecs.HasActiveOnPod(state.execs, pod))
	state.terminal = plan

	if !plan.Replace {
		return reconcilex.Observation{}, nil
	}

	// Do not release write reservations until the old runtime AND every
	// helper have disappeared. Failed helpers require their existing node
	// cleanup Pods. Removing the mounts loses no diagnosis, so it starts in
	// the first pass.
	removed, err := p.hotMounter.RemoveAll(state, childAccess{state.workspacePass}, state.Kube().LiveReader(), state.raw(), state.cfg.HotMountImage)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if !removed {
		plan.Message += "; waiting for old Worktree mounts to unmount"
		return reconcilex.Observation{}, nil
	}

	recorded := state.recordedCondition(workspacesv1alpha1.WorkspaceConditionRuntimeReady)
	persisted := recorded != nil &&
		recorded.Reason == workspacesv1alpha1.WorkspaceReasonRuntimeTerminal &&
		strings.HasPrefix(recorded.Message, plan.Message)
	if !persisted {
		return reconcilex.Observation{}, nil
	}

	if pod.DeletionTimestamp.IsZero() {
		err = state.deletePod(pod)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("delete terminal Workspace runtime Pod: %w", err)
		}

		logf.FromContext(state).Info("Deleted terminal Workspace runtime Pod", "name", pod.Name)
	}

	return reconcilex.Observation{}, nil
}
