package repositories

import (
	"context"
	"fmt"
	"slices"
	"strings"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const repositoryOperationFinalizer = "repositories.rc.ayaka.io/parent-access"

// releaseRepositoryOperation waits for consumers to stop before releasing the
// parent. A lost Job alone is not proof that its Pods have stopped. Deletion
// uses foreground propagation, then removes the operation's finalizer last.
func releaseRepositoryOperation(ctx context.Context, cur client.Client, reader client.Reader, owner client.Object, repositoryName, key, jobName string) (bool, error) {
	if jobName != "" { //nolint:nestif // legacy multi-step branch
		job := new(batchv1.Job)

		err := reader.Get(ctx, client.ObjectKey{Namespace: owner.GetNamespace(), Name: jobName}, job)
		if err != nil && !errors.IsNotFound(err) {
			return false, fmt.Errorf("get: %w", err)
		}

		if err == nil && metav1.IsControlledBy(job, owner) {
			if !owner.GetDeletionTimestamp().IsZero() {
				if job.DeletionTimestamp.IsZero() {
					policy := metav1.DeletePropagationForeground

					err := cur.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &policy})
					if err != nil && !errors.IsNotFound(err) {
						return false, fmt.Errorf("delete: %w", err)
					}
				}

				return false, nil
			}

			if !jobFinished(job) {
				return false, nil
			}

			if job.Spec.TTLSecondsAfterFinished == nil {
				job.Spec.TTLSecondsAfterFinished = new(execJobTTLSeconds)

				err := cur.Update(ctx, job)
				if err != nil {
					return false, fmt.Errorf("update: %w", err)
				}
			}
		}

		pods := new(corev1.PodList)

		err = reader.List(ctx, pods, client.InNamespace(owner.GetNamespace()), client.MatchingLabels{batchv1.JobNameLabel: jobName})
		if err != nil {
			return false, fmt.Errorf("list: %w", err)
		}

		for _, pod := range pods.Items {
			if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
				return false, nil
			}
		}
	}

	err := (repositoryaccess.Gate{Client: cur, Reader: reader}).ReleaseNamed(ctx, client.ObjectKey{Namespace: owner.GetNamespace(), Name: repositoryName}, key)
	if err != nil {
		return false, err
	}

	if controllerutil.ContainsFinalizer(owner, repositoryOperationFinalizer) {
		before := owner.DeepCopyObject().(client.Object)
		controllerutil.RemoveFinalizer(owner, repositoryOperationFinalizer)

		err := cur.Patch(ctx, owner, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return false, fmt.Errorf("patch: %w", err)
		}
	}

	return true, nil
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
				conditions.Set(&current.Status.Conditions, current.Generation, repositoriesv1alpha1.RepositoryConditionSubmodulesReady, metav1.ConditionFalse, "SubmoduleUpdateFailed", submoduleFailureMessage(failures))
			}

			return !slices.Equal(current.Status.Conditions, before), nil
		},
		reconcilex.WithOptimisticLock(),
	)
}

func submoduleFailureMessage(failures []string) string {
	return fmt.Sprintf("%d submodule(s) could not be updated (the recorded commit may no longer exist upstream): %s",
		len(failures), strings.Join(failures, ", "))
}

// submoduleCheckoutFailedMessage explains a checkout that failurePolicy Fail
// stopped, and how to keep the parent usable instead.
func submoduleCheckoutFailedMessage(failures []string) string {
	return submoduleFailureMessage(failures) + "; set spec.submodules.failurePolicy to Continue to keep the parent checkout usable"
}
