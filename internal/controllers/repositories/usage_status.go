package repositories

import (
	"context"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// publishUsage mirrors the hold set in status.usedBy and InUse. It runs after
// the other status writers, reads outside the cache, and writes only on change.
func (r *WorktreeReconciler) publishUsage(ctx context.Context, key client.ObjectKey) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		key,
		func() *repositoriesv1alpha1.Worktree { return new(repositoriesv1alpha1.Worktree) },
		func(current *repositoriesv1alpha1.Worktree) (bool, error) {
			state, err := worktrees.Decode(current)
			if err != nil {
				return false, err
			}

			var consumers []string

			if len(state.Holders) == 0 && current.Status.VolumeClaimName != "" {
				consumers, err = volumeclaim.ActivePodsUsingClaim(ctx, r.Client, current.Namespace, current.Status.VolumeClaimName)
				if err != nil {
					return false, err
				}
			}

			beforeStatus := current.Status.DeepCopy()
			current.Status.UsedBy = repoobj.UsageReferences(state.Holders)
			status, reason, message := repoobj.WorktreeInUse(state.Holders, consumers)
			conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.WorktreeConditionInUse, status, reason, message)

			return !equality.Semantic.DeepEqual(*beforeStatus, current.Status), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// publishAccess mirrors the Repository's reservations in status.access. It
// reads outside the cache and writes only on change.
func (r *RepositoryReconciler) publishAccess(ctx context.Context, key client.ObjectKey) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		r.APIReader,
		r.Status(),
		key,
		func() *repositoriesv1alpha1.Repository { return new(repositoriesv1alpha1.Repository) },
		func(current *repositoriesv1alpha1.Repository) (bool, error) {
			_, state, err := (repositoryaccess.Gate{Client: r.Client, Reader: r.APIReader}).Store(current).Load(ctx)
			if err != nil {
				return false, err
			}

			beforeStatus := current.Status.DeepCopy()

			current.Status.Access = nil
			if len(state.Holders) > 0 {
				current.Status.Access = &repositoriesv1alpha1.RepositoryAccessStatus{
					Mode:    string(state.Holders[0].Mode),
					Holders: repoobj.UsageReferences(state.Holders),
				}
			}

			return !equality.Semantic.DeepEqual(*beforeStatus, current.Status), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}
