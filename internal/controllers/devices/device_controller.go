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

package devices

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/datad/grpc/clients/devicesv1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	deviceFinalizer  = "devices.rc.ayaka.io/workspace-attachments"
	bootPollInterval = 3 * time.Second
	idlePollInterval = 30 * time.Second
	suspendAwaitPoll = 2 * time.Second
)

// LifecycleClient communicates with the internal DeviceLifecycleService gRPC
// server running inside a Device Pod.
type LifecycleClient interface {
	devicev1alpha1.DeviceLifecycleServiceClient
	Close() error
}

var deviceDefinitionRefIndex = reconcilex.FieldIndex[*devicesv1alpha1.Device]{
	Field: "spec.definitionRef.name",
	NewObj: func() *devicesv1alpha1.Device {
		return new(devicesv1alpha1.Device)
	},
	Extract: func(dev *devicesv1alpha1.Device) []string {
		if dev.Spec.DefinitionRef.Name == "" {
			return nil
		}

		return []string{dev.Spec.DefinitionRef.Name}
	},
}

type deviceStateContextKey struct{}

type deviceReconcileState struct {
	existingPod    *corev1.Pod
	definition     *devicesv1alpha1.DeviceDefinition
	plan           *deviceobj.RuntimePlan
	accessToken    string
	internalToken  string
	pod            *corev1.Pod
	warmPodResumed bool
	lifecycle      LifecycleClient
}

func deviceStateFromContext(ctx context.Context) *deviceReconcileState {
	state, ok := ctx.Value(deviceStateContextKey{}).(*deviceReconcileState)
	if !ok || state == nil {
		return &deviceReconcileState{}
	}

	return state
}

// DeviceReconciler reconciles Device resources, managing PVC, Pod, Service,
// Secrets, DeviceWarmPool adoption, Workspace attachment Secrets, and internal
// lifecycle coordination.
type DeviceReconciler struct {
	client.Client

	APIReader          client.Reader
	Scheme             *runtime.Scheme
	Recorder           events.EventRecorder
	NewLifecycleClient func(podIP, token string) (LifecycleClient, error)
	Config             *managerconfig.Store
	RCKubeImage        string
	Clock              clock.PassiveClock

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*devicesv1alpha1.Device]
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devices/finalizers,verbs=update
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools,verbs=get;list;watch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=runtimedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;services;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile drives a Device toward its desired state.
func (r *DeviceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	state := new(deviceReconcileState)

	ctx = context.WithValue(ctx, deviceStateContextKey{}, state)
	defer func() {
		if state.lifecycle != nil {
			err := state.lifecycle.Close()
			if err != nil {
				log.FromContext(ctx).Error(err, "Could not close Device lifecycle connection")
			}
		}
	}()

	return r.getRunner().Reconcile(ctx, req)
}

// EnqueueRequestsFromMapFunc maps both old and new definitions on update,
// so narrowing a namespace selector also invalidates formerly matched targets.
func runtimeDefinitionWatch[L client.ObjectList](reader client.Client) handler.EventHandler {
	kube := reconcilex.NewKube(reader)

	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []ctrl.Request {
		def, ok := obj.(*configsv1alpha1.RuntimeDefinition)
		if !ok {
			return nil
		}

		list, err := kube.ListCachedMany[L](ctx)
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not list targets for RuntimeDefinition")
			return nil
		}

		var requests []ctrl.Request

		err = apimeta.EachListItem(list, func(item runtime.Object) error {
			target, ok := item.(client.Object)
			if ok && managerconfig.MatchesAnyGlob(target.GetNamespace(), def.Spec.Match.Namespaces) {
				requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(target)})
			}

			return nil
		})
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not enumerate targets for RuntimeDefinition")
		}

		return requests
	})
}

// SetupWithManager registers DeviceReconciler with the manager.
func (r *DeviceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	err := deviceDefinitionRefIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("register Device definitionRef index: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.Device{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Owns(&resourcev1.ResourceClaimTemplate{}).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			runtimeDefinitionWatch[*devicesv1alpha1.DeviceList](mgr.GetClient()),
			builder.WithPredicates(runtimedefinitionctrl.ResolverInputChanged()),
		).
		Watches(
			&devicesv1alpha1.DeviceDefinition{},
			handler.EnqueueRequestsFromMapFunc(
				deviceDefinitionRefIndex.EnqueueMapper(
					mgr.GetClient(),
					func() client.ObjectList {
						return new(devicesv1alpha1.DeviceList)
					},
					nil,
				),
			),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Named("device").
		Complete(r)
}

// Each reconcile targets one Pod, including when adopting a warm Pod.
// Open lazily so reconciles without lifecycle RPCs need no connection.
func (r *DeviceReconciler) lifecycleForPod(ctx context.Context, podIP, token string) (LifecycleClient, error) {
	state := deviceStateFromContext(ctx)
	if state.lifecycle != nil {
		return state.lifecycle, nil
	}

	lifecycle, err := r.NewLifecycleClient(podIP, token)
	if err != nil {
		return nil, err
	}

	state.lifecycle = lifecycle

	return lifecycle, nil
}

func (r *DeviceReconciler) resumeGuest(ctx context.Context, podIP, token string) error {
	lifecycle, err := r.lifecycleForPod(ctx, podIP, token)
	if err != nil {
		return err
	}

	_, err = lifecycle.Resume(ctx, new(devicev1alpha1.ResumeRequest))

	return err
}

func (r *DeviceReconciler) getRunner() *reconcilex.Runner[*devicesv1alpha1.Device] {
	r.runnerOnce.Do(func() {
		if r.NewLifecycleClient == nil {
			r.NewLifecycleClient = func(podIP, token string) (LifecycleClient, error) {
				return devicesv1.NewClient(podIP, token)
			}
		}

		kube := reconcilex.NewKube(
			r.Client,
			reconcilex.WithLiveReader(r.APIReader),
			reconcilex.WithScheme(r.Scheme),
		)

		r.runner = reconcilex.NewRunner(
			"device",
			kube,
			func() *devicesv1alpha1.Device {
				return new(devicesv1alpha1.Device)
			},
			reconcilex.WithRunnerClock[*devicesv1alpha1.Device](r.Clock),
			reconcilex.WithFinalizer(deviceFinalizer, r.finalizeDevice),
			reconcilex.WithRunnerOptimisticLock[*devicesv1alpha1.Device](),
			reconcilex.WithReconciler(reconcilex.Chain(
				r.stepResolveDefinition,
				r.stepPlanRuntime,
				r.stepReconcileSuspended,
				r.ensureCredentials,
				r.ensureRuntime,
				r.stepEnsureNetwork,
				r.stepReconcileLifecycle,
			)),
			reconcilex.WithOnConditionError(func(
				scope *reconcilex.Scope[*devicesv1alpha1.Device],
				ce *reconcilex.ConditionError,
			) {
				dev := scope.Object()
				dev.Status.ObservedGeneration = scope.Generation()
				dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
				conditions.Set(
					&dev.Status.Conditions,
					scope.Generation(),
					devicesv1alpha1.DeviceConditionReady,
					metav1.ConditionFalse,
					ce.Reason,
					ce.Message,
				)
			}),
		)
	})

	return r.runner
}

func (r *DeviceReconciler) stepResolveDefinition(ctx *reconcilex.Context[*devicesv1alpha1.Device]) error {
	dev := ctx.Object()
	dev.Status.ObservedGeneration = ctx.Generation()
	state := deviceStateFromContext(ctx)

	existingPod, err := r.findActivePod(ctx, ctx.Kube(), dev)
	if err != nil {
		return err
	}

	state.existingPod = existingPod

	def, err := ctx.GetCachedOne[*devicesv1alpha1.DeviceDefinition](types.NamespacedName{
		Name: dev.Spec.DefinitionRef.Name,
	})
	if err == nil {
		conditions.Set(
			&dev.Status.Conditions,
			ctx.Generation(),
			devicesv1alpha1.DeviceConditionDefinitionResolved,
			metav1.ConditionTrue,
			"Resolved",
			"DeviceDefinition resolved",
		)

		state.definition = def

		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get DeviceDefinition %s: %w", dev.Spec.DefinitionRef.Name, err)
	}

	msg := fmt.Sprintf("DeviceDefinition %q not found", dev.Spec.DefinitionRef.Name)
	conditions.Set(
		&dev.Status.Conditions,
		ctx.Generation(),
		devicesv1alpha1.DeviceConditionDefinitionResolved,
		metav1.ConditionFalse,
		deviceobj.ReasonDefinitionNotFound,
		msg,
	)

	// Preserve already-running Pods if the DeviceDefinition is deleted.
	if existingPod != nil {
		return reconcilex.Stop()
	}

	return reconcilex.PermanentRejection(deviceobj.ReasonDefinitionNotFound, msg)
}

func (r *DeviceReconciler) stepPlanRuntime(ctx *reconcilex.Context[*devicesv1alpha1.Device]) error {
	dev := ctx.Object()
	state := deviceStateFromContext(ctx)
	def := state.definition

	runtimeDefs, err := ctx.ListCachedMany[*configsv1alpha1.RuntimeDefinitionList]()
	if err != nil {
		return err
	}

	plan, err := deviceobj.PlanRuntime(r.Config.Current(), managerconfig.DeviceInput{
		Device:             dev,
		Definition:         def,
		RuntimeDefinitions: runtimeDefs.Items,
		StaticRCKubeImage:  r.RCKubeImage,
	})
	if err != nil {
		return err
	}

	dev.Status.Platform = def.Spec.Platform
	dev.Status.DriverKind = plan.Driver.Kind()
	dev.Status.Model = plan.Model
	state.plan = plan

	return nil
}

func (r *DeviceReconciler) stepReconcileSuspended(ctx *reconcilex.Context[*devicesv1alpha1.Device]) error {
	dev := ctx.Object()
	if dev.Spec.DesiredState != devicesv1alpha1.DeviceDesiredStateSuspended {
		return nil
	}

	state := deviceStateFromContext(ctx)
	if state.existingPod != nil {
		err := r.stopAndAwaitPodDeletion(ctx, state.existingPod)
		if err != nil {
			return err
		}
	} else if dev.Status.RuntimePodName != "" {
		key := client.ObjectKey{
			Namespace: dev.Namespace,
			Name:      dev.Status.RuntimePodName,
		}

		err := ctx.AwaitDeletedOne[*corev1.Pod](key, suspendAwaitPoll)
		if err != nil {
			dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspending
			conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
			conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
			conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspending", "Suspending Device")

			return err
		}
	}

	dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspended
	dev.Status.RuntimePodName = ""
	dev.Status.RuntimePodIP = ""
	dev.Status.RunningSince = nil
	if dev.Status.SuspendedAt == nil {
		now := metav1.NewTime(ctx.Now())
		dev.Status.SuspendedAt = &now
	}

	dev.Status.Endpoints = nil
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspended", "Device is suspended")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspended", "Device is suspended")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspended", "Device is suspended")

	return reconcilex.Stop()
}

func (r *DeviceReconciler) stopAndAwaitPodDeletion(
	ctx *reconcilex.Context[*devicesv1alpha1.Device],
	pod *corev1.Pod,
) error {
	logger := log.FromContext(ctx)
	dev := ctx.Object()

	dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspending
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspending", "Suspending Device")

	err := ctx.Checkpoint()
	if err != nil {
		return fmt.Errorf("checkpoint Suspending phase for Device %s: %w", dev.Name, err)
	}

	if pod.Status.PodIP != "" && conditions.IsPodReady(pod) {
		tokenSecretName := deviceobj.PodInternalTokenSecretName(pod, dev.Name)

		internalToken, tokErr := r.readSecretToken(ctx, ctx.Kube(), dev.Namespace, tokenSecretName, deviceobj.InternalTokenSecretKey)
		if tokErr != nil {
			logger.Error(tokErr, "Could not read internal token Secret before graceful Stop", "device", dev.Name, "secret", tokenSecretName)
		} else {
			lifecycle, stopErr := r.lifecycleForPod(ctx, pod.Status.PodIP, internalToken)
			if stopErr == nil {
				_, stopErr = lifecycle.Stop(ctx, new(devicev1alpha1.StopRequest))
			}
			if stopErr != nil {
				logger.Error(stopErr, "Graceful Stop RPC failed before deleting Device Pod", "device", dev.Name, "pod", pod.Name)
			}
		}
	}

	return ctx.AwaitDeletedOne[*corev1.Pod](client.ObjectKeyFromObject(pod), suspendAwaitPoll)
}

func (r *DeviceReconciler) stepEnsureNetwork(ctx *reconcilex.Context[*devicesv1alpha1.Device]) error {
	dev := ctx.Object()
	state := deviceStateFromContext(ctx)

	err := r.ensureService(ctx, state.plan.Endpoints)
	if err != nil {
		return err
	}

	dev.Status.ServiceName = deviceobj.DeviceServiceName(dev.Name)
	dev.Status.RuntimePodName = state.pod.Name
	dev.Status.RuntimePodIP = state.pod.Status.PodIP

	podReady := conditions.IsPodReady(state.pod)
	dev.Status.Endpoints = deviceobj.BuildEndpointStatuses(dev, state.plan.Endpoints, podReady)

	return r.reconcileWorkspaceAttachments(ctx, state.accessToken)
}

func (r *DeviceReconciler) stepReconcileLifecycle(ctx *reconcilex.Context[*devicesv1alpha1.Device]) error {
	logger := log.FromContext(ctx)
	dev := ctx.Object()
	state := deviceStateFromContext(ctx)
	pod := state.pod

	if !conditions.IsPodReady(pod) {
		dev.Status.Phase = devicesv1alpha1.DevicePhaseProvisioning
		dev.Status.SuspendedAt = nil

		reason := "PodNotReady"
		message := "Waiting for Device Pod to become Ready"

		if unschedMsg, unsched := conditions.PodUnschedulable(pod); unsched {
			reason = corev1.PodReasonUnschedulable
			if unschedMsg != "" {
				message = unschedMsg
			}
		}

		conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, reason, message)
		conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, reason, "Waiting for Device Pod endpoints")
		conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, reason, message)

		return reconcilex.Stop()
	}

	desiredState := dev.Spec.DesiredState
	if desiredState == "" {
		desiredState = devicesv1alpha1.DeviceDesiredStateRunning
	}

	if desiredState == devicesv1alpha1.DeviceDesiredStatePaused {
		return r.reconcilePaused(ctx, pod, state.internalToken)
	}

	if dev.Status.Phase == devicesv1alpha1.DevicePhasePaused && !state.warmPodResumed && pod.Status.PodIP != "" {
		err := r.resumeGuest(ctx, pod.Status.PodIP, state.internalToken)
		if err != nil {
			return fmt.Errorf("resume Device %s: %w", dev.Name, err)
		}
	}

	var statusResp *devicev1alpha1.GetStatusResponse
	if pod.Status.PodIP != "" {
		resp, done, err := r.reconcileRunningGuestState(ctx, dev, pod, state)
		if err != nil {
			return err
		}

		if done {
			return nil
		}

		statusResp = resp
	}

	now := ctx.Now()
	if dev.Status.RunningSince == nil {
		t := metav1.NewTime(now)
		dev.Status.RunningSince = &t
	}

	dev.Status.SuspendedAt = nil
	dev.Status.Phase = devicesv1alpha1.DevicePhaseRunning
	dev.Status.Endpoints = deviceobj.BuildEndpointStatuses(dev, state.plan.Endpoints, true)
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Running", "Device runtime is Ready")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionTrue, "Ready", "Device endpoints are Ready")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Ready", "Device is Ready")

	// TODO: enforce DeviceSpec.MaxRunDuration once max-session policy is finalized;
	// currently only IdleTimeout auto-suspends idle Devices.
	requeueAfter, suspended := r.evaluateIdleTimeout(dev, state.plan.IdleTimeout.ToValue().Duration, statusResp, now)
	if suspended {
		logger.Info("Suspending idle Device", "name", dev.Name)

		return reconcilex.RequeueAfter(time.Second)
	}

	if requeueAfter > 0 {
		ctx.RequeueAfter(requeueAfter)
	}

	return nil
}

func (r *DeviceReconciler) reconcileRunningGuestState(
	ctx *reconcilex.Context[*devicesv1alpha1.Device],
	dev *devicesv1alpha1.Device,
	pod *corev1.Pod,
	state *deviceReconcileState,
) (*devicev1alpha1.GetStatusResponse, bool, error) {
	logger := log.FromContext(ctx)

	lifecycle, statusErr := r.lifecycleForPod(ctx, pod.Status.PodIP, state.internalToken)

	var statusResp *devicev1alpha1.GetStatusResponse
	if statusErr == nil {
		statusResp, statusErr = lifecycle.GetStatus(ctx, new(devicev1alpha1.GetStatusRequest))
	}

	if statusErr != nil {
		if dev.Status.RunningSince == nil {
			r.setDeviceBooting(ctx, dev, state.plan.Endpoints, "Waiting for Device lifecycle service")
			ctx.RequeueAfter(bootPollInterval)

			return nil, true, nil
		}

		logger.Info("Could not query Device activity; will retry", "device", dev.Name, "error", statusErr.Error())
		ctx.RequeueAfter(bootPollInterval)

		return nil, true, nil
	}

	if statusResp == nil {
		return nil, false, nil
	}

	switch statusResp.GetState() {
	case devicev1alpha1.GuestState_GUEST_STATE_STOPPED:
		startResp, startErr := lifecycle.Start(ctx, new(devicev1alpha1.StartRequest))
		if startErr != nil {
			if isTransientStartError(startErr) {
				logger.Info("Could not start Device guest yet; will retry", "device", dev.Name, "error", startErr.Error())
				r.setDeviceBooting(ctx, dev, state.plan.Endpoints, "Waiting for Device guest start")

				return nil, true, reconcilex.RequeueAfter(bootPollInterval)
			}

			r.setDeviceGuestFailed(ctx, dev, state.plan.Endpoints, fmt.Sprintf("Failed to start Device guest: %v", startErr))

			return nil, true, reconcilex.Stop()
		}

		if startResp.GetState() != devicev1alpha1.GuestState_GUEST_STATE_RUNNING {
			r.setDeviceBooting(ctx, dev, state.plan.Endpoints, "Booting Device guest")
			ctx.RequeueAfter(bootPollInterval)

			return nil, true, nil
		}
	case devicev1alpha1.GuestState_GUEST_STATE_BOOTING:
		msg := statusResp.GetMessage()
		if msg == "" {
			msg = "Booting Device guest"
		}

		r.setDeviceBooting(ctx, dev, state.plan.Endpoints, msg)
		ctx.RequeueAfter(bootPollInterval)

		return nil, true, nil
	case devicev1alpha1.GuestState_GUEST_STATE_FAILED:
		msg := statusResp.GetMessage()
		if msg == "" {
			msg = "Device guest process failed"
		}

		logger.Info("Device guest reported failure", "device", dev.Name, "message", msg)
		r.setDeviceGuestFailed(ctx, dev, state.plan.Endpoints, msg)

		return nil, true, reconcilex.Stop()
	case devicev1alpha1.GuestState_GUEST_STATE_PAUSED:
		err := r.resumeGuest(ctx, pod.Status.PodIP, state.internalToken)
		if err != nil {
			return nil, true, fmt.Errorf("resume Device %s: %w", dev.Name, err)
		}

		r.setDeviceBooting(ctx, dev, state.plan.Endpoints, "Resuming Device guest")
		ctx.RequeueAfter(bootPollInterval)

		return nil, true, nil
	case devicev1alpha1.GuestState_GUEST_STATE_STOPPING:
		r.setDeviceBooting(ctx, dev, state.plan.Endpoints, "Waiting for Device guest transition")
		ctx.RequeueAfter(bootPollInterval)

		return nil, true, nil
	case devicev1alpha1.GuestState_GUEST_STATE_RUNNING, devicev1alpha1.GuestState_GUEST_STATE_UNSPECIFIED:
	}

	return statusResp, false, nil
}

const maxConditionMessageBytes = 16 * 1024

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

func truncateConditionMessage(msg string) string {
	if len(msg) <= maxConditionMessageBytes {
		return msg
	}

	const ellipsis = "..."

	tail := msg[len(msg)-(maxConditionMessageBytes-len(ellipsis)):]

	return ellipsis + tail
}

func (r *DeviceReconciler) setDeviceBooting(
	ctx *reconcilex.Context[*devicesv1alpha1.Device],
	dev *devicesv1alpha1.Device,
	endpoints []devicedef.EndpointSpec,
	message string,
) {
	bounded := truncateConditionMessage(message)
	dev.Status.Phase = devicesv1alpha1.DevicePhaseBooting
	dev.Status.SuspendedAt = nil
	dev.Status.Endpoints = deviceobj.BuildEndpointStatuses(dev, endpoints, false)
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Booting", bounded)
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Booting", "Waiting for Device guest to finish booting")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Booting", bounded)
}

func (r *DeviceReconciler) setDeviceGuestFailed(
	ctx *reconcilex.Context[*devicesv1alpha1.Device],
	dev *devicesv1alpha1.Device,
	endpoints []devicedef.EndpointSpec,
	message string,
) {
	bounded := truncateConditionMessage(message)
	dev.Status.Phase = devicesv1alpha1.DevicePhaseFailed
	dev.Status.SuspendedAt = nil
	dev.Status.Endpoints = deviceobj.BuildEndpointStatuses(dev, endpoints, false)
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "GuestFailed", bounded)
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "GuestFailed", bounded)
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "GuestFailed", bounded)
}

func (r *DeviceReconciler) reconcilePaused(
	ctx *reconcilex.Context[*devicesv1alpha1.Device],
	pod *corev1.Pod,
	internalToken string,
) error {
	dev := ctx.Object()

	if dev.Status.Phase != devicesv1alpha1.DevicePhasePaused && pod.Status.PodIP != "" {
		lifecycle, err := r.lifecycleForPod(ctx, pod.Status.PodIP, internalToken)
		if err != nil {
			return err
		}

		_, err = lifecycle.Pause(ctx, new(devicev1alpha1.PauseRequest))
		if err != nil {
			return fmt.Errorf("pause Device %s: %w", dev.Name, err)
		}
	}

	dev.Status.SuspendedAt = nil
	dev.Status.Phase = devicesv1alpha1.DevicePhasePaused
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Paused", "Device is paused at ~0% CPU")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Paused", "Device is paused")
	conditions.Set(&dev.Status.Conditions, ctx.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Paused", "Device is paused")

	return reconcilex.Stop()
}

func (r *DeviceReconciler) evaluateIdleTimeout(
	dev *devicesv1alpha1.Device,
	idleTimeout time.Duration,
	statusResp *devicev1alpha1.GetStatusResponse,
	now time.Time,
) (time.Duration, bool) {
	if idleTimeout <= 0 {
		// Continue periodic guest health polling even when idle suspension is disabled
		// so unexpected guest or display server crashes surface on Device.status.
		return idlePollInterval, false
	}

	if statusResp == nil {
		return idlePollInterval, false
	}

	if statusResp.GetLastActivityTime() != nil {
		t := metav1.NewTime(statusResp.GetLastActivityTime().AsTime())
		dev.Status.LastActivityTime = &t
	}

	lastActive := dev.Status.RunningSince.Time
	if dev.Status.LastActivityTime != nil && dev.Status.LastActivityTime.After(lastActive) {
		lastActive = dev.Status.LastActivityTime.Time
	}

	if statusResp.GetActiveStreams() == 0 && now.Sub(lastActive) >= idleTimeout {
		dev.Spec.DesiredState = devicesv1alpha1.DeviceDesiredStateSuspended

		return 0, true
	}

	return idlePollInterval, false
}
