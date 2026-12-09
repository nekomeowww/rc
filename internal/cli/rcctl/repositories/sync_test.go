package repositories

import (
	"context"
	"testing"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func syncTestRepository(status metav1.ConditionStatus, reason, message string) *repositoriesv1alpha1.Repository {
	return &repositoriesv1alpha1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "source", Namespace: repositoryTestNamespace, UID: "source-uid"},
		Status: repositoriesv1alpha1.RepositoryStatus{
			Conditions: []metav1.Condition{{
				Type:    repositoriesv1alpha1.RepositoryConditionStorageReady,
				Status:  status,
				Reason:  reason,
				Message: message,
			}},
		},
	}
}

func syncTestClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))

	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&repositoriesv1alpha1.RepositorySync{}).WithObjects(objects...).Build()
}

func TestSyncWaitUsesRequestResultWithoutJobLogs(t *testing.T) {
	t.Parallel()
	c := syncTestClient(t, syncTestRepository(metav1.ConditionTrue, "RepositoryReady", ""))
	service := SyncClient{Client: c}
	request, err := service.Start(t.Context(), repositoryTestNamespace, "source")
	require.NoError(t, err)

	request.Status.JobName = "already-cleaned-job"
	request.Status.Commit = "resolved-commit"
	request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionTrue, ObservedGeneration: request.Generation}}
	require.NoError(t, c.Status().Update(t.Context(), request))
	result, err := service.Wait(t.Context(), request)
	require.NoError(t, err)
	require.Equal(t, request.Status.Commit, result.Status.Commit)
}

func TestSyncWaitDoesNotAcceptPreviousRequest(t *testing.T) {
	t.Parallel()

	old := &repositoriesv1alpha1.RepositorySync{ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: repositoryTestNamespace}, Status: repositoriesv1alpha1.RepositorySyncStatus{Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionTrue}}}}
	c := syncTestClient(t, old, syncTestRepository(metav1.ConditionTrue, "RepositoryReady", ""))
	service := SyncClient{Client: c}
	request, err := service.Start(t.Context(), repositoryTestNamespace, "source")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err = service.Wait(ctx, request)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSyncStartOwnsRequestByRepository(t *testing.T) {
	t.Parallel()

	repository := syncTestRepository(metav1.ConditionTrue, "RepositoryReady", "")
	c := syncTestClient(t, repository)
	request, err := (&SyncClient{Client: c}).Start(t.Context(), repositoryTestNamespace, repository.Name)
	require.NoError(t, err)

	persisted := new(repositoriesv1alpha1.RepositorySync)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), persisted))
	require.Len(t, persisted.OwnerReferences, 1, "deleting the Repository must garbage-collect its sync requests")
	owner := persisted.OwnerReferences[0]
	require.Equal(t, "Repository", owner.Kind)
	require.Equal(t, repository.Name, owner.Name)
	require.Equal(t, repository.UID, owner.UID)
}

func TestSyncStartFailsFastWithoutCreatingRequest(t *testing.T) {
	t.Parallel()

	for name, scenario := range map[string]struct {
		objects []client.Object
		message string
	}{
		"missing Repository": {
			message: `get Repository "source"`,
		},
		"failed bootstrap": {
			objects: []client.Object{syncTestRepository(metav1.ConditionFalse, bootstrapFailedReason, "fatal: early EOF")},
			message: "repository failed: fatal: early EOF",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := syncTestClient(t, scenario.objects...)
			_, err := (&SyncClient{Client: c}).Start(t.Context(), repositoryTestNamespace, "source")
			require.ErrorContains(t, err, scenario.message)

			requests := new(repositoriesv1alpha1.RepositorySyncList)
			require.NoError(t, c.List(t.Context(), requests))
			require.Empty(t, requests.Items, "a request that cannot run must not be left behind")
		})
	}
}
