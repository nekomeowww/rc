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
	"fmt"
	"sync"
	"time"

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
	"github.com/nekomeowww/rc/internal/deviceclient"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	deviceFinalizer  = "devices.rc.ayaka.io/workspace-attachments"
	idlePollInterval = 30 * time.Second
	suspendAwaitPoll = 2 * time.Second
)

// LifecycleClient communicates with the internal DeviceLifecycleService gRPC
// server running inside a Device Pod.
type LifecycleClient interface {
	GetStatus(ctx context.Context, podIP, token string) (*devicev1alpha1.GetStatusResponse, error)
	Start(ctx context.Context, podIP, token string) error
	Pause(ctx context.Context, podIP, token string) error
	Resume(ctx context.Context, podIP, token string) error
	Stop(ctx context.Context, podIP, token string, opts ...deviceclient.StopOption) error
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
	plan           *deviceRuntimePlan
	accessToken    string
	internalToken  string
	pod            *corev1.Pod
	warmPodResumed bool
}

func withDeviceState(ctx context.Context) context.Context {
	return context.WithValue(ctx, deviceStateContextKey{}, &deviceReconcileState{})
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

	APIReader       client.Reader
	Scheme          *runtime.Scheme
	Recorder        events.EventRecorder
	LifecycleClient LifecycleClient
	Config          *managerconfig.Store
	RCKubeImage     string
	Clock           clock.PassiveClock

	runnerOnce sync.Once
	runner     *reconcilex.Runner[*devicesv1alpha1.Device]
	lifecycle  LifecycleClient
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
	return r.getRunner().Reconcile(withDeviceState(ctx), req)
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
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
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

func (r *DeviceReconciler) getRunner() *reconcilex.Runner[*devicesv1alpha1.Device] {
	r.runnerOnce.Do(func() {
		if r.LifecycleClient != nil {
			r.lifecycle = r.LifecycleClient
		} else {
			r.lifecycle = deviceclient.NewLifecycleClient()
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
			reconcilex.WithClock[*devicesv1alpha1.Device](r.Clock),
			reconcilex.WithEventRecorder[*devicesv1alpha1.Device](r.Recorder),
			reconcilex.WithFinalizer(deviceFinalizer, r.finalizeDevice),
			reconcilex.WithRunnerOptimisticLock[*devicesv1alpha1.Device](),
			reconcilex.WithSteps(
				reconcilex.StepFunc("resolve-definition", r.stepResolveDefinition),
				reconcilex.StepFunc("plan-runtime", r.stepPlanRuntime),
				reconcilex.StepFunc("reconcile-suspended", r.stepReconcileSuspended),
				reconcilex.StepFunc("ensure-credentials", r.stepEnsureCredentials),
				reconcilex.StepFunc("ensure-runtime", r.stepEnsureRuntime),
				reconcilex.StepFunc("ensure-network", r.stepEnsureNetwork),
				reconcilex.StepFunc("reconcile-lifecycle", r.stepReconcileLifecycle),
			),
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

func (r *DeviceReconciler) stepResolveDefinition(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	dev.Status.ObservedGeneration = scope.Generation()
	state := deviceStateFromContext(ctx)

	existingPod, err := r.findActivePod(ctx, scope.Kube(), dev)
	if err != nil {
		return err
	}

	state.existingPod = existingPod

	def, err := scope.Kube().GetCachedOne[*devicesv1alpha1.DeviceDefinition](ctx, types.NamespacedName{
		Name: dev.Spec.DefinitionRef.Name,
	})
	if err == nil {
		conditions.Set(
			&dev.Status.Conditions,
			scope.Generation(),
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
		scope.Generation(),
		devicesv1alpha1.DeviceConditionDefinitionResolved,
		metav1.ConditionFalse,
		reasonDefinitionNotFound,
		msg,
	)

	// Preserve already-running Pods if the DeviceDefinition is deleted.
	if existingPod != nil {
		return reconcilex.Done()
	}

	return reconcilex.PermanentRejection(reasonDefinitionNotFound, msg)
}

func (r *DeviceReconciler) stepPlanRuntime(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	state := deviceStateFromContext(ctx)
	def := state.definition

	runtimeDefs, err := scope.Kube().ListCachedMany[*configsv1alpha1.RuntimeDefinitionList](ctx)
	if err != nil {
		return err
	}

	plan, err := planDeviceRuntime(planInput{
		Definition:         def,
		Manager:            r.Config.Current(),
		StaticRCKubeImage:  r.RCKubeImage,
		RuntimeDefinitions: runtimeDefs.Items,
		Target:             dev.ObjectMeta,
		Spec:               dev.Spec,
		HasExistingPVC:     dev.Status.StateVolumeClaimName != "",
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

func (r *DeviceReconciler) stepReconcileSuspended(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	if dev.Spec.DesiredState != devicesv1alpha1.DeviceDesiredStateSuspended {
		return nil
	}

	state := deviceStateFromContext(ctx)
	if state.existingPod != nil {
		err := r.stopAndAwaitPodDeletion(ctx, scope, state.existingPod)
		if err != nil {
			return err
		}
	} else if dev.Status.RuntimePodName != "" {
		key := client.ObjectKey{
			Namespace: dev.Namespace,
			Name:      dev.Status.RuntimePodName,
		}

		err := scope.Kube().AwaitDeletedOne[*corev1.Pod](ctx, key, suspendAwaitPoll)
		if err != nil {
			dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspending
			conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
			conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
			conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspending", "Suspending Device")

			return err
		}
	}

	dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspended
	dev.Status.RuntimePodName = ""
	dev.Status.RuntimePodIP = ""
	dev.Status.RunningSince = nil
	if dev.Status.SuspendedAt == nil {
		now := metav1.NewTime(scope.Now())
		dev.Status.SuspendedAt = &now
	}

	dev.Status.Endpoints = nil
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspended", "Device is suspended")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspended", "Device is suspended")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspended", "Device is suspended")

	return reconcilex.Done()
}

func (r *DeviceReconciler) stopAndAwaitPodDeletion(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pod *corev1.Pod,
) error {
	logger := log.FromContext(ctx)
	dev := scope.Object()

	dev.Status.Phase = devicesv1alpha1.DevicePhaseSuspending
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Suspending", "Suspending Device")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, "Suspending", "Suspending Device")

	err := scope.Checkpoint(ctx)
	if err != nil {
		return fmt.Errorf("checkpoint Suspending phase for Device %s: %w", dev.Name, err)
	}

	if pod.Status.PodIP != "" && conditions.IsPodReady(pod) {
		tokenSecretName := podInternalTokenSecretName(pod, dev.Name)

		internalToken, tokErr := r.readSecretToken(ctx, scope.Kube(), dev.Namespace, tokenSecretName, internalTokenSecretKey)
		if tokErr != nil {
			logger.Error(tokErr, "Could not read internal token Secret before graceful Stop", "device", dev.Name, "secret", tokenSecretName)
		} else {
			stopErr := r.lifecycle.Stop(ctx, pod.Status.PodIP, internalToken)
			if stopErr != nil {
				logger.Error(stopErr, "Graceful Stop RPC failed before deleting Device Pod", "device", dev.Name, "pod", pod.Name)
			}
		}
	}

	return scope.Kube().AwaitDeletedOne[*corev1.Pod](ctx, client.ObjectKeyFromObject(pod), suspendAwaitPoll)
}

func (r *DeviceReconciler) stepEnsureCredentials(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	return r.ensureCredentials(ctx, scope)
}

func (r *DeviceReconciler) stepEnsureRuntime(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	return r.ensureRuntime(ctx, scope)
}

func (r *DeviceReconciler) stepEnsureNetwork(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	dev := scope.Object()
	state := deviceStateFromContext(ctx)

	err := r.ensureService(ctx, scope, state.plan.Endpoints)
	if err != nil {
		return err
	}

	dev.Status.ServiceName = deviceServiceName(dev.Name)
	dev.Status.RuntimePodName = state.pod.Name
	dev.Status.RuntimePodIP = state.pod.Status.PodIP

	podReady := conditions.IsPodReady(state.pod)
	dev.Status.Endpoints = buildEndpointStatuses(dev, state.plan.Endpoints, podReady)

	return r.reconcileWorkspaceAttachments(ctx, scope, state.accessToken)
}

func (r *DeviceReconciler) stepReconcileLifecycle(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
) error {
	logger := log.FromContext(ctx)
	dev := scope.Object()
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

		conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionFalse, reason, message)
		conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, reason, "Waiting for Device Pod endpoints")
		conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionFalse, reason, message)

		return reconcilex.Done()
	}

	desiredState := dev.Spec.DesiredState
	if desiredState == "" {
		desiredState = devicesv1alpha1.DeviceDesiredStateRunning
	}

	if desiredState == devicesv1alpha1.DeviceDesiredStatePaused {
		return r.reconcilePaused(ctx, scope, pod, state.internalToken)
	}

	if dev.Status.Phase == devicesv1alpha1.DevicePhasePaused && !state.warmPodResumed && pod.Status.PodIP != "" {
		err := r.lifecycle.Resume(ctx, pod.Status.PodIP, state.internalToken)
		if err != nil {
			return fmt.Errorf("resume Device %s: %w", dev.Name, err)
		}
	}

	now := scope.Now()
	if dev.Status.RunningSince == nil {
		t := metav1.NewTime(now)
		dev.Status.RunningSince = &t
	}

	dev.Status.SuspendedAt = nil
	dev.Status.Phase = devicesv1alpha1.DevicePhaseRunning
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Running", "Device runtime is Ready")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionTrue, "Ready", "Device endpoints are Ready")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Ready", "Device is Ready")

	// TODO: enforce DeviceSpec.MaxRunDuration once max-session policy is finalized;
	// currently only IdleTimeout auto-suspends idle Devices.
	requeueAfter, suspended := r.checkIdleTimeout(ctx, scope, state.plan.IdleTimeout, pod, state.internalToken, now)
	if suspended {
		logger.Info("Suspending idle Device", "name", dev.Name)

		return reconcilex.RequeueAfter(time.Second)
	}

	if requeueAfter > 0 {
		scope.RequeueAfter(requeueAfter)
	}

	return nil
}

func (r *DeviceReconciler) reconcilePaused(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	pod *corev1.Pod,
	internalToken string,
) error {
	dev := scope.Object()

	if dev.Status.Phase != devicesv1alpha1.DevicePhasePaused && pod.Status.PodIP != "" {
		err := r.lifecycle.Pause(ctx, pod.Status.PodIP, internalToken)
		if err != nil {
			return fmt.Errorf("pause Device %s: %w", dev.Name, err)
		}
	}

	dev.Status.SuspendedAt = nil
	dev.Status.Phase = devicesv1alpha1.DevicePhasePaused
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionRuntimeReady, metav1.ConditionTrue, "Paused", "Device is paused at ~0% CPU")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionEndpointsReady, metav1.ConditionFalse, "Paused", "Device is paused")
	conditions.Set(&dev.Status.Conditions, scope.Generation(), devicesv1alpha1.DeviceConditionReady, metav1.ConditionTrue, "Paused", "Device is paused")

	return reconcilex.Done()
}

func (r *DeviceReconciler) checkIdleTimeout(
	ctx context.Context,
	scope *reconcilex.Scope[*devicesv1alpha1.Device],
	idleTimeout time.Duration,
	pod *corev1.Pod,
	internalToken string,
	now time.Time,
) (time.Duration, bool) {
	dev := scope.Object()

	if idleTimeout <= 0 || pod.Status.PodIP == "" {
		return 0, false
	}

	statusResp, statusErr := r.lifecycle.GetStatus(ctx, pod.Status.PodIP, internalToken)
	if statusErr != nil {
		log.FromContext(ctx).Info("Could not query Device activity; will retry", "device", dev.Name, "error", statusErr.Error())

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
