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

// Package devicewarmpoolctrl reconciles DeviceWarmPools: it reads the
// DeviceDefinition, resolves the pool's runtime through the shared
// RuntimeDefinition resolver, recycles idle warm Pods whose pool key or
// phase no longer fits, and keeps spec.replicas available warm Pods with
// their state PVCs and internal-token Secrets.
package devicewarmpoolctrl

import (
	"context"
	"fmt"
	"sync"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Condition reasons this controller reports.
const (
	reasonReady       = "Ready"
	reasonResolved    = "Resolved"
	reasonWarming     = "Warming"
	reasonGPUTemplate = "GPUTemplateUnavailable"
)

// conditionSet is the DeviceWarmPool condition vocabulary. Ready copies the
// first counted condition that is not healthy, in this order.
var conditionSet = &reconcilex.ConditionSet{
	Ready:       devicesv1alpha1.DeviceConditionReady,
	ReadyReason: reasonReady,
	Types: []*reconcilex.ConditionType{
		{Name: devicesv1alpha1.DeviceWarmPoolConditionDefinitionResolved, CountsTowardReady: true},
		{Name: devicesv1alpha1.DeviceWarmPoolConditionRuntimeResolved, CountsTowardReady: true},
		{Name: devicesv1alpha1.DeviceWarmPoolConditionReplicasReady, CountsTowardReady: true},
	},
}

// definitionRefIndex finds the DeviceWarmPools that reference a
// DeviceDefinition.
var definitionRefIndex = reconcilex.FieldIndex[*devicesv1alpha1.DeviceWarmPool]{
	Field: "spec.definitionRef.name",
	Extract: func(pool *devicesv1alpha1.DeviceWarmPool) []string {
		if pool.Spec.DefinitionRef.Name == "" {
			return nil
		}

		return []string{pool.Spec.DefinitionRef.Name}
	},
}

// newController returns the DeviceWarmPool phase table. Each row names the
// file of the phase and the status fields it owns.
func newController(reconciler *DeviceWarmPoolReconciler) (*reconcilex.Controller[*devicesv1alpha1.DeviceWarmPool, *pass], error) {
	runtimeResolved, err := NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{Config: reconciler.Config, RCKubeImage: reconciler.RCKubeImage})
	if err != nil {
		return nil, err
	}

	replicas, err := NewReplicasPhase()(NewReplicasPhaseParams{})
	if err != nil {
		return nil, err
	}

	return reconcilex.NewController[*devicesv1alpha1.DeviceWarmPool, *pass](
		conditionSet,
		func(pool *devicesv1alpha1.DeviceWarmPool) *[]metav1.Condition {
			return &pool.Status.Conditions
		},
		reconciler.newPass,
		[]*reconcilex.Phase[*pass]{
			// definition.go: reads the DeviceDefinition.
			{
				Owns:    devicesv1alpha1.DeviceWarmPoolConditionDefinitionResolved,
				Handler: reconcilex.ObserveFunc[*pass](observeDefinition),
			},
			// runtime_resolved.go: plans the replicas through the shared
			// resolver, with the pool key the claiming Devices compare.
			{
				Owns:    devicesv1alpha1.DeviceWarmPoolConditionRuntimeResolved,
				Needs:   []string{devicesv1alpha1.DeviceWarmPoolConditionDefinitionResolved},
				Handler: runtimeResolved,
			},
			// recycle.go: deletes terminal, outdated, and surplus idle warm
			// Pods with the companions the pool still controls. It runs
			// while the runtime is rejected, so a pool scaled to zero still
			// drains.
			{
				Name:    "Recycle",
				Handler: reconcilex.ActFunc[*pass](recycle),
			},
			// replicas_ready.go: the GPU ResourceClaimTemplate and the
			// missing warm replicas. Owns status.totalReplicas and
			// status.readyReplicas.
			{
				Owns:    devicesv1alpha1.DeviceWarmPoolConditionReplicasReady,
				Needs:   []string{devicesv1alpha1.DeviceWarmPoolConditionRuntimeResolved},
				Handler: replicas,
			},
		},
		reconcilex.WithObservedGeneration(func(pool *devicesv1alpha1.DeviceWarmPool) *int64 {
			return &pool.Status.ObservedGeneration
		}),
	), nil
}

// DeviceWarmPoolReconciler maintains pre-booted, optionally paused standby
// Device Pods and 1:1 writable state PVCs for sub-second claim by new Devices.
type DeviceWarmPoolReconciler struct {
	client.Client

	APIReader   client.Reader
	Scheme      *runtime.Scheme
	Recorder    events.EventRecorder
	Config      *managerconfig.Store
	RCKubeImage string
	Clock       clock.PassiveClock

	once       sync.Once
	reconciler *reconcilex.Reconciler[*devicesv1alpha1.DeviceWarmPool]
	buildErr   error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
}

// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicewarmpools/finalizers,verbs=update
// +kubebuilder:rbac:groups=devices.rc.ayaka.io,resources=devicedefinitions,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=pods;persistentvolumeclaims;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=resource.k8s.io,resources=resourceclaimtemplates,verbs=get;list;watch;create;update;patch;delete

// conflictedPoolsMapper enqueues the DeviceWarmPools in the namespace of a
// ResourceClaimTemplate that report it unavailable, when the template is not
// controlled by a DeviceWarmPool. The Owns handler enqueues only the
// controller owner, so without this watch the deletion or release of a
// conflicting template would wake its owner and never the waiting pool.
func conflictedPoolsMapper(reader client.Reader) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []ctrl.Request {
		if owner := metav1.GetControllerOf(obj); owner != nil &&
			owner.Kind == "DeviceWarmPool" &&
			owner.APIVersion == devicesv1alpha1.GroupVersion.String() {
			return nil
		}

		var list devicesv1alpha1.DeviceWarmPoolList

		err := reader.List(ctx, &list, client.InNamespace(obj.GetNamespace()))
		if err != nil {
			log.FromContext(ctx).Error(err, "Could not list DeviceWarmPools for a conflicting ResourceClaimTemplate", "name", obj.GetName())
			return nil
		}

		var requests []ctrl.Request

		for i := range list.Items {
			pool := &list.Items[i]
			if c := meta.FindStatusCondition(pool.Status.Conditions, devicesv1alpha1.DeviceWarmPoolConditionReplicasReady); c != nil && c.Reason == reasonGPUTemplate {
				requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
			}
		}

		return requests
	}
}

// Reconcile runs one pass over a DeviceWarmPool.
func (r *DeviceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rec, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	return rec.Reconcile(ctx, req)
}

// SetupWithManager builds the phase table, failing on a bad table, registers
// the field index, and registers the controller with its watches.
func (r *DeviceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	_, err := r.build()
	if err != nil {
		return err
	}

	err = definitionRefIndex.Register(context.Background(), mgr)
	if err != nil {
		return fmt.Errorf("register DeviceWarmPool definitionRef index: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&devicesv1alpha1.DeviceWarmPool{}).
		// A claim moves a Pod to its Device. The owner handler maps the old
		// object too, so the pool sees the claim and replenishes.
		Owns(&corev1.Pod{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&corev1.Secret{}).
		Owns(&resourcev1.ResourceClaimTemplate{}).
		// A GPU template name another owner holds: its change wakes the
		// pools that wait on the conflict.
		Watches(&resourcev1.ResourceClaimTemplate{}, handler.EnqueueRequestsFromMapFunc(conflictedPoolsMapper(mgr.GetClient()))).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			reconcilex.NewWatchHandler(runtimedefinitionctrl.NamespaceMapper[devicesv1alpha1.DeviceWarmPoolList](mgr.GetClient())),
			builder.WithPredicates(runtimedefinitionctrl.ResolverInputChanged()),
		).
		Watches(
			&devicesv1alpha1.DeviceDefinition{},
			handler.EnqueueRequestsFromMapFunc(definitionRefIndex.EnqueueMapper(
				mgr.GetClient(),
				func() client.ObjectList { return new(devicesv1alpha1.DeviceWarmPoolList) },
				nil,
			)),
			builder.WithPredicates(predicate.GenerationChangedPredicate{}),
		).
		Named("devicewarmpool").
		Complete(r)
}

// build creates the reconcilex.Reconciler once, so its expectations and
// stale-read guard live as long as the controller. SetupWithManager calls it
// first; tests that call Reconcile directly build it on the first pass.
func (r *DeviceWarmPoolReconciler) build() (*reconcilex.Reconciler[*devicesv1alpha1.DeviceWarmPool], error) {
	r.once.Do(func() {
		live := r.APIReader
		if live == nil {
			live = r.Client
		}

		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(live), reconcilex.WithScheme(r.Scheme))

		ctl, err := newController(r)
		if err != nil {
			r.buildErr = fmt.Errorf("build DeviceWarmPool phase handlers: %w", err)
			return
		}

		r.reconciler, r.buildErr = reconcilex.New(
			"devicewarmpool",
			kube,
			ctl,
			reconcilex.WithClock(r.Clock),
			reconcilex.WithEventRecorder(r.Recorder),
			r.hooks,
		)
		if r.buildErr != nil {
			r.buildErr = fmt.Errorf("build DeviceWarmPool controller: %w", r.buildErr)
		}
	})

	return r.reconciler, r.buildErr
}
