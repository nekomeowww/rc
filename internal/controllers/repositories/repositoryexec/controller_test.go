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

package repositoryexecctrl_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryexecctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repositoryexec"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	namespace = "test"
	repoName  = "repo"
)

func repository(status metav1.ConditionStatus, reason string) *repositoriesv1alpha1.Repository {
	return &repositoriesv1alpha1.Repository{
		Name: repoName, Namespace: namespace, UID: "repo-uid", Generation: 1,
		Status: repositoriesv1alpha1.RepositoryStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    repoName,
			Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: status, Reason: reason, ObservedGeneration: 1,
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
}

func exec() *repositoriesv1alpha1.RepositoryExec {
	return &repositoriesv1alpha1.RepositoryExec{
		Name: "run", Namespace: namespace, UID: "run-uid", Generation: 1,
		Spec: repositoriesv1alpha1.RepositoryExecSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repoName}, Command: []string{"git", "status"}},
	}
}

func reconcileOnce(t *testing.T, r *repositoryexecctrl.Reconciler, obj client.Object) reconcile.Result {
	t.Helper()

	result, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(obj)})
	require.NoError(t, err)

	return result
}

func succeeded(t *testing.T, c client.Client, obj *repositoriesv1alpha1.RepositoryExec) *metav1.Condition {
	t.Helper()

	current := new(repositoriesv1alpha1.RepositoryExec)
	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), current))

	return meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.RepositoryExecConditionSucceeded)
}

func TestReconciler(t *testing.T) {
	t.Parallel()

	t.Run("waits for a Repository that is not ready without a requeue", func(t *testing.T) {
		t.Parallel()

		request := exec()
		c := repotest.FakeBuilder(t, repository(metav1.ConditionFalse, "Provisioning"), request).Build()
		r, err := repositoryexecctrl.New(repotest.Kube(c), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileOnce(t, r, request)
		assert.Zero(t, result.RequeueAfter, "the Repository watch wakes the exec")

		condition := succeeded(t, c, request)
		require.NotNil(t, condition)
		assert.Equal(t, metav1.ConditionUnknown, condition.Status)
		assert.Equal(t, "RepositoryNotReady", condition.Reason)
	})

	t.Run("fails at once on a failed Repository and records completion", func(t *testing.T) {
		t.Parallel()

		request := exec()
		c := repotest.FakeBuilder(t, repository(metav1.ConditionFalse, "BootstrapFailed"), request).Build()
		r, err := repositoryexecctrl.New(repotest.Kube(c), repotest.RunnerImage)
		require.NoError(t, err)

		reconcileOnce(t, r, request)

		condition := succeeded(t, c, request)
		require.NotNil(t, condition)
		assert.Equal(t, metav1.ConditionFalse, condition.Status)
		assert.Equal(t, "RepositoryFailed", condition.Reason)

		current := new(repositoriesv1alpha1.RepositoryExec)
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), current))
		assert.NotNil(t, current.Status.CompletedAt)
	})
}

// TestCallBudget pins the cost of a pass over a finished exec: it writes
// nothing, reads nothing outside the cache, and asks for no requeue.
func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a finished exec costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		completed := metav1.NewTime(time.Now().Add(-time.Minute))
		request := exec()
		controllerutil.AddFinalizer(request, repositoryexecctrl.Finalizer)
		request.Status = repositoriesv1alpha1.RepositoryExecStatus{
			JobName:     request.Name,
			CompletedAt: &completed,
			Conditions: []metav1.Condition{
				{Type: repositoriesv1alpha1.RepositoryExecConditionSucceeded, Status: metav1.ConditionTrue, Reason: "Succeeded", ObservedGeneration: 1, LastTransitionTime: completed},
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Succeeded", ObservedGeneration: 1, LastTransitionTime: completed},
			},
		}
		job := &batchv1.Job{
			Name: request.Name, Namespace: namespace,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(request, repositoriesv1alpha1.GroupVersion.WithKind("RepositoryExec"))},
			Spec:            batchv1.JobSpec{TTLSecondsAfterFinished: new(int32(60))},
			Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			}},
		}
		base := repotest.FakeBuilder(t, repository(metav1.ConditionTrue, "RepositoryReady"), request, job).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := repositoryexecctrl.New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileOnce(t, r, request)

		assert.Zero(t, result.RequeueAfter)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a finished exec reads only the cache")
	})
}

func TestCompletedAt(t *testing.T) {
	t.Parallel()

	at := func(minute int) metav1.Time {
		return metav1.NewTime(time.Date(2026, time.January, 1, 0, minute, 0, 0, time.UTC))
	}
	newExec := func(name string, condition metav1.Condition) *repositoriesv1alpha1.RepositoryExec {
		request := exec()
		request.Name, request.UID = name, types.UID(name+"-uid")
		request.Finalizers = []string{repositoryexecctrl.Finalizer}
		request.Status = repositoriesv1alpha1.RepositoryExecStatus{JobName: name, Conditions: []metav1.Condition{condition}}

		return request
	}

	running := newExec("running", metav1.Condition{Type: repositoriesv1alpha1.RepositoryExecConditionSucceeded, Status: metav1.ConditionUnknown, Reason: "CommandRunning", LastTransitionTime: at(0)})
	job := &batchv1.Job{
		Name: running.Name, Namespace: namespace,
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(running, repositoriesv1alpha1.GroupVersion.WithKind("RepositoryExec"))},
		Status: batchv1.JobStatus{
			CompletionTime: new(at(3)),
			Conditions:     []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, LastTransitionTime: at(3)}},
		},
	}
	legacy := newExec("legacy", metav1.Condition{Type: repositoriesv1alpha1.RepositoryExecConditionSucceeded, Status: metav1.ConditionFalse, Reason: "CommandFailed", LastTransitionTime: at(4)})
	legacy.Status.JobName = ""

	c := repotest.FakeBuilder(t, running, legacy, job).Build()
	r, err := repositoryexecctrl.New(repotest.Kube(c), repotest.RunnerImage)
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		exec *repositoriesv1alpha1.RepositoryExec
		want metav1.Time
	}{
		{name: "records the Job completion time", exec: running, want: at(3)},
		{name: "backfills a result recorded before the field existed", exec: legacy, want: at(4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for range 2 {
				reconcileOnce(t, r, tc.exec)

				current := new(repositoriesv1alpha1.RepositoryExec)
				require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(tc.exec), current))
				require.NotNil(t, current.Status.CompletedAt)
				assert.True(t, current.Status.CompletedAt.Equal(&tc.want), "got %s", current.Status.CompletedAt)
			}
		})
	}
}

// jobBlindCache is a cache that has delivered neither the Job nor its Pods.
type jobBlindCache struct{ client.Client }

func (c jobBlindCache) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*batchv1.Job); ok {
		return apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name)
	}

	return c.Client.Get(ctx, key, obj, opts...)
}

func (c jobBlindCache) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.PodList); ok {
		return nil
	}

	return c.Client.List(ctx, list, opts...)
}

// ROOT CAUSE:
//
// Finalize took a Job and Pods that the cache did not show as stopped. An
// exec deleted right after its Job was created, while both informers lagged,
// skipped StopJob, released its writer reservation, and removed its
// finalizer. The Job could then start a Pod beside the next writer.
//
// The release now confirms outside the cache that the Job is gone or
// finished and that its Pods have stopped.
func TestFinalize(t *testing.T) {
	t.Parallel()

	t.Run("does not release a Job that the cache has not shown yet", func(t *testing.T) {
		t.Parallel()

		request := exec()
		request.Finalizers = []string{repositoryexecctrl.Finalizer}
		request.Status.JobName = request.Name
		request.Status.Conditions = []metav1.Condition{{Type: repositoriesv1alpha1.RepositoryExecConditionSucceeded, Status: metav1.ConditionUnknown, Reason: "JobCreated", ObservedGeneration: 1, LastTransitionTime: metav1.Now()}}
		parent := repository(metav1.ConditionTrue, "RepositoryReady")
		job := &batchv1.Job{Name: request.Name, Namespace: namespace}
		require.NoError(t, controllerutil.SetControllerReference(request, job, k8stest.NewScheme(t)))

		c := repotest.FakeBuilder(t, parent, request, job).Build()
		holder := volumeaccess.Holder(volumeaccess.KindRepositoryExec, request, volumeaccess.Write)
		gate := volumeaccess.Gate{Client: c, Reader: c}
		_, err := holdset.Update(t.Context(), gate.Store(parent), func(_ client.Object, state *holdset.State) (bool, error) {
			state.Put(holder)
			return true, nil
		})
		require.NoError(t, err)
		require.NoError(t, c.Delete(t.Context(), request))

		r, err := repositoryexecctrl.New(repotest.SplitKube(jobBlindCache{Client: c}, c), repotest.RunnerImage)
		require.NoError(t, err)
		reconcileOnce(t, r, request)

		busy, err := gate.Busy(t.Context(), parent, "next-writer")
		require.NoError(t, err)
		assert.True(t, busy, "the writer reservation outlives a Job that may still start a Pod")
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(request), new(repositoriesv1alpha1.RepositoryExec)), "the finalizer stays")

		current := new(batchv1.Job)
		err = c.Get(t.Context(), client.ObjectKeyFromObject(job), current)
		assert.True(t, apierrors.IsNotFound(err) || !current.DeletionTimestamp.IsZero(), "the Job is stopped")
	})
}
