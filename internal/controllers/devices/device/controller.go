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
	"context"
	"fmt"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/controllers/devices/lifecycleclient"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	deviceFinalizer = "devices.rc.ayaka.io/workspace-attachments"

	// NOTICE: the in-Pod DeviceLifecycleService is a gRPC server that cannot
	// be watched. While the guest boots, starts, or resumes, the controller
	// polls it this often.
	bootPollInterval = 3 * time.Second
	// NOTICE: the same unwatchable service, while the guest runs: polling it
	// surfaces guest and display server crashes on status, and records guest
	// activity for idle suspension.
	healthPollInterval = 30 * time.Second
)

// Condition reasons this controller reports.
const (
	reasonReady              = "Ready"
	reasonResolved           = "Resolved"
	reasonRunning            = "Running"
	reasonPaused             = "Paused"
	reasonBooting            = "Booting"
	reasonGuestFailed        = "GuestFailed"
	reasonPodNotReady        = "PodNotReady"
	reasonPodMissing         = "PodMissing"
	reasonPodTerminating     = "PodTerminating"
	reasonSuspending         = "Suspending"
	reasonSuspended          = "Suspended"
	reasonClaimInFlight      = "WarmPodClaimInFlight"
	reasonPVCMissing         = "PVCMissing"
	reasonStorageTerminating = "StorageTerminating"
	reasonStorageConflict    = "StorageConflict"
	reasonWarmClaimRefused   = "WarmPodClaimRefused"
	reasonCredentialConflict = "CredentialConflict"
	reasonGPUTemplate        = "GPUTemplateUnavailable"
	reasonServiceMissing     = "ServiceMissing"
	reasonServiceConflict    = "ServiceConflict"
	reasonUpToDate           = "UpToDate"
	reasonRuntimeUnresolved  = "RuntimeNotResolved"
)

// LifecycleClient talks to the internal DeviceLifecycleService gRPC server
// inside a Device Pod.
type LifecycleClient interface {
	devicev1alpha1.DeviceLifecycleServiceClient
	Close() error
}

// conditionSet is the Device condition vocabulary. Ready copies the first
// counted condition that is not healthy, in this order.
var conditionSet = &reconcilex.ConditionSet{
	Ready:       devicesv1alpha1.DeviceConditionReady,
	ReadyReason: reasonReady,
	Types: []*reconcilex.ConditionType{
		{Name: devicesv1alpha1.DeviceConditionDefinitionResolved, CountsTowardReady: true},
		{Name: devicesv1alpha1.DeviceConditionRuntimeResolved, CountsTowardReady: true},
		{Name: devicesv1alpha1.DeviceConditionStorageReady, CountsTowardReady: true},
		{Name: devicesv1alpha1.DeviceConditionRuntimeReady, CountsTowardReady: true},
		// A Paused Device is Ready with its endpoints closed, so
		// EndpointsReady does not count toward Ready.
		{Name: devicesv1alpha1.DeviceConditionEndpointsReady},
		// Outdated=True is unhealthy. A Device Pod that runs an older
		// Resolved Runtime still serves, so it does not hold Ready back.
		{Name: devicesv1alpha1.DeviceConditionOutdated, Polarity: reconcilex.FalseIsHealthy},
	},
}

// newController returns the Device phase table. Each row names the file of
// the phase and the status fields it owns.
func newController(reconciler *DeviceReconciler) (*reconcilex.Controller[*devicesv1alpha1.Device, *pass], error) {
	// credentials names the housekeeping phase that later phases name in After.
	const credentials = "Credentials"

	runtimeResolved, err := NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{Config: reconciler.Config, RCKubeImage: reconciler.RCKubeImage})
	if err != nil {
		return nil, err
	}

	storage, err := NewStoragePhase()(NewStoragePhaseParams{})
	if err != nil {
		return nil, err
	}

	runtimeReady, err := NewRuntimePhase()(NewRuntimePhaseParams{NewLifecycleClient: reconciler.NewLifecycleClient})
	if err != nil {
		return nil, err
	}

	endpoints, err := NewEndpointsPhase()(NewEndpointsPhaseParams{})
	if err != nil {
		return nil, err
	}

	outdated, err := NewOutdatedPhase()(NewOutdatedPhaseParams{NewLifecycleClient: reconciler.NewLifecycleClient})
	if err != nil {
		return nil, err
	}

	return reconcilex.NewController[*devicesv1alpha1.Device, *pass](
		conditionSet,
		func(dev *devicesv1alpha1.Device) *[]metav1.Condition {
			return &dev.Status.Conditions
		},
		reconciler.newPass,
		[]*reconcilex.Phase[*pass]{
			// runtime_device_definition.go: reads the DeviceDefinition.
			{
				Owns:    devicesv1alpha1.DeviceConditionDefinitionResolved,
				Handler: reconcilex.ObserveFunc[*pass](observeDefinition),
			},
			// runtime_definition.go: plans the runtime through the shared
			// resolver. Owns status.platform, status.driverKind, status.model.
			{
				Owns:    devicesv1alpha1.DeviceConditionRuntimeResolved,
				Needs:   []string{devicesv1alpha1.DeviceConditionDefinitionResolved},
				Handler: runtimeResolved,
			},
			// access_tokens.go: the access and internal token Secrets. Owns
			// status.accessTokenSecretName.
			{
				Name:    credentials,
				Handler: reconcilex.ActFunc[*pass](ensureCredentials),
			},
			// storage_state.go: claims a warm replica or creates the state PVC.
			// Owns status.stateVolumeClaimName.
			{
				Owns:    devicesv1alpha1.DeviceConditionStorageReady,
				Needs:   []string{devicesv1alpha1.DeviceConditionRuntimeResolved},
				Handler: storage,
			},
			// runtime_pod.go: the Device Pod and its guest. Owns
			// status.phase, status.runtimePodName, status.runtimePodIP,
			// status.runtime, status.runningSince, status.suspendedAt, and
			// status.lastActivityTime. Starting and running also wait for
			// StorageReady, checked in RuntimePhase.Act, because suspending must
			// not: a terminating state PVC waits for the Pod to go.
			{
				Owns:  devicesv1alpha1.DeviceConditionRuntimeReady,
				Needs: []string{devicesv1alpha1.DeviceConditionRuntimeResolved},
				// pod, pvc, and claimedWarmPod from StorageReady, and
				// internalToken from Credentials. A blocked StorageReady
				// leaves pod as newPass read it and claimedWarmPod false;
				// an empty internalToken makes podToken read the Secret.
				After:   []string{credentials, devicesv1alpha1.DeviceConditionStorageReady},
				Handler: runtimeReady,
			},
			// endpoint_service.go: the Service. Owns status.serviceName and
			// status.endpoints.
			{
				Owns:  devicesv1alpha1.DeviceConditionEndpointsReady,
				Needs: []string{devicesv1alpha1.DeviceConditionRuntimeResolved},
				// pod from RuntimeReady, which leaves it as StorageReady or
				// newPass found it when it does not start one.
				After:   []string{devicesv1alpha1.DeviceConditionRuntimeReady},
				Handler: endpoints,
			},
			// runtime_update.go: drift between the Device Pod and the resolved
			// runtime, and its replacement under ReplaceWhenIdle.
			{
				Owns: devicesv1alpha1.DeviceConditionOutdated,
				// plan from RuntimeResolved, and pod and guest from
				// RuntimeReady. A nil plan reports the runtime unresolved,
				// a nil pod reports no drift, and a nil guest, when the
				// pass did not ask, replaces no Pod.
				After: []string{
					devicesv1alpha1.DeviceConditionRuntimeResolved,
					devicesv1alpha1.DeviceConditionRuntimeReady,
				},
				Handler: outdated,
			},
			// workspace_attachments.go: entries in Workspace devices Secrets. Owns
			// status.attachedWorkspaces.
			{
				Name: "WorkspaceAttachments",
				// accessToken from Credentials. Its zero value "" would
				// write an empty token into the Workspace manifests; that
				// cannot happen only because Credentials needs nothing, so
				// it always runs, and its error ends the pass before this
				// phase.
				After:   []string{credentials},
				Handler: reconcilex.ActFunc[*pass](syncAttachments),
			},
		},
		reconcilex.WithFinalizer(deviceFinalizer, finalize),
		reconcilex.WithObservedGeneration(func(dev *devicesv1alpha1.Device) *int64 {
			return &dev.Status.ObservedGeneration
		}),
	), nil
}

// DeviceReconciler reconciles Device resources.
type DeviceReconciler struct {
	client.Client

	APIReader          client.Reader
	Scheme             *runtime.Scheme
	Recorder           events.EventRecorder
	NewLifecycleClient func(podIP, token string) (LifecycleClient, error)
	Config             *managerconfig.Store
	RCKubeImage        string
	Clock              clock.PassiveClock

	once       sync.Once
	reconciler *reconcilex.Reconciler[*devicesv1alpha1.Device]
	buildErr   error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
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

// Reconcile runs one pass over a Device. Lifecycle connections opened during
// the pass are closed when it ends.
func (r *DeviceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rec, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	conns := new(lifecycleConn)
	defer conns.close(ctx)

	return rec.Reconcile(context.WithValue(ctx, lifecycleConnKey{}, conns), req)
}

// SetupWithManager builds the phase table, failing on a bad table, registers
// the field indexes, and registers the controller with its watches.
func (r *DeviceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	_, err := r.build()
	if err != nil {
		return err
	}

	for _, index := range []reconcilex.FieldIndex[*devicesv1alpha1.Device]{
		definitionRefIndex,
		runtimeDefinitionIndex,
	} {
		err = index.Register(context.Background(), mgr)
		if err != nil {
			return fmt.Errorf("register Device field index: %w", err)
		}
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.Device{}).
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.Secret{}).
		Owns(&resourcev1.ResourceClaimTemplate{}).
		// A child name another owner holds: its change wakes the Devices
		// that wait on the conflict.
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(conflictedDevicesMapper(mgr.GetClient()))).
		Watches(&corev1.Service{}, handler.EnqueueRequestsFromMapFunc(conflictedDevicesMapper(mgr.GetClient()))).
		Watches(&resourcev1.ResourceClaimTemplate{}, handler.EnqueueRequestsFromMapFunc(conflictedDevicesMapper(mgr.GetClient()))).
		// Workspace devices Secrets have no controller owner.
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(workspaceDevicesMapper(mgr.GetClient()))).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			reconcilex.NewWatchHandler(runtimeDefinitionMapper(mgr.GetClient())),
			builder.WithPredicates(runtimedefinitionctrl.ResolverInputChanged()),
		).
		Watches(
			&devicesv1alpha1.DeviceDefinition{},
			handler.EnqueueRequestsFromMapFunc(definitionRefIndex.EnqueueMapper(
				mgr.GetClient(),
				func() client.ObjectList { return new(devicesv1alpha1.DeviceList) },
				nil,
			)),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Named("device").
		Complete(r)
}

// build creates the reconcilex.Reconciler once, so its expectations and
// stale-read guard live as long as the controller. SetupWithManager calls it
// first; tests that call Reconcile directly build it on the first pass.
func (r *DeviceReconciler) build() (*reconcilex.Reconciler[*devicesv1alpha1.Device], error) {
	r.once.Do(func() {
		if r.NewLifecycleClient == nil {
			r.NewLifecycleClient = func(podIP, token string) (LifecycleClient, error) {
				return lifecycleclient.NewClient(podIP, token)
			}
		}

		live := r.APIReader
		if live == nil {
			live = r.Client
		}

		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(live), reconcilex.WithScheme(r.Scheme))

		ctl, err := newController(r)
		if err != nil {
			r.buildErr = fmt.Errorf("build Device phase handlers: %w", err)
			return
		}

		r.reconciler, r.buildErr = reconcilex.New(
			"device",
			kube,
			ctl,
			reconcilex.WithClock(r.Clock),
			reconcilex.WithEventRecorder(r.Recorder),
			r.hooks,
		)
		if r.buildErr != nil {
			r.buildErr = fmt.Errorf("build Device controller: %w", r.buildErr)
		}
	})

	return r.reconciler, r.buildErr
}
