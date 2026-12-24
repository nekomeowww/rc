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

package repositoryctrl_test

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	repositoryctrl "github.com/nekomeowww/rc/internal/controllers/repositories/repository"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	namespace = "default"
	repoName  = "parent"
	class     = "csi"
	syncName  = "refresh"
)

func newRepository() *repositoriesv1alpha1.Repository {
	return &repositoriesv1alpha1.Repository{
		Name: repoName, Namespace: namespace, UID: "parent-uid", Generation: 1,
		Spec: repositoriesv1alpha1.RepositorySpec{
			Remote:  repositoriesv1alpha1.RepositoryRemoteSpec{URL: "https://example.com/project.git"},
			Ref:     "refs/heads/main",
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: class, Size: resource.MustParse("1Gi")},
		},
	}
}

// readyRepository returns a Repository whose bootstrap completed, with its
// bound parent volume and completed bootstrap Job.
func readyRepository(t *testing.T) (*repositoriesv1alpha1.Repository, *corev1.PersistentVolumeClaim, *batchv1.Job) {
	t.Helper()

	completed := metav1.Now()
	repository := newRepository()
	claim := repoobj.ParentVolumeClaim(repository, repository.Name)
	require.NoError(t, controllerutil.SetControllerReference(repository, claim, k8stest.NewScheme(t)))
	claim.Status.Phase = corev1.ClaimBound

	job := &batchv1.Job{
		Name: repoobj.RepositoryBootstrapJobName(repository), Namespace: namespace,
		Status: batchv1.JobStatus{
			CompletionTime: &completed,
			Conditions:     []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}},
		},
	}
	require.NoError(t, controllerutil.SetControllerReference(repository, job, k8stest.NewScheme(t)))

	repository.Status = repositoriesv1alpha1.RepositoryStatus{
		ObservedGeneration: 1,
		VolumeClaimName:    claim.Name,
		LastUpdatedAt:      &completed,
		Conditions: []metav1.Condition{
			{Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", Message: "Repository Git content is ready", ObservedGeneration: 1, LastTransitionTime: completed},
			{Type: repositoriesv1alpha1.RepositoryConditionReady, Status: metav1.ConditionTrue, Reason: "RepositoryReady", ObservedGeneration: 1, LastTransitionTime: completed},
		},
	}

	return repository, claim, job
}

func newReconciler(t *testing.T, c client.Client) *repositoryctrl.Reconciler {
	t.Helper()

	r, err := repositoryctrl.New(repotest.Kube(c), repotest.RunnerImage)
	require.NoError(t, err)

	return r
}

func reconcileOnce(t *testing.T, r *repositoryctrl.Reconciler) reconcile.Result {
	t.Helper()

	result, err := r.Reconcile(t.Context(), reconcile.Request{Namespace: namespace, Name: repoName})
	require.NoError(t, err)

	return result
}

func current(t *testing.T, c client.Client) *repositoriesv1alpha1.Repository {
	t.Helper()

	repository := new(repositoriesv1alpha1.Repository)
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: repoName}, repository))

	return repository
}

func condition(t *testing.T, c client.Client, conditionType string) *metav1.Condition {
	t.Helper()

	found := meta.FindStatusCondition(current(t, c).Status.Conditions, conditionType)
	require.NotNil(t, found, conditionType)

	return found
}

func reserve(t *testing.T, c client.Client, repository *repositoriesv1alpha1.Repository, holder holdset.Holder) {
	t.Helper()

	gate := repositoryaccess.Gate{Client: c, Reader: c}
	_, err := holdset.Update(t.Context(), gate.Store(repository), func(_ client.Object, state *holdset.State) (bool, error) {
		state.Put(holder)
		return true, nil
	})
	require.NoError(t, err)
}

func TestStorageReady(t *testing.T) {
	t.Parallel()

	t.Run("creates the parent volume and reports Provisioning", func(t *testing.T) {
		t.Parallel()

		c := repotest.FakeBuilder(t, newRepository()).Build()
		result := reconcileOnce(t, newReconciler(t, c))
		assert.Zero(t, result)

		claim := new(corev1.PersistentVolumeClaim)
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: current(t, c).Status.VolumeClaimName}, claim))
		assert.True(t, metav1.IsControlledBy(claim, current(t, c)))

		ready := condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, "Provisioning", ready.Reason)
		assert.Equal(t, metav1.ConditionFalse, condition(t, c, repositoriesv1alpha1.RepositoryConditionReady).Status)
	})

	t.Run("admits and creates the bootstrap Job once the volume exists", func(t *testing.T) {
		t.Parallel()

		c := repotest.FakeBuilder(t, newRepository()).Build()
		r := newReconciler(t, c)
		reconcileOnce(t, r)
		reconcileOnce(t, r)

		job := new(batchv1.Job)
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: repoobj.RepositoryBootstrapJobName(current(t, c))}, job))
		assert.Equal(t, repotest.RunnerImage, job.Spec.Template.Spec.Containers[0].Image)
		assert.Equal(t, "Initializing", condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)
	})

	t.Run("records a completed bootstrap and then releases its reservation", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		repository.Status.Conditions = nil
		repository.Status.LastUpdatedAt = nil
		holder := repositoryaccess.Holder(repositoryaccess.KindRepository, repository, repositoryaccess.Write)
		c := repotest.FakeBuilder(t, repository, claim, job).Build()
		reserve(t, c, repository, holder)
		r := newReconciler(t, c)

		reconcileOnce(t, r)
		ready := condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		assert.Equal(t, metav1.ConditionTrue, condition(t, c, repositoriesv1alpha1.RepositoryConditionReady).Status)
		assert.NotNil(t, current(t, c).Status.LastUpdatedAt)

		busy, err := (repositoryaccess.Gate{Client: c, Reader: c}).Busy(t.Context(), repository, "next-writer")
		require.NoError(t, err)
		assert.True(t, busy, "the reservation outlives the pass that records the result")

		reconcileOnce(t, r)
		busy, err = (repositoryaccess.Gate{Client: c, Reader: c}).Busy(t.Context(), repository, "next-writer")
		require.NoError(t, err)
		assert.False(t, busy)
	})

	t.Run("waits without a requeue while another consumer holds the Repository", func(t *testing.T) {
		t.Parallel()

		repository, claim, _ := readyRepository(t)
		repository.Status.Conditions = nil
		c := repotest.FakeBuilder(t, repository, claim).Build()
		exec := &repositoriesv1alpha1.RepositoryExec{Name: "writer", Namespace: namespace, UID: "writer-uid"}
		require.NoError(t, c.Create(t.Context(), exec))
		reserve(t, c, repository, repositoryaccess.Holder(repositoryaccess.KindRepositoryExec, exec, repositoryaccess.Write))

		result := reconcileOnce(t, newReconciler(t, c))
		assert.Zero(t, result, "the access Lease watch wakes the Repository")

		jobs := new(batchv1.JobList)
		require.NoError(t, c.List(t.Context(), jobs))
		assert.Empty(t, jobs.Items)
	})

	t.Run("reports the sync that holds the Repository as running", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		sync := &repositoriesv1alpha1.RepositorySync{
			Name: syncName, Namespace: namespace, UID: "refresh-uid",
			Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repoName}},
			Status: repositoriesv1alpha1.RepositorySyncStatus{
				JobName: syncName, RepositoryUID: string(repository.UID), RepositoryGeneration: repository.Generation,
				Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionUnknown, Reason: "JobCreated", LastTransitionTime: metav1.Now()}},
			},
		}
		c := repotest.FakeBuilder(t, repository, claim, job, sync).Build()
		reserve(t, c, repository, repositoryaccess.Holder(repositoryaccess.KindRepositorySync, sync, repositoryaccess.Write))

		r := newReconciler(t, c)
		reconcileOnce(t, r)
		reconcileOnce(t, r)

		ready := condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, "SyncRunning", ready.Reason)
		assert.Equal(t, metav1.ConditionFalse, condition(t, c, repositoriesv1alpha1.RepositoryConditionReady).Status)

		busy, err := (repositoryaccess.Gate{Client: c, Reader: c}).Busy(t.Context(), repository, "next-writer")
		require.NoError(t, err)
		assert.True(t, busy, "a running sync keeps its reservation")
	})

	// ROOT CAUSE:
	//
	// The release of a deleted RepositorySync checked only the Pods that use
	// the parent volume. A sync deleted right after its Job was created had
	// no Pod yet, so the reservation went while the Job could still start a
	// Pod beside the next writer.
	//
	// The release now confirms outside the cache that the sync's Job is gone
	// or finished.
	t.Run("keeps a deleted sync's reservation while its Job may still start a Pod", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		now := metav1.Now()
		sync := &repositoriesv1alpha1.RepositorySync{
			Name: syncName, Namespace: namespace, UID: "refresh-uid", Finalizers: []string{"repositories.rc.ayaka.io/parent-access"},
			Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repoName}},
			Status: repositoriesv1alpha1.RepositorySyncStatus{
				JobName: syncName, RepositoryUID: string(repository.UID), RepositoryGeneration: repository.Generation,
				Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.RepositorySyncConditionSucceeded, Status: metav1.ConditionUnknown, Reason: "JobCreated", LastTransitionTime: now}},
			},
		}
		syncJob := &batchv1.Job{Name: syncName, Namespace: namespace}
		require.NoError(t, controllerutil.SetControllerReference(sync, syncJob, k8stest.NewScheme(t)))
		c := repotest.FakeBuilder(t, repository, claim, job, sync, syncJob).Build()
		reserve(t, c, repository, repositoryaccess.Holder(repositoryaccess.KindRepositorySync, sync, repositoryaccess.Write))
		require.NoError(t, c.Delete(t.Context(), sync))

		r, err := repositoryctrl.New(repotest.SplitKube(syncJobBlindCache{Client: c}, c), repotest.RunnerImage)
		require.NoError(t, err)
		reconcileOnce(t, r)
		reconcileOnce(t, r)

		assert.Equal(t, "SyncFailed", condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)

		busy, err := (repositoryaccess.Gate{Client: c, Reader: c}).Busy(t.Context(), repository, "next-writer")
		require.NoError(t, err)
		assert.True(t, busy, "the reservation outlives a Job that may still start a Pod")
	})

	t.Run("fails a sync that lost its reservation without a result", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		repository.Status.Conditions[0].Status = metav1.ConditionFalse
		repository.Status.Conditions[0].Reason = "SyncRunning"
		c := repotest.FakeBuilder(t, repository, claim, job).Build()

		reconcileOnce(t, newReconciler(t, c))
		assert.Equal(t, "SyncFailed", condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)
	})

	t.Run("rejects a shrink of the parent volume", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		repository.Spec.Storage.Size = resource.MustParse("512Mi")
		c := repotest.FakeBuilder(t, repository, claim, job).Build()

		reconcileOnce(t, newReconciler(t, c))
		ready := condition(t, c, repositoriesv1alpha1.RepositoryConditionStorageReady)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, "VolumeShrinkUnsupported", ready.Reason)
	})
}

func TestSweepHolders(t *testing.T) {
	t.Parallel()

	t.Run("keeps a force-deleted owner's reservation while a Pod uses the volume", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		pod := &corev1.Pod{
			Name: "orphaned-sync", Namespace: namespace,
			Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: "parent", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		c := repotest.FakeBuilder(t, repository, claim, job, pod).Build()
		gone := holdset.Holder{Kind: repositoryaccess.KindRepositorySync, Name: "force-deleted-sync", UID: "force-deleted-sync-uid", Mode: repositoryaccess.Write}
		reserve(t, c, repository, gone)
		gate := repositoryaccess.Gate{Client: c, Reader: c}
		r := newReconciler(t, c)

		reconcileOnce(t, r)
		busy, err := gate.Busy(t.Context(), repository, "next-writer")
		require.NoError(t, err)
		assert.True(t, busy, "a Pod may still be writing for the deleted owner")

		require.NoError(t, c.Delete(t.Context(), pod))
		reconcileOnce(t, r)
		busy, err = gate.Busy(t.Context(), repository, "next-writer")
		require.NoError(t, err)
		assert.False(t, busy, "a force-deleted owner no longer blocks writers")
	})
}

func TestPublishAccess(t *testing.T) {
	t.Parallel()

	t.Run("mirrors reservations without invalidating admission", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		c := repotest.FakeBuilder(t, repository, claim, job).Build()
		gate := repositoryaccess.Gate{Client: c, Reader: c}
		r := newReconciler(t, c)
		captured := current(t, c)

		first := holdset.Holder{Kind: repositoryaccess.KindWorktree, Name: "first-clone", UID: "first-clone-uid", Mode: repositoryaccess.Clone}
		require.NoError(t, c.Create(t.Context(), &repositoriesv1alpha1.Worktree{Name: first.Name, Namespace: namespace, UID: first.UID}))
		admission, err := gate.Acquire(t.Context(), captured, first, true)
		require.NoError(t, err)
		require.Equal(t, repositoryaccess.Admitted, admission)

		reconcileOnce(t, r)
		access := current(t, c).Status.Access
		require.NotNil(t, access)
		assert.Equal(t, string(repositoryaccess.Clone), access.Mode)
		require.Len(t, access.Holders, 1)
		assert.Equal(t, "first-clone", access.Holders[0].Name)

		// A consumer that captured the Repository before the mirror changed
		// is still admitted: status.access is an output, never an input.
		second := holdset.Holder{Kind: repositoryaccess.KindWorktree, Name: "second-clone", UID: "second-clone-uid", Mode: repositoryaccess.Clone}
		admission, err = gate.Acquire(t.Context(), captured, second, true)
		require.NoError(t, err)
		assert.Equal(t, repositoryaccess.Admitted, admission)

		require.NoError(t, gate.Release(t.Context(), captured, first.Key()))
		require.NoError(t, gate.Release(t.Context(), captured, second.Key()))
		reconcileOnce(t, r)
		assert.Nil(t, current(t, c).Status.Access)
	})
}

func TestDeletionBlocked(t *testing.T) {
	t.Parallel()

	t.Run("reports Pods, then the parent volume, without a requeue", func(t *testing.T) {
		t.Parallel()

		repository, claim, _ := readyRepository(t)
		repository.Finalizers = []string{metav1.FinalizerDeleteDependents}
		claim.Finalizers = []string{"kubernetes.io/pvc-protection"}
		pod := &corev1.Pod{
			Name: "sync-pod", Namespace: namespace,
			Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: repoobj.WorkerVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		c := repotest.FakeBuilder(t, repository, claim, pod).Build()
		r := newReconciler(t, c)
		require.NoError(t, c.Delete(t.Context(), repository))

		result := reconcileOnce(t, r)
		assert.Zero(t, result, "Pod and PVC events wake a deleting Repository")
		blocked := condition(t, c, repositoriesv1alpha1.RepositoryConditionDeletionBlocked)
		assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, blocked.Reason)
		assert.Contains(t, blocked.Message, pod.Name)

		require.NoError(t, c.Delete(t.Context(), pod))
		reconcileOnce(t, r)
		assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume, condition(t, c, repositoriesv1alpha1.RepositoryConditionDeletionBlocked).Reason)

		require.NoError(t, c.Delete(t.Context(), claim))
		require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(claim), claim))
		claim.Finalizers = nil
		require.NoError(t, client.IgnoreNotFound(c.Update(t.Context(), claim)))
		reconcileOnce(t, r)
		assert.Nil(t, meta.FindStatusCondition(current(t, c).Status.Conditions, repositoriesv1alpha1.RepositoryConditionDeletionBlocked))
	})
}

func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a ready Repository costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		repository, claim, job := readyRepository(t)
		lease := &coordinationv1.Lease{Name: repositoryaccess.LeaseKey(repository).Name, Namespace: namespace}
		base := repotest.FakeBuilder(t, repository, claim, job, lease).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := repositoryctrl.New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileOnce(t, r)
		assert.Zero(t, result)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a ready Repository reads only the cache")
	})
}

// ROOT CAUSE:
//
// A bootstrap that failed, or a missing Credential, made every pass acquire
// the bootstrap reservation again for the same recorded failure. The
// release phase then dropped it, and the Lease change started the next pass:
// the Repository wrote its access Lease in a loop without any change.
//
// A recorded bootstrap failure is now final for its generation, and the
// Credential is checked before the reservation is acquired.
func TestPersistentBootstrapFailure(t *testing.T) {
	t.Parallel()

	failedJob := func(t *testing.T) (*repositoriesv1alpha1.Repository, *corev1.PersistentVolumeClaim, *batchv1.Job) {
		t.Helper()

		repository, claim, job := readyRepository(t)
		repository.Status.Conditions = nil
		repository.Status.LastUpdatedAt = nil
		job.Status = batchv1.JobStatus{Failed: 1, Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}}}

		return repository, claim, job
	}

	missingCredential := func(t *testing.T) (*repositoriesv1alpha1.Repository, *corev1.PersistentVolumeClaim, *batchv1.Job) {
		t.Helper()

		repository, claim, _ := readyRepository(t)
		repository.Spec.Remote.CredentialRef = &repositoriesv1alpha1.RepositoryCredentialReference{Name: "missing"}
		repository.Status.Conditions = nil
		repository.Status.LastUpdatedAt = nil

		return repository, claim, nil
	}

	for name, tc := range map[string]struct {
		fixture func(t *testing.T) (*repositoriesv1alpha1.Repository, *corev1.PersistentVolumeClaim, *batchv1.Job)
		reason  string
	}{
		"a failed bootstrap Job": {fixture: failedJob, reason: "BootstrapFailed"},
		"a missing Credential":   {fixture: missingCredential, reason: "CredentialNotFound"},
	} {
		t.Run("stops writing the access Lease after "+name+" is recorded", func(t *testing.T) {
			t.Parallel()

			repository, claim, job := tc.fixture(t)
			objects := []client.Object{repository, claim}
			if job != nil {
				objects = append(objects, job)
			}

			base := repotest.FakeBuilder(t, objects...).Build()
			counter := k8stest.NewCallCounter()
			r, err := repositoryctrl.New(repotest.Kube(counter.Wrap(base)), repotest.RunnerImage)
			require.NoError(t, err)

			for range 3 {
				reconcileOnce(t, r)
			}

			assert.Equal(t, tc.reason, condition(t, base, repositoriesv1alpha1.RepositoryConditionStorageReady).Reason)

			counter.Reset()
			reconcileOnce(t, r)
			reconcileOnce(t, r)
			assert.Zero(t, counter.Snapshot().ObjectWrites(), "an unchanged failure writes nothing")
		})
	}
}

// syncJobBlindCache is a cache that has not delivered the sync's Job.
type syncJobBlindCache struct{ client.Client }

func (c syncJobBlindCache) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*batchv1.Job); ok && key.Name == syncName {
		return apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name)
	}

	return c.Client.Get(ctx, key, obj, opts...)
}

func (c syncJobBlindCache) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	err := c.Client.List(ctx, list, opts...)
	if jobs, ok := list.(*batchv1.JobList); ok && err == nil {
		jobs.Items = slices.DeleteFunc(jobs.Items, func(job batchv1.Job) bool { return job.Name == syncName })
	}

	return err
}
