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

// Package warmpoolctrl reconciles WorkspaceWarmPools: it resolves the pool's
// runtime through the shared RuntimeDefinition resolver, recycles idle warm
// Pods whose plan or phase no longer fits, and keeps spec.replicas available
// warm Pods with their pre-provisioned Home PVCs.
package warmpoolctrl

import (
	"context"
	"errors"
	"fmt"
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Condition reasons this controller reports.
const (
	reasonReady    = "Ready"
	reasonResolved = "Resolved"
	reasonWarming  = "Warming"
)

// conditionSet is the WorkspaceWarmPool condition vocabulary. Ready copies
// the first counted condition that is not healthy, in this order.
var conditionSet = &reconcilex.ConditionSet{
	Ready:       workspacesv1alpha1.WorkspaceConditionReady,
	ReadyReason: reasonReady,
	Types: []*reconcilex.ConditionType{
		{Name: workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved, CountsTowardReady: true},
		{Name: workspacesv1alpha1.WorkspaceWarmPoolConditionReplicasReady, CountsTowardReady: true},
	},
}

// newController returns the WorkspaceWarmPool phase table. Each row names
// the file of the phase and the status fields it owns.
func newController(r *WorkspaceWarmPoolReconciler) (*reconcilex.Controller[*workspacesv1alpha1.WorkspaceWarmPool, *pass], error) {
	runtimeResolved, err := NewRuntimeResolvedPhase()(NewRuntimeResolvedPhaseParams{
		Config:         r.Config,
		RolloutMetrics: r.RolloutMetrics,
	})
	if err != nil {
		return nil, err
	}

	replicas, err := NewReplicasPhase()(NewReplicasPhaseParams{})
	if err != nil {
		return nil, err
	}

	return reconcilex.NewController[*workspacesv1alpha1.WorkspaceWarmPool, *pass](
		conditionSet,
		func(pool *workspacesv1alpha1.WorkspaceWarmPool) *[]metav1.Condition {
			return &pool.Status.Conditions
		},
		newPass,
		[]*reconcilex.Phase[*pass]{
			// runtime_definition.go: resolves the manager config and the
			// Workspace Plan the pool's Pods share with the Workspaces that
			// claim them.
			{
				Owns:    workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved,
				Handler: runtimeResolved,
			},
			// replica_recycle.go: deletes terminal, outdated, and surplus idle warm
			// Pods with their pool-owned PVCs. It runs while the runtime is
			// rejected, so a pool scaled to zero still drains.
			{
				Name: "Recycle",
				// templateHash from RuntimeResolved. "" means there is
				// no current plan, so no idle Pod counts as outdated.
				After:   []string{workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved},
				Handler: reconcilex.ActFunc[*pass](recycle),
			},
			// replica_create.go: creates missing warm Pods. Owns
			// status.totalReplicas and status.readyReplicas.
			{
				Owns:  workspacesv1alpha1.WorkspaceWarmPoolConditionReplicasReady,
				Needs: []string{workspacesv1alpha1.WorkspaceWarmPoolConditionRuntimeResolved},
				// available from Recycle, which drops the Pods it deleted.
				// newPass fills it first, and Recycle needs nothing, so it
				// always runs, and its error ends the pass before this
				// phase counts Pods it may have deleted.
				After:   []string{"Recycle"},
				Handler: replicas,
			},
		},
		reconcilex.WithObservedGeneration(func(pool *workspacesv1alpha1.WorkspaceWarmPool) *int64 {
			return &pool.Status.ObservedGeneration
		}),
	), nil
}

// WorkspaceWarmPoolReconciler maintains pre-booted Linux Workspace runtime Pods
// and pre-provisioned PVCs for each WorkspaceWarmPool.
type WorkspaceWarmPoolReconciler struct {
	client.Client

	APIReader          client.Reader
	Scheme             *runtime.Scheme
	Config             *managerconfig.Store
	RolloutMetrics     *managerconfig.RolloutMetrics
	ConfigReloadEvents <-chan event.GenericEvent
	Clock              clock.PassiveClock

	once       sync.Once
	reconciler *reconcilex.Reconciler[*workspacesv1alpha1.WorkspaceWarmPool]
	buildErr   error
	// hooks adds the reconcilex hooks the manager carries. SetupWithManager
	// sets it before the first build.
	hooks reconcilex.Option
}

// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspacewarmpools/finalizers,verbs=update

// Reconcile runs one pass over a WorkspaceWarmPool.
func (r *WorkspaceWarmPoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	rec, err := r.build()
	if err != nil {
		return ctrl.Result{}, err
	}

	return rec.Reconcile(ctx, req)
}

// SetupWithManager builds the phase table, failing on a bad table or a
// missing manager config, and registers the controller with its watches.
func (r *WorkspaceWarmPoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.hooks = reconcilex.WithManagerHooks(mgr)

	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}

	if r.Config.Current() == nil {
		return errors.New("set up WorkspaceWarmPool controller: manager config store must be configured")
	}

	_, err := r.build()
	if err != nil {
		return err
	}

	ctrlBuilder := ctrl.NewControllerManagedBy(mgr).
		For(&workspacesv1alpha1.WorkspaceWarmPool{}).
		// A claim moves a Pod to its Workspace. The owner handler maps the
		// old object too, so the pool sees the claim and replenishes.
		Owns(&corev1.Pod{}).
		Watches(
			&configsv1alpha1.RuntimeDefinition{},
			reconcilex.NewWatchHandler(runtimedefinitionctrl.NamespaceMapper[workspacesv1alpha1.WorkspaceWarmPoolList](mgr.GetClient())),
			builder.WithPredicates(runtimedefinitionctrl.ResolverInputChanged()),
		)
	if r.ConfigReloadEvents != nil {
		ctrlBuilder = ctrlBuilder.WatchesRawSource(source.Channel(r.ConfigReloadEvents, &handler.EnqueueRequestForObject{}))
	}

	return ctrlBuilder.Named("workspaces-warmpool").Complete(r)
}

// build creates the reconcilex.Reconciler once, so its expectations and
// stale-read guard live as long as the controller. SetupWithManager calls it
// first; tests that call Reconcile directly build it on the first pass.
func (r *WorkspaceWarmPoolReconciler) build() (*reconcilex.Reconciler[*workspacesv1alpha1.WorkspaceWarmPool], error) {
	r.once.Do(func() {
		live := r.APIReader
		if live == nil {
			live = r.Client
		}

		kube := reconcilex.NewKube(r.Client, reconcilex.WithLiveReader(live), reconcilex.WithScheme(r.Scheme))

		ctl, err := newController(r)
		if err != nil {
			r.buildErr = fmt.Errorf("build WorkspaceWarmPool controller: %w", err)
			return
		}

		r.reconciler, r.buildErr = reconcilex.New(
			"workspaces-warmpool",
			kube,
			ctl,
			reconcilex.WithClock(r.Clock),
			r.hooks,
		)
		if r.buildErr != nil {
			r.buildErr = fmt.Errorf("build WorkspaceWarmPool controller: %w", r.buildErr)
		}
	})

	return r.reconciler, r.buildErr
}
