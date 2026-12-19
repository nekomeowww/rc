package repositories

import (
	"context"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// cleanupWait explains why Worktree cleanup cannot proceed yet. Its reason is
// one of the DeletionBlockedReason* API constants.
type cleanupWait struct {
	reason  string
	message string
}

// holderWait reports holders admitted before the fence closed. A writer is
// reported as WaitingForWriter; readers as WaitingForMounts.
func holderWait(remaining []holdset.Holder) *cleanupWait {
	if len(remaining) == 0 {
		return nil
	}

	writers := make([]string, 0)

	readers := make([]string, 0, len(remaining))

	for _, holder := range remaining {
		name := holder.Kind + "/" + holder.Name
		if holder.Mode == worktrees.Write {
			writers = append(writers, name)
		} else {
			readers = append(readers, name)
		}
	}

	if len(writers) > 0 {
		return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, message: "Waiting for writers to release the Worktree: " + strings.Join(writers, ", ")}
	}

	return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts, message: "Waiting for admitted Workspace mounts to be released: " + strings.Join(readers, ", ")}
}

// cleanupReferenceWait reports Workspaces whose spec still mounts a deleting
// Worktree.
func (r *WorktreeReconciler) cleanupReferenceWait(ctx context.Context, worktree *repositoriesv1alpha1.Worktree) (*cleanupWait, error) {
	blockers, err := r.cleanupReferenceBlockers(ctx, worktree)
	if err != nil || len(blockers) == 0 {
		return nil, err
	}

	return &cleanupWait{reason: repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts, message: "Waiting for Workspaces that mount this Worktree: " + strings.Join(blockers, ", ")}, nil
}

// setDeletionBlocked publishes why the deletion finalizer is waiting. A nil
// wait removes the condition. It writes only while the Worktree is deleting.
func (r *WorktreeReconciler) setDeletionBlocked(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, wait *cleanupWait) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		client.ObjectKeyFromObject(worktree),
		func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) },
		func(current *repositoriesv1alpha1.Worktree) (bool, error) {
			if current.UID != worktree.UID || current.DeletionTimestamp.IsZero() {
				return false, nil
			}

			before := append([]metav1.Condition(nil), current.Status.Conditions...)

			if wait == nil {
				meta.RemoveStatusCondition(&current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionDeletionBlocked)
			} else {
				conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.WorktreeConditionDeletionBlocked, metav1.ConditionTrue, wait.reason, wait.message)
			}

			return !slices.Equal(current.Status.Conditions, before), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// cleanupReferenceBlockers preserves references when deleting a Worktree. An
// explicit PVC DELETE instead waits for admitted/actual consumers; a suspended
// Workspace's desired mount must not strand an unused PVC in Terminating.
// References are read from the indexed cache: they are a conservative check,
// not a lock. The hold set fence makes a mount added after it harmless.
func (r *WorktreeReconciler) cleanupReferenceBlockers(ctx context.Context, worktree *repositoriesv1alpha1.Worktree) ([]string, error) {
	if worktree.DeletionTimestamp.IsZero() {
		return nil, nil
	}

	return worktrees.ReferenceBlockers(ctx, r.Client, worktree.Namespace, worktree.Name)
}

func (r *WorktreeReconciler) setStorageDeletionStatus(ctx context.Context, worktree *repositoriesv1alpha1.Worktree, reason, message string) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		client.ObjectKeyFromObject(worktree),
		func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) },
		func(current *repositoriesv1alpha1.Worktree) (bool, error) {
			before := append([]metav1.Condition(nil), current.Status.Conditions...)

			current.Status.ObservedGeneration = current.Generation
			for _, condition := range []string{repositoriesv1alpha1.WorktreeConditionReady, repositoriesv1alpha1.WorktreeConditionVolumeReady} {
				conditions.Set(&current.Status.Conditions, current.Generation, condition, metav1.ConditionFalse, reason, message)
			}

			return !slices.Equal(current.Status.Conditions, before), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// cloneGate admits a Worktree clone against its source Repository.
func (r *WorktreeReconciler) cloneGate() repositoryaccess.Gate {
	return repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}
}

// releaseClone drops a Worktree's clone reservation. It is idempotent.
func (r *WorktreeReconciler) releaseClone(ctx context.Context, worktree *repositoriesv1alpha1.Worktree) error {
	key := client.ObjectKey{Namespace: worktree.Namespace, Name: worktree.Spec.RepositoryRef.Name}
	return r.cloneGate().ReleaseNamed(ctx, key, repoobj.CloneHolder(worktree).Key())
}
