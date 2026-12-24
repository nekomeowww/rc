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

// Package repositoryctrl reconciles Repository: one persistent parent volume
// per Repository, bootstrapped from the configured remote, and the access
// mirror of its reservations.
package repositoryctrl

import (
	"context"
	"errors"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/holders"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories/finalizers,verbs=update
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=credentials,verbs=get
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees;repositorysyncs;repositoryexecs,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch

// Conditions is the condition set of a Repository. SubmodulesReady and
// DeletionBlocked are retained results that no phase owns: the storage phase
// sets SubmodulesReady from the bootstrap or the RepositorySync that holds
// the Repository, and only a deleting Repository reports DeletionBlocked.
var Conditions = reconcilex.ConditionSet{
	Ready:       repositoriesv1alpha1.RepositoryConditionReady,
	ReadyReason: reasonRepositoryReady,
	Types: []reconcilex.ConditionType{
		{Name: repositoriesv1alpha1.RepositoryConditionStorageReady, Polarity: reconcilex.TrueIsHealthy, CountsTowardReady: true},
	},
	Retained: []string{
		repositoriesv1alpha1.RepositoryConditionSubmodulesReady,
		repositoriesv1alpha1.RepositoryConditionDeletionBlocked,
	},
}

// Reconciler reconciles Repository objects.
type Reconciler struct {
	*reconcilex.Reconciler[*repositoriesv1alpha1.Repository]
}

// New builds the Repository Reconciler. runnerImage runs the bootstrap
// checkout.
//
// A Repository holds no finalizer: Kubernetes garbage collection removes its
// parent volume, and DeletionBlocked reports what deletion waits on.
func New(kube *reconcilex.Kube, runnerImage string, opts ...reconcilex.Option) (*Reconciler, error) {
	if runnerImage == "" {
		return nil, errors.New("repository runner image must not be empty")
	}

	reconciler, err := reconcilex.New("repository", kube, reconcilex.Controller[*repositoriesv1alpha1.Repository, *pass]{
		Conditions:           Conditions,
		ConditionsOf:         func(r *repositoriesv1alpha1.Repository) *[]metav1.Condition { return &r.Status.Conditions },
		ObservedGenerationOf: func(r *repositoriesv1alpha1.Repository) *int64 { return &r.Status.ObservedGeneration },
		NewState: func(p *reconcilex.Pass[*repositoriesv1alpha1.Repository]) (*pass, error) {
			return newPass(p, runnerImage)
		},
		Phases: []reconcilex.Phase[*pass]{
			// sweep.go: removes reservations whose owner was force-deleted.
			{Name: "SweepHolders", Act: sweepHolders},
			// storage.go: the parent volume, its bootstrap checkout, and the
			// RepositorySync that resets it (sync.go). Owns
			// status.volumeClaimName and status.lastUpdatedAt.
			{Owns: repositoriesv1alpha1.RepositoryConditionStorageReady, Observe: observeStorage, Act: reconcileStorage},
			// release.go: releases the bootstrap reservation once its result
			// is recorded.
			{Name: "ReleaseBootstrap", Act: releaseBootstrap},
			// sync.go: releases the reservation of an ended RepositorySync
			// once its outcome is recorded.
			{Name: "ReleaseSync", Act: releaseSync},
			// access.go: mirrors the reservations in status.access.
			{Name: "PublishAccess", Act: publishAccess},
		},
		// deletion.go: reports what a deleting Repository waits on.
		ObserveDeletion: observeDeletion,
	}, opts...)
	if err != nil {
		return nil, err
	}

	return &Reconciler{Reconciler: reconciler}, nil
}

// SetupWithManager builds the Reconciler and registers it with mgr.
func SetupWithManager(mgr ctrl.Manager, runnerImage string) error {
	kube := reconcilex.NewKube(mgr.GetClient(), reconcilex.WithLiveReader(mgr.GetAPIReader()), reconcilex.WithScheme(mgr.GetScheme()))

	reconciler, err := New(kube, runnerImage)
	if err != nil {
		return err
	}

	err = repoindex.Register(context.Background(), mgr.GetFieldIndexer())
	if err != nil {
		return fmt.Errorf("register Repository indexes: %w", err)
	}

	cache := mgr.GetClient()
	ownerDeleted := handler.EnqueueRequestsFromMapFunc(holders.RepositoriesOf)

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.Repository{}).
		// The parent volume, and the clones that read it: a pending clone
		// keeps writers waiting and a stale reservation from being swept.
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForClaim(cache, repoindex.Repositories))).
		Owns(&batchv1.Job{}).
		// The Job of a RepositorySync keeps the sync's reservation until it
		// stops; checkout Jobs name their Repository in a label.
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(checkoutJobRepository)).
		// A Job of another owner that holds the bootstrap Job name blocks
		// the bootstrap until it is deleted.
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForBootstrapJob(cache, func() client.ObjectList { return new(repositoriesv1alpha1.RepositoryList) }))).
		// Consumers change the access Lease; it is owned, not controlled.
		Watches(&coordinationv1.Lease{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForAccessLease(cache, repoindex.Repositories))).
		// Pods of the parent volume keep a deleting Repository waiting and a
		// stale reservation from being swept.
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForPod(cache, repoindex.Repositories))).
		// StorageReady is derived from the RepositorySync that holds the
		// Repository, so every change of a sync wakes its Repository.
		Watches(&repositoriesv1alpha1.RepositorySync{}, ownerDeleted).
		// An owner deleted without releasing its reservation leaves it stale.
		Watches(&repositoriesv1alpha1.RepositoryExec{}, ownerDeleted, builder.WithPredicates(holders.OnDelete)).
		Watches(&repositoriesv1alpha1.Worktree{}, ownerDeleted, builder.WithPredicates(holders.OnDelete)).
		Watches(&workspacesv1alpha1.Workspace{}, ownerDeleted, builder.WithPredicates(holders.OnDelete)).
		Named("repositories-repository").
		Complete(reconciler)
}

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.Repository]

	runnerImage string
	// persisted is the Repository as read at the start of the pass. The
	// access gate compares it with the API before it admits the bootstrap,
	// and the release phase reads the recorded result from it.
	persisted *repositoriesv1alpha1.Repository
	// lease is the access Lease from the cache, or nil.
	lease  *coordinationv1.Lease
	holder holdset.Holder
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.Repository], runnerImage string) (*pass, error) {
	repository := p.Object()

	lease, err := p.Get[coordinationv1.Lease](repositoryaccess.LeaseKey(repository))
	if err != nil {
		return nil, err
	}

	return &pass{
		Pass:        p,
		runnerImage: runnerImage,
		persisted:   repository.DeepCopy(),
		lease:       lease,
		holder:      repositoryaccess.Holder(repositoryaccess.KindRepository, repository, repositoryaccess.Write),
	}, nil
}

func (req *pass) gate() repositoryaccess.Gate {
	return repositoryaccess.Gate{Client: req.Kube().Client(), Reader: req.Kube().LiveReader()}
}

// reservations returns the hold set of the cached access Lease. An
// unreadable Lease reads as one unknown holder, so nothing treats it as free.
func (req *pass) reservations() holdset.State {
	if req.lease == nil {
		return holdset.State{}
	}

	state, err := repositoryaccess.Decode(req.lease)
	if err != nil {
		return holdset.State{Holders: []holdset.Holder{{Kind: "Unknown"}}}
	}

	return state
}

// cachedReader reads from the manager cache.
func (req *pass) cachedReader() client.Reader {
	return req.Kube().Client()
}

// checkoutJobRepository maps a checkout Job to the Repository its label
// names.
func checkoutJobRepository(_ context.Context, obj client.Object) []reconcile.Request {
	name := obj.GetLabels()[metadata.LabelRepository]
	if name == "" {
		return nil
	}

	return []reconcile.Request{{Namespace: obj.GetNamespace(), Name: name}}
}
