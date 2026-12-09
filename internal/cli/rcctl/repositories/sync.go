package repositories

import (
	"context"
	"errors"
	"fmt"
	"time"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SyncClient submits independent requests and reads their durable results.
// A request never changes existing Worktree volumes.
type SyncClient struct{ client.Client }

// Start requests a fetch and reset using the Repository's configured credentials
// and ref. The controller captures configuration when it admits the request.
// A Repository that is missing or has failed is reported without creating a
// request. The request is owned by the Repository, so deleting the Repository
// also deletes requests that never finished.
func (c *SyncClient) Start(ctx context.Context, namespace, repository string) (*repositoriesv1alpha1.RepositorySync, error) {
	parent := new(repositoriesv1alpha1.Repository)

	err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: repository}, parent)
	if err != nil {
		return nil, fmt.Errorf("get Repository %q: %w", repository, err)
	}

	err = storageFailure(meta.FindStatusCondition(parent.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady))
	if err != nil {
		return nil, err
	}

	request := &repositoriesv1alpha1.RepositorySync{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:    namespace,
			GenerateName: repository + "-sync-",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: repositoriesv1alpha1.GroupVersion.String(),
				Kind:       "Repository",
				Name:       parent.Name,
				UID:        parent.UID,
			}},
		},
		Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository}},
	}

	err = c.Create(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("create RepositorySync: %w", err)
	}

	return request, nil
}

// Wait returns only this request's terminal result. Job logs are not required,
// so cleanup of a completed Job does not invalidate a successful request.
func (c *SyncClient) Wait(ctx context.Context, request *repositoriesv1alpha1.RepositorySync) (*repositoriesv1alpha1.RepositorySync, error) {
	current := new(repositoriesv1alpha1.RepositorySync)
	err := wait.PollUntilContextCancel(ctx, 500*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		err := c.Get(ctx, client.ObjectKeyFromObject(request), current)
		if err != nil {
			return false, fmt.Errorf("get: %w", err)
		}

		if current.UID != request.UID {
			return false, errors.New("RepositorySync was replaced")
		}

		condition := meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded)
		if condition == nil || condition.ObservedGeneration != current.Generation || condition.Status == metav1.ConditionUnknown {
			return false, nil
		}

		if condition.Status != metav1.ConditionTrue {
			return false, fmt.Errorf("repository sync failed (%s): %s", condition.Reason, condition.Message)
		}

		return true, nil
	})

	return current, err
}
