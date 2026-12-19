package repositories

import (
	"context"
	"fmt"
	"slices"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const repositoryOperationFinalizer = "repositories.rc.ayaka.io/parent-access"

// A lost Job alone does not prove that its Pods have stopped.
func activeJobPods(ctx context.Context, reader client.Reader, namespace, jobName string) (bool, error) {
	pods := new(corev1.PodList)

	err := reader.List(ctx, pods, client.InNamespace(namespace), client.MatchingLabels{batchv1.JobNameLabel: jobName})
	if err != nil {
		return false, fmt.Errorf("list: %w", err)
	}

	for _, pod := range pods.Items {
		if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
			return true, nil
		}
	}

	return false, nil
}

func removeOperationFinalizer(ctx context.Context, cur client.Client, owner client.Object) error {
	if controllerutil.ContainsFinalizer(owner, repositoryOperationFinalizer) {
		before := owner.DeepCopyObject().(client.Object)
		controllerutil.RemoveFinalizer(owner, repositoryOperationFinalizer)

		err := cur.Patch(ctx, owner, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("patch: %w", err)
		}
	}

	return nil
}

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
