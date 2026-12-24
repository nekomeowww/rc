package repositories

import (
	"context"
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// setRepositoryStorageReady applies an operation result only to the captured
// Repository UID and generation. A late result cannot update a newer spec.
func setRepositoryStorageReady(
	ctx context.Context,
	cur client.Client,
	repository *repositoriesv1alpha1.Repository,
	status metav1.ConditionStatus,
	reason string,
	message string,
	claimName string,
	lastUpdatedAt *metav1.Time,
) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		cur,
		cur.Status(),
		client.ObjectKeyFromObject(repository),
		func() *repositoriesv1alpha1.Repository { return new(repositoriesv1alpha1.Repository) },
		func(current *repositoriesv1alpha1.Repository) (bool, error) {
			if current.UID != repository.UID || current.Generation != repository.Generation {
				return false, nil
			}

			before := current.Status.DeepCopy()

			current.Status.ObservedGeneration = repository.Generation
			if claimName != "" {
				current.Status.VolumeClaimName = claimName
			}

			if lastUpdatedAt != nil {
				current.Status.LastUpdatedAt = lastUpdatedAt.DeepCopy()
			}

			conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.RepositoryConditionStorageReady, status, reason, message)

			return current.Status.ObservedGeneration != before.ObservedGeneration ||
				current.Status.VolumeClaimName != before.VolumeClaimName ||
				!equality.Semantic.DeepEqual(current.Status.LastUpdatedAt, before.LastUpdatedAt) ||
				!slices.Equal(current.Status.Conditions, before.Conditions), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

// setRepositorySubmodulesReady records the submodule outcome of a checkout of
// the captured Repository UID and generation. The condition is removed when
// the Repository has no submodule policy.
func setRepositorySubmodulesReady(ctx context.Context, cur client.Client, repository *repositoriesv1alpha1.Repository, failures []string) error {
	return reconcilex.PatchStatusOnConflict(
		ctx,
		cur,
		cur.Status(),
		client.ObjectKeyFromObject(repository),
		func() *repositoriesv1alpha1.Repository { return new(repositoriesv1alpha1.Repository) },
		func(current *repositoriesv1alpha1.Repository) (bool, error) {
			if current.UID != repository.UID || current.Generation != repository.Generation {
				return false, nil
			}

			before := append([]metav1.Condition(nil), current.Status.Conditions...)

			switch {
			case current.Spec.Submodules == nil:
				meta.RemoveStatusCondition(&current.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady)
			case len(failures) == 0:
				conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.RepositoryConditionSubmodulesReady, metav1.ConditionTrue, "SubmodulesUpdated", "Every submodule is at its recorded commit")
			default:
				conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.RepositoryConditionSubmodulesReady, metav1.ConditionFalse, "SubmoduleUpdateFailed", repoobj.SubmoduleFailureMessage(failures))
			}

			return !slices.Equal(current.Status.Conditions, before), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}
