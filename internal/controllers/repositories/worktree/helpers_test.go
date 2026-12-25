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

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// csiClass is the StorageClass of the fake Repository volumes.
const csiClass = "csi"

// fatalHelper is the part of testing.TB and GinkgoT that newReconciler uses.
type fatalHelper interface {
	Helper()
	Fatalf(format string, args ...any)
}

// newReconciler builds a Worktree Reconciler that reads through cached and
// live.
func newReconciler(t fatalHelper, cached client.Client, live client.Reader) *Reconciler {
	t.Helper()

	reconciler, err := New(reconcilex.NewKube(cached, reconcilex.WithLiveReader(live), reconcilex.WithScheme(cached.Scheme())), repotest.RunnerImage)
	if err != nil {
		t.Fatalf("build Worktree Reconciler: %v", err)
	}

	return reconciler
}

// reconcileUntilGone runs passes until the Worktree is deleted. Clearing
// DeletionBlocked takes one pass, and removing the finalizer the next.
func reconcileUntilGone(t *testing.T, r *Reconciler, reader client.Reader, req ctrl.Request) {
	t.Helper()

	for range 3 {
		_, err := r.Reconcile(t.Context(), req)
		require.NoError(t, err)

		err = reader.Get(t.Context(), req.NamespacedName, new(repositoriesv1alpha1.Worktree))
		if apierrors.IsNotFound(err) {
			return
		}

		require.NoError(t, err)
	}

	t.Fatalf("Worktree %s was not deleted", req.NamespacedName)
}

const (
	testCheckoutRef  = "origin/main"
	testWorktreeName = "review"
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
		Finalizers: []string{worktreeobj.DeletionFinalizer},
		Spec:       repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: phaseParent}, Branch: "feature"},
	}
}

// childClaim returns the bound clone of worktree.
func childClaim(t *testing.T, worktree *repositoriesv1alpha1.Worktree) *corev1.PersistentVolumeClaim {
	t.Helper()

	claim := repoobj.WorktreeVolumeClaim(worktree, volumeclaim.Name(volumeclaim.Worktree, worktree.Name, 0), phaseParent, worktreeobj.Plan{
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
			condition(repositoriesv1alpha1.WorktreeConditionInUse, metav1.ConditionFalse, string(repositoriesv1alpha1.WorktreeReasonIdle), "Nothing uses the Worktree"),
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

// syncFixture returns a fake client with a ready Repository and a sync
// request for it that has not been accepted yet.
func syncFixture(t *testing.T) (client.Client, *repositoriesv1alpha1.Repository, *repositoriesv1alpha1.RepositorySync) {
	t.Helper()

	repository := &repositoriesv1alpha1.Repository{
		Name: "source", Namespace: "default", UID: "repository", Generation: 1,
		Spec: repositoriesv1alpha1.RepositorySpec{
			Remote:  repositoriesv1alpha1.RepositoryRemoteSpec{URL: "https://example.com/project.git"},
			Ref:     "refs/heads/main",
			Storage: repositoriesv1alpha1.RepositoryStorageSpec{StorageClassName: csiClass, Size: resource.MustParse("1Gi")},
		},
		Status: repositoriesv1alpha1.RepositoryStatus{
			ObservedGeneration: 1,
			VolumeClaimName:    "source",
			Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1,
			}},
		},
	}
	request := &repositoriesv1alpha1.RepositorySync{
		Name: "source-sync", Namespace: "default", UID: "sync", Generation: 1,
		Spec: repositoriesv1alpha1.RepositorySyncSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}},
	}

	return repotest.FakeBuilder(t, repository, request).Build(), repository, request
}
