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

// Package worktreectrl reconciles Worktree: one independent child volume
// cloned from its Repository's parent volume, the isolated Git checkout in
// it, and the hold set mirror that tells which Workspaces and WorktreeExecs
// use it.
package worktreectrl

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/holders"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repoindex"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktrees/finalizers,verbs=update
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=repositories.rc.ayaka.io,resources=worktreeexecs,verbs=get;list;watch
// +kubebuilder:rbac:groups=workspaces.rc.ayaka.io,resources=workspaces,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=storage.k8s.io,resources=storageclasses,verbs=get
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch

// Conditions is the condition set of a Worktree. DeletionBlocked is retained
// and no phase owns it: only a deleting Worktree reports it.
var Conditions = &reconcilex.ConditionSet{
	Ready:       repositoriesv1alpha1.WorktreeConditionReady,
	ReadyReason: reasonWorktreeReady,
	Types: []*reconcilex.ConditionType{
		{Name: repositoriesv1alpha1.WorktreeConditionVolumeReady, Polarity: reconcilex.TrueIsHealthy, CountsTowardReady: true},
		{Name: repositoriesv1alpha1.WorktreeConditionCheckoutReady, Polarity: reconcilex.TrueIsHealthy, CountsTowardReady: true},
		{Name: repositoriesv1alpha1.WorktreeConditionInUse, Polarity: reconcilex.FalseIsHealthy},
	},
	Retained: []string{
		repositoriesv1alpha1.WorktreeConditionDeletionBlocked,
	},
}

// reasonWorktreeReady is the reason of Ready=True.
const reasonWorktreeReady = "WorktreeReady"

// Reconciler reconciles Worktree objects.
type Reconciler struct {
	*reconcilex.Reconciler[*repositoriesv1alpha1.Worktree]
}

// New builds the Worktree Reconciler. runnerImage runs the bootstrap
// checkout.
func New(kube *reconcilex.Kube, runnerImage string, opts ...reconcilex.Option) (*Reconciler, error) {
	if runnerImage == "" {
		return nil, errors.New("worktree runner image must not be empty")
	}

	volume, err := NewVolumePhase()(NewVolumePhaseParams{})
	if err != nil {
		return nil, err
	}

	checkout, err := NewCheckoutPhase()(NewCheckoutPhaseParams{RunnerImage: runnerImage})
	if err != nil {
		return nil, err
	}

	usage, err := NewUsagePhase()(NewUsagePhaseParams{})
	if err != nil {
		return nil, err
	}

	reconciler, err := reconcilex.New("worktree", kube, reconcilex.NewController[*repositoriesv1alpha1.Worktree, *pass](
		Conditions,
		func(w *repositoriesv1alpha1.Worktree) *[]metav1.Condition { return &w.Status.Conditions },
		func(p *reconcilex.Pass[*repositoriesv1alpha1.Worktree]) (*pass, error) {
			return newPass(p), nil
		},
		[]*reconcilex.Phase[*pass]{
			// sweep.go: removes holders whose owner was force-deleted.
			{Name: "SweepHolders", Handler: reconcilex.ActFunc[*pass](func(req *pass) (reconcilex.Observation, error) {
				return reconcilex.Observation{}, sweepHolders(req.Pass)
			})},
			// volume.go: the child volume, cloned once from the Repository.
			// Owns status.volumeClaimName, status.sourceVolumeClaimName, and
			// status.worktreePath until the checkout records its own path.
			{Owns: repositoriesv1alpha1.WorktreeConditionVolumeReady, Handler: volume},
			// checkout.go: the Git checkout in the child volume. Owns
			// status.jobName.
			{Owns: repositoriesv1alpha1.WorktreeConditionCheckoutReady, Needs: []string{repositoriesv1alpha1.WorktreeConditionVolumeReady}, Handler: checkout},
			// pods.go: labels the Pods that mount the child volume.
			{Name: "LabelPods", Needs: []string{repositoriesv1alpha1.WorktreeConditionVolumeReady}, Handler: reconcilex.ActFunc[*pass](labelPods)},
			// usage.go: mirrors the hold set. Owns status.usedBy.
			{Owns: repositoriesv1alpha1.WorktreeConditionInUse, Handler: usage},
			// checkout.go: expires the bootstrap Job once its result is
			// recorded.
			{Name: "ExpireBootstrapJob", Handler: reconcilex.ActFunc[*pass](expireBootstrapJob)},
		},
		reconcilex.WithFinalizer(worktreeobj.DeletionFinalizer, finalize),
		reconcilex.WithObservedGeneration(func(w *repositoriesv1alpha1.Worktree) *int64 { return &w.Status.ObservedGeneration }),
	), opts...)
	if err != nil {
		return nil, err
	}

	return &Reconciler{Reconciler: reconciler}, nil
}

// SetupWithManager builds the Reconciler and registers it with mgr.
func SetupWithManager(mgr ctrl.Manager, runnerImage string) error {
	kube := reconcilex.NewKube(mgr.GetClient(), reconcilex.WithLiveReader(mgr.GetAPIReader()), reconcilex.WithScheme(mgr.GetScheme()))

	reconciler, err := New(kube, runnerImage, reconcilex.WithManagerHooks(mgr))
	if err != nil {
		return err
	}

	err = repoindex.Register(context.Background(), mgr.GetFieldIndexer())
	if err != nil {
		return fmt.Errorf("register Repository indexes: %w", err)
	}

	cache := mgr.GetClient()

	return ctrl.NewControllerManagedBy(mgr).
		For(&repositoriesv1alpha1.Worktree{}).
		Owns(&corev1.PersistentVolumeClaim{}).
		Owns(&batchv1.Job{}).
		// A Job of another owner that holds the bootstrap Job name blocks
		// the checkout until it is deleted.
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForBootstrapJob(cache, func() client.ObjectList { return new(repositoriesv1alpha1.WorktreeList) }))).
		// A clone waits for its Repository: readiness, the source volume,
		// and the access Lease that admits it.
		Watches(&repositoriesv1alpha1.Repository{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForRepository(cache, repoindex.CloningWorktrees))).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForClaim(cache, repoindex.CloningWorktrees))).
		Watches(&coordinationv1.Lease{}, handler.EnqueueRequestsFromMapFunc(repoindex.ForAccessLease(cache, repoindex.CloningWorktrees))).
		// Pods of the child volume: labels, deferred checkout results,
		// InUse, and the consumers deletion waits for. Pods of the parent
		// volume: the consumers clone admission waits for.
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(worktreesForPod(cache))).
		// Workspace mounts keep a deleting Worktree waiting, so a mount
		// removed from a spec must wake it: the handler maps the old object
		// of an update too.
		Watches(&workspacesv1alpha1.Workspace{}, reconcilex.NewWatchHandler(worktreesOfWorkspaces), builder.WithPredicates(workspaceMountsChanged)).
		// An owner deleted without releasing its holder leaves it stale.
		Watches(&repositoriesv1alpha1.WorktreeExec{}, handler.EnqueueRequestsFromMapFunc(holders.WorktreesOf), builder.WithPredicates(holders.OnDelete)).
		Named("repositories-worktree").
		Complete(reconciler)
}

// worktreesForPod maps a Pod event to the Worktrees whose volume it mounts,
// and to the Worktrees that clone the Repository whose parent volume it
// mounts: clone admission waits until such Pods stop.
func worktreesForPod(cache client.Reader) handler.MapFunc {
	children := repoindex.WorktreesUsingPod(cache)
	clones := repoindex.ForPod(cache, repoindex.CloningWorktrees)

	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		return append(children(ctx, obj), clones(ctx, obj)...)
	}
}

// worktreesOfWorkspaces maps Workspaces to the Worktrees their specs mount.
func worktreesOfWorkspaces(ctx context.Context, workspaces ...*workspacesv1alpha1.Workspace) []reconcile.Request {
	return lo.FlatMap(workspaces, func(workspace *workspacesv1alpha1.Workspace, _ int) []reconcile.Request {
		return holders.WorktreesOf(ctx, workspace)
	})
}

// workspaceMountsChanged passes the Workspace events that can change what a
// Worktree waits for: creation, deletion, a spec change, and the start or
// end of its deletion. Status updates pass nothing.
var workspaceMountsChanged = predicate.Funcs{
	UpdateFunc: func(e event.UpdateEvent) bool {
		return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
			!e.ObjectOld.GetDeletionTimestamp().Equal(e.ObjectNew.GetDeletionTimestamp()) ||
			!equality.Semantic.DeepEqual(e.ObjectOld.GetFinalizers(), e.ObjectNew.GetFinalizers())
	},
}

// pass is the state one pass shares.
type pass struct {
	*reconcilex.Pass[*repositoriesv1alpha1.Worktree]

	// recordedCheckout is CheckoutReady as read at the start of the pass, or
	// nil.
	recordedCheckout *metav1.Condition
	// claim is the child volume VolumeReady found. It is set whenever
	// VolumeReady is healthy.
	claim *corev1.PersistentVolumeClaim
}

func newPass(p *reconcilex.Pass[*repositoriesv1alpha1.Worktree]) *pass {
	recordedCheckout := meta.FindStatusCondition(p.Object().Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)

	return &pass{
		Pass:             p,
		recordedCheckout: recordedCheckout.DeepCopy(),
	}
}

// cachedReader reads from the manager cache.
func (req *pass) cachedReader() client.Reader {
	return req.Kube().Client()
}
