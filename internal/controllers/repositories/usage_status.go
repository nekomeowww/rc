package repositories

import (
	"context"

	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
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
