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

package repositorysyncctrl_test

import (
	"context"
	"errors"
	"testing"

	"github.com/go-openapi/testify/v2/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositorysyncctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositorysync"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
)

func repositoryCondition(t *testing.T, c client.Client, repository *repositoriesv1alpha1.Repository, conditionType string) *metav1.Condition {
	t.Helper()

	current := new(repositoriesv1alpha1.Repository)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(repository), current))

	condition := meta.FindStatusCondition(current.Status.Conditions, conditionType)
	require.NotNil(t, condition, conditionType)

	return condition
}

// ROOT CAUSE:
//
// The RepositorySync controller patched the Repository's StorageReady and
// SubmodulesReady itself, while the Repository controller owns that status
// and derives Ready from it. Starting a sync on a ready Repository persisted
// StorageReady=False/SyncRunning beside Ready=True for the same generation.
//
// The sync now records its result only on itself. The Repository controller
// reads the sync that holds its writer reservation and derives StorageReady,
// SubmodulesReady, and Ready from it in one status write.
func TestSyncParentStatus(t *testing.T) {
	t.Parallel()

	t.Run("a sync pass never writes the Repository status", func(t *testing.T) {
		t.Parallel()

		c, repository, request := syncFixture(t)
		r, err := repositorysyncctrl.New(repotest.Kube(c), syncTestRunnerImage)
		require.NoError(t, err)
		_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
		require.NoError(t, err)

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), new(batchv1.Job)), "the sync started")
		assert.Equal(t, metav1.ConditionTrue, repositoryCondition(t, c, repository, repositoriesv1alpha1.RepositoryConditionStorageReady).Status)
		assert.Equal(t, metav1.ConditionTrue, repositoryCondition(t, c, repository, repositoriesv1alpha1.RepositoryConditionReady).Status)

		reconcileRepository(t, c, repository.Name)
		storage := repositoryCondition(t, c, repository, repositoriesv1alpha1.RepositoryConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, storage.Status)
		assert.Equal(t, repoobj.ReasonSyncRunning, storage.Reason)
		assert.Equal(t, metav1.ConditionFalse, repositoryCondition(t, c, repository, repositoriesv1alpha1.RepositoryConditionReady).Status, "Ready follows StorageReady")
	})
}

// ROOT CAUSE:
//
// A Job of another owner took the sync's Job name after start recorded the
// name and marked the Repository SyncRunning. The next pass ended the sync
// with JobConflict and never repaired the Repository, which kept
// SyncRunning forever: the Repository controller left it to the sync, and
// every later sync waited for bootstrap.
//
// The Repository now derives StorageReady from the sync that holds it, so a
// sync that ends without a result makes it SyncFailed, which a new sync may
// retry.
func TestSyncJobConflict(t *testing.T) {
	t.Parallel()

	t.Run("a new sync can run after a Job name conflict", func(t *testing.T) {
		t.Parallel()

		c, repository, request := syncFixture(t)
		crashed := errors.New("manager stopped")
		// The pass that records the Job name stops before it creates the Job,
		// and another owner takes the name.
		r, err := repositorysyncctrl.New(repotest.Kube(interceptedCreate{Client: c, err: crashed}), syncTestRunnerImage)
		require.NoError(t, err)
		_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(request)})
		require.ErrorIs(t, err, crashed)

		foreign := &batchv1.Job{Name: request.Name, Namespace: request.Namespace}
		require.NoError(t, c.Create(t.Context(), foreign))

		for range 3 {
			reconcileRepository(t, c, repository.Name)
			reconcileSync(t, c, request)
		}

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), request))
		assert.Equal(t, "JobConflict", meta.FindStatusCondition(request.Status.Conditions, repositoriesv1alpha1.RepositorySyncConditionSucceeded).Reason)
		require.NoError(t, c.Delete(t.Context(), foreign))

		retry := &repositoriesv1alpha1.RepositorySync{Name: "retry-sync", Namespace: repository.Namespace, UID: "retry", Generation: 1, Spec: request.Spec}
		require.NoError(t, c.Create(t.Context(), retry))

		for range 3 {
			reconcileRepository(t, c, repository.Name)
			reconcileSync(t, c, retry)
		}

		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(retry), new(batchv1.Job)), "the Repository must not stay SyncRunning: %s", repositoryCondition(t, c, repository, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)
	})
}

// interceptedCreate fails every Job create with err.
type interceptedCreate struct {
	client.Client

	err error
}

func (c interceptedCreate) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if _, ok := obj.(*batchv1.Job); ok {
		return c.err
	}

	return c.Client.Create(ctx, obj, opts...)
}
