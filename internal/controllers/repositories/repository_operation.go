package repositories

import (
	"context"
	"fmt"
	"slices"
	"strings"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const repositoryOperationFinalizer = "repositories.rc.ayaka.io/parent-access"

// releaseRepositoryOperation waits for consumers to stop before releasing the
// parent. A lost Job alone is not proof that its Pods have stopped. Deletion
// uses foreground propagation, then removes the operation's finalizer last.
func releaseRepositoryOperation(ctx context.Context, c client.Client, reader client.Reader, owner client.Object, repositoryName, key, jobName string) (bool, error) {
	if jobName != "" { //nolint:nestif // legacy multi-step branch
		job := new(batchv1.Job)

		err := reader.Get(ctx, client.ObjectKey{Namespace: owner.GetNamespace(), Name: jobName}, job)
		if err != nil && !errors.IsNotFound(err) {
			return false, err
		}

		if err == nil && metav1.IsControlledBy(job, owner) {
			if !owner.GetDeletionTimestamp().IsZero() {
				if job.DeletionTimestamp.IsZero() {
					policy := metav1.DeletePropagationForeground

					err := c.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &policy})
					if err != nil && !errors.IsNotFound(err) {
						return false, err
					}
				}

				return false, nil
			}

			if !jobFinished(job) {
				return false, nil
			}

			if job.Spec.TTLSecondsAfterFinished == nil {
				job.Spec.TTLSecondsAfterFinished = new(execJobTTLSeconds)

				err := c.Update(ctx, job)
				if err != nil {
					return false, err
				}
			}
		}

		pods := new(corev1.PodList)

		err = reader.List(ctx, pods, client.InNamespace(owner.GetNamespace()), client.MatchingLabels{batchv1.JobNameLabel: jobName})
		if err != nil {
			return false, err
		}

		for _, pod := range pods.Items {
			if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
				return false, nil
			}
		}
	}

	err := (repositoryaccess.Gate{Client: c, Reader: reader}).ReleaseNamed(ctx, client.ObjectKey{Namespace: owner.GetNamespace(), Name: repositoryName}, key)
	if err != nil {
		return false, err
	}

	if controllerutil.ContainsFinalizer(owner, repositoryOperationFinalizer) {
		before := owner.DeepCopyObject().(client.Object)
		controllerutil.RemoveFinalizer(owner, repositoryOperationFinalizer)

		err := c.Patch(ctx, owner, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return false, err
		}
	}

	return true, nil
}

// setRepositoryStorageReady applies an operation result only to the captured
// Repository UID and generation. A late result cannot update a newer spec.
func setRepositoryStorageReady(
	ctx context.Context,
	c client.Client,
	repository *repositoriesv1alpha1.Repository,
	status metav1.ConditionStatus,
	reason string,
	message string,
	claimName string,
	lastUpdatedAt *metav1.Time,
) error {
	key := client.ObjectKeyFromObject(repository)

	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		current := new(repositoriesv1alpha1.Repository)

		err := c.Get(ctx, key, current)
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		if current.UID != repository.UID || current.Generation != repository.Generation {
			return nil
		}

		before := current.DeepCopy()

		current.Status.ObservedGeneration = repository.Generation
		if claimName != "" {
			current.Status.VolumeClaimName = claimName
		}

		if lastUpdatedAt != nil {
			current.Status.LastUpdatedAt = lastUpdatedAt.DeepCopy()
		}

		meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
			Type:               repositoriesv1alpha1.RepositoryConditionStorageReady,
			Status:             status,
			ObservedGeneration: current.Generation,
			Reason:             reason,
			Message:            message,
		})

		if current.Status.ObservedGeneration == before.Status.ObservedGeneration &&
			current.Status.VolumeClaimName == before.Status.VolumeClaimName &&
			equality.Semantic.DeepEqual(current.Status.LastUpdatedAt, before.Status.LastUpdatedAt) &&
			slices.Equal(current.Status.Conditions, before.Status.Conditions) {
			return nil
		}

		err = c.Status().Patch(ctx, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("patch Repository status: %w", err)
		}

		return nil
	})
}

// setRepositorySubmodulesReady records the submodule outcome of a checkout of
// the captured Repository UID and generation. The condition is removed when
// the Repository has no submodule policy.
func setRepositorySubmodulesReady(ctx context.Context, c client.Client, repository *repositoriesv1alpha1.Repository, failures []string) error {
	key := client.ObjectKeyFromObject(repository)

	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		current := new(repositoriesv1alpha1.Repository)

		err := c.Get(ctx, key, current)
		if err != nil {
			return client.IgnoreNotFound(err)
		}

		if current.UID != repository.UID || current.Generation != repository.Generation {
			return nil
		}

		before := current.DeepCopy()

		switch {
		case current.Spec.Submodules == nil:
			meta.RemoveStatusCondition(&current.Status.Conditions, repositoriesv1alpha1.RepositoryConditionSubmodulesReady)
		case len(failures) == 0:
			meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
				Type:               repositoriesv1alpha1.RepositoryConditionSubmodulesReady,
				Status:             metav1.ConditionTrue,
				ObservedGeneration: current.Generation,
				Reason:             "SubmodulesUpdated",
				Message:            "Every submodule is at its recorded commit",
			})
		default:
			meta.SetStatusCondition(&current.Status.Conditions, metav1.Condition{
				Type:               repositoriesv1alpha1.RepositoryConditionSubmodulesReady,
				Status:             metav1.ConditionFalse,
				ObservedGeneration: current.Generation,
				Reason:             "SubmoduleUpdateFailed",
				Message:            submoduleFailureMessage(failures),
			})
		}

		if slices.Equal(current.Status.Conditions, before.Status.Conditions) {
			return nil
		}

		err = c.Status().Patch(ctx, current, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		if err != nil {
			return fmt.Errorf("patch Repository submodule status: %w", err)
		}

		return nil
	})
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
