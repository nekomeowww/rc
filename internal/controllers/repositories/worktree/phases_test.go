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

package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	phaseNamespace = "default"
	phaseParent    = "parent"
	phaseWorktree  = "child"
)

// phaseRepository returns a ready Repository and its bound parent volume.
func phaseRepository(t *testing.T) (*repositoriesv1alpha1.Repository, *corev1.PersistentVolumeClaim) {
	t.Helper()

	repository := &repositoriesv1alpha1.Repository{
		Name: phaseParent, Namespace: phaseNamespace, UID: "parent-uid", Generation: 1,
		Spec: repositoriesv1alpha1.RepositorySpec{
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: csiClass, Size: resource.MustParse("1Gi")},
		},
		Status: repositoriesv1alpha1.RepositoryStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    phaseParent,
			Conditions: []metav1.Condition{{
				Type:               repositoriesv1alpha1.RepositoryConditionStorageReady,
				Status:             metav1.ConditionTrue,
				ObservedGeneration: 1,
				Reason:             "RepositoryReady",
				LastTransitionTime: metav1.Now(),
			}},
		},
	}
	source := repoobj.ParentVolumeClaim(repository, phaseParent)
	require.NoError(t, controllerutil.SetControllerReference(repository, source, k8stest.NewScheme(t)))
	source.Status = corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: source.Spec.Resources.Requests.DeepCopy()}

	return repository, source
}

// phaseWorktreeObject returns a Worktree of the Repository that has not been
// reconciled yet.
func phaseWorktreeObject() *repositoriesv1alpha1.Worktree {
	return &repositoriesv1alpha1.Worktree{
		Name: phaseWorktree, Namespace: phaseNamespace, UID: "child-uid", Generation: 1,
		Finalizers: []string{worktrees.DeletionFinalizer},
		Spec:       repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: phaseParent}, Branch: "feature"},
	}
}

// childClaim returns the bound clone of worktree.
func childClaim(t *testing.T, worktree *repositoriesv1alpha1.Worktree) *corev1.PersistentVolumeClaim {
	t.Helper()

	claim := repoobj.WorktreeVolumeClaim(worktree, volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0), phaseParent, worktrees.Plan{
		StorageClassName: csiClass,
		Size:             resource.MustParse("1Gi"),
		SourceSize:       resource.MustParse("1Gi"),
		AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
	}, false)
	require.NoError(t, controllerutil.SetControllerReference(worktree, claim, k8stest.NewScheme(t)))
	claim.Status.Phase = corev1.ClaimBound

	return claim
}

// readyWorktree returns a Worktree whose status matches what a pass derives
// for its bound clone and its finished bootstrap Job.
func readyWorktree(t *testing.T) (*repositoriesv1alpha1.Worktree, *corev1.PersistentVolumeClaim, *batchv1.Job) {
	t.Helper()

	worktree := phaseWorktreeObject()
	claim := childClaim(t, worktree)
	condition := func(conditionType string, status metav1.ConditionStatus, reason, message string) metav1.Condition {
		return metav1.Condition{Type: conditionType, Status: status, ObservedGeneration: 1, Reason: reason, Message: message, LastTransitionTime: metav1.Now()}
	}
	worktree.Status = repositoriesv1alpha1.WorktreeStatus{
		ObservedGeneration:    1,
		SourceVolumeClaimName: phaseParent,
		VolumeClaimName:       claim.Name,
		WorktreePath:          repoobj.WorkerMountPath,
		JobName:               repoobj.WorktreeBootstrapJobName(worktree),
		Conditions: []metav1.Condition{
			condition(repositoriesv1alpha1.WorktreeConditionVolumeReady, metav1.ConditionTrue, reasonVolumeReady, "Child volume is bound and ready to mount"),
			condition(repositoriesv1alpha1.WorktreeConditionCheckoutReady, metav1.ConditionTrue, reasonCheckoutReady, "Child volume and isolated Git checkout are ready"),
			condition(repositoriesv1alpha1.WorktreeConditionInUse, metav1.ConditionFalse, repositoriesv1alpha1.WorktreeReasonIdle, "Nothing uses the Worktree"),
			condition(repositoriesv1alpha1.WorktreeConditionReady, metav1.ConditionTrue, reasonWorktreeReady, ""),
		},
	}

	job := repoobj.BuildWorktreeBootstrapJob(worktree, claim.Name, repotest.RunnerImage)
	require.NoError(t, controllerutil.SetControllerReference(worktree, job, k8stest.NewScheme(t)))
	job.Spec.TTLSecondsAfterFinished = new(bootstrapJobTTLSeconds)
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}

	return worktree, claim, job
}

func reconcileWorktree(t *testing.T, r *Reconciler, worktree *repositoriesv1alpha1.Worktree) ctrl.Result {
	t.Helper()

	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)

	return result
}

func currentWorktree(t *testing.T, reader client.Reader, worktree *repositoriesv1alpha1.Worktree) *repositoriesv1alpha1.Worktree {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, reader.Get(t.Context(), client.ObjectKeyFromObject(worktree), current))

	return current
}

func conditionOf(t *testing.T, worktree *repositoriesv1alpha1.Worktree, conditionType string) metav1.Condition {
	t.Helper()

	condition := meta.FindStatusCondition(worktree.Status.Conditions, conditionType)
	require.NotNil(t, condition, conditionType)

	return *condition
}

func TestVolumeReady(t *testing.T) {
	t.Parallel()

	t.Run("reports a missing Repository and creates nothing", func(t *testing.T) {
		t.Parallel()

		worktree := phaseWorktreeObject()
		kube := repotest.FakeBuilder(t, worktree).Build()
		result := reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		assert.Zero(t, result)
		current := currentWorktree(t, kube, worktree)
		volume := conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionFalse, volume.Status)
		assert.Equal(t, reasonRepositoryNotFound, volume.Reason)
		assert.Equal(t, reasonRepositoryNotFound, conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionReady).Reason, "Ready copies the first unhealthy condition")

		claims := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kube.List(t.Context(), claims))
		assert.Empty(t, claims.Items)
	})

	t.Run("waits without a requeue while the Repository is busy", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		// Another writer holds the Repository; its release changes the Lease,
		// which the controller watches.
		lease := &coordinationv1.Lease{Name: repositoryaccess.LeaseKey(repository).Name, Namespace: phaseNamespace}
		require.NoError(t, holdset.Encode(lease, repositoryaccess.StateAnnotation, holdset.State{Holders: []holdset.Holder{{Kind: repositoryaccess.KindRepositorySync, Name: "sync", UID: "sync-uid", Mode: repositoryaccess.Write}}}))
		kube := repotest.FakeBuilder(t, repository, source, lease, worktree).Build()
		result := reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		assert.Zero(t, result)
		volume := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionUnknown, volume.Status)
		assert.Equal(t, reasonRepositoryNotReady, volume.Reason)
	})

	t.Run("clones the Repository once and reports Provisioning", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		kube := repotest.FakeBuilder(t, repository, source, worktree).Build()
		r := newReconciler(t, kube, kube)
		reconcileWorktree(t, r, worktree)
		reconcileWorktree(t, r, worktree)

		claims := new(corev1.PersistentVolumeClaimList)
		require.NoError(t, kube.List(t.Context(), claims))

		clones := make([]corev1.PersistentVolumeClaim, 0, 1)
		for _, claim := range claims.Items {
			if metav1.IsControlledBy(&claim, worktree) {
				clones = append(clones, claim)
			}
		}

		require.Len(t, clones, 1, "a second pass does not clone again")
		claim := clones[0]
		assert.Equal(t, phaseParent, claim.Spec.DataSource.Name)

		current := currentWorktree(t, kube, worktree)
		assert.Equal(t, claim.Name, current.Status.VolumeClaimName)
		assert.Equal(t, phaseParent, current.Status.SourceVolumeClaimName)
		assert.Equal(t, reasonProvisioning, conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionVolumeReady).Reason)
	})

	t.Run("reports a claim of another owner as a conflict", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		foreign := childClaim(t, worktree)
		foreign.OwnerReferences = nil
		kube := repotest.FakeBuilder(t, repository, source, foreign, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		volume := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionFalse, volume.Status)
		assert.Equal(t, repositoriesv1alpha1.WorktreeReasonVolumeClaimConflict, volume.Reason)
	})

	t.Run("reports a bound clone ready and releases the clone reservation", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		claim := childClaim(t, worktree)
		lease := &coordinationv1.Lease{Name: repositoryaccess.LeaseKey(repository).Name, Namespace: phaseNamespace}
		require.NoError(t, holdset.Encode(lease, repositoryaccess.StateAnnotation, holdset.State{Holders: []holdset.Holder{repoobj.CloneHolder(worktree)}}))
		kube := repotest.FakeBuilder(t, repository, source, claim, lease, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		volume := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionVolumeReady)
		assert.Equal(t, metav1.ConditionTrue, volume.Status)
		busy, err := (repositoryaccess.Gate{Client: kube, Reader: kube}).Busy(t.Context(), repository, "another-writer")
		require.NoError(t, err)
		assert.False(t, busy)
	})
}

func TestCheckoutReady(t *testing.T) {
	t.Parallel()

	t.Run("creates the bootstrap Job once the volume is ready", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		claim := childClaim(t, worktree)
		kube := repotest.FakeBuilder(t, repository, source, claim, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		checkout := conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
		assert.Equal(t, reasonInitializing, checkout.Reason)
		assert.Equal(t, repoobj.WorktreeBootstrapJobName(worktree), current.Status.JobName)
		require.NoError(t, kube.Get(t.Context(), client.ObjectKey{Namespace: phaseNamespace, Name: current.Status.JobName}, new(batchv1.Job)))
	})

	t.Run("reports a bootstrap Job of another owner as a conflict", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree := phaseWorktreeObject()
		claim := childClaim(t, worktree)
		foreign := &batchv1.Job{Name: repoobj.WorktreeBootstrapJobName(worktree), Namespace: phaseNamespace}
		kube := repotest.FakeBuilder(t, repository, source, claim, foreign, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		checkout := conditionOf(t, currentWorktree(t, kube, worktree), repositoriesv1alpha1.WorktreeConditionCheckoutReady)
		assert.Equal(t, reasonBootstrapJobConflict, checkout.Reason)
	})

	t.Run("blocks while the volume is not ready", func(t *testing.T) {
		t.Parallel()

		worktree := phaseWorktreeObject()
		kube := repotest.FakeBuilder(t, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		assert.NotEqual(t, metav1.ConditionTrue, conditionOf(t, current, repositoriesv1alpha1.WorktreeConditionCheckoutReady).Status)

		jobs := new(batchv1.JobList)
		require.NoError(t, kube.List(t.Context(), jobs))
		assert.Empty(t, jobs.Items)
	})

	t.Run("stays ready after the bootstrap Job is deleted", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, _ := readyWorktree(t)
		kube := repotest.FakeBuilder(t, repository, source, claim, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		assert.True(t, meta.IsStatusConditionTrue(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))

		jobs := new(batchv1.JobList)
		require.NoError(t, kube.List(t.Context(), jobs))
		assert.Empty(t, jobs.Items, "the checkout never runs twice")
	})

	// ROOT CAUSE:
	//
	// Worktrees checked out before CheckoutReady existed record only
	// Ready=True, and their bootstrap Job has expired. Reading the missing
	// CheckoutReady as "not checked out" would run the checkout again in a
	// populated volume.
	//
	// A recorded Ready=True without CheckoutReady counts as checked out.
	t.Run("treats Ready from before CheckoutReady as checked out", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, _ := readyWorktree(t)
		meta.RemoveStatusCondition(&worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady)
		kube := repotest.FakeBuilder(t, repository, source, claim, worktree).Build()
		reconcileWorktree(t, newReconciler(t, kube, kube), worktree)

		current := currentWorktree(t, kube, worktree)
		assert.True(t, meta.IsStatusConditionTrue(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionCheckoutReady))

		jobs := new(batchv1.JobList)
		require.NoError(t, kube.List(t.Context(), jobs))
		assert.Empty(t, jobs.Items)
	})
}

func TestCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("a ready Worktree costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, job := readyWorktree(t)
		lease := &coordinationv1.Lease{Name: repositoryaccess.LeaseKey(repository).Name, Namespace: phaseNamespace}
		base := repotest.FakeBuilder(t, repository, source, claim, job, lease, worktree).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileWorktree(t, r, worktree)
		assert.Zero(t, result)
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads(), "a ready Worktree reads only the cache")
	})

	t.Run("a deleting Worktree that waits for a mount costs zero writes and zero uncached reads", func(t *testing.T) {
		t.Parallel()

		repository, source := phaseRepository(t)
		worktree, claim, job := readyWorktree(t)
		worktree.DeletionTimestamp = new(metav1.Now())
		require.NoError(t, worktrees.EncodeHolds(worktree, holdset.State{Closed: true}))

		blocker := &workspacesv1alpha1.Workspace{
			Name: "mounting", Namespace: phaseNamespace, UID: "mounting-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: phaseWorktree, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: phaseWorktree}}}},
		}

		worktree.Status.Conditions = append(worktree.Status.Conditions, metav1.Condition{
			Type:               repositoriesv1alpha1.WorktreeConditionDeletionBlocked,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: 1,
			Reason:             repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts,
			Message:            "Waiting for Workspaces that mount this Worktree: mounting",
			LastTransitionTime: metav1.Now(),
		})
		base := repotest.FakeBuilder(t, repository, source, claim, job, blocker, worktree).Build()

		cached, live := k8stest.NewCallCounter(), k8stest.NewCallCounter()
		r, err := New(repotest.SplitKube(cached.Wrap(base), live.Wrap(base)), repotest.RunnerImage)
		require.NoError(t, err)

		result := reconcileWorktree(t, r, worktree)
		assert.Zero(t, result, "the Workspace watch ends the wait")
		assert.Zero(t, cached.Snapshot().ObjectWrites())
		assert.Zero(t, cached.Snapshot().StatusWrites())
		assert.Zero(t, live.Snapshot().Reads())
	})
}
