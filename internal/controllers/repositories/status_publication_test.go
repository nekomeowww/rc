package repositories

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	foreignFinalizer  = "example.com/hold"
	statusExecName    = "status-exec"
	statusParentName  = "status-parent"
	statusVolumeName  = "status-data"
	statusNoopCommand = "noop"
)

func deletionBlocked(t *testing.T, kube client.Client, object client.Object) *metav1.Condition {
	t.Helper()
	require.NoError(t, kube.Get(t.Context(), client.ObjectKeyFromObject(object), object))

	switch typed := object.(type) {
	case *repositoriesv1alpha1.Worktree:
		return meta.FindStatusCondition(typed.Status.Conditions, repositoriesv1alpha1.WorktreeConditionDeletionBlocked)
	case *repositoriesv1alpha1.Repository:
		return meta.FindStatusCondition(typed.Status.Conditions, repositoriesv1alpha1.RepositoryConditionDeletionBlocked)
	}

	t.Fatalf("unexpected object %T", object)

	return nil
}

func TestWorktreeDeletionBlockedNamesBlockers(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	repository, worktree, claim := ownershipStorage(t)
	worktree.Finalizers = append(worktree.Finalizers, foreignFinalizer)
	workspace := &workspacesv1alpha1.Workspace{
		Name: ownershipWorkspaceName, Namespace: ownershipNamespace, UID: ownershipWorkspaceUID,
		Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: ownershipWorktreeName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: ownershipWorktreeName}}}},
	}
	// A legacy Lease from an older controller still blocks after the holders drain.
	legacyWriter := "legacy-writer-uid"
	lease := &coordinationv1.Lease{
		Name: worktrees.LegacyWriteLeaseName(worktree), Namespace: ownershipNamespace, Labels: map[string]string{worktrees.LegacyHolderLabel: "legacy-exec"},
		Spec: coordinationv1.LeaseSpec{HolderIdentity: &legacyWriter},
	}
	writer := holdset.Holder{Kind: worktrees.KindWorktreeExec, Name: "busy-exec", UID: "busy-exec-uid", Mode: worktrees.Write}
	require.NoError(t, holdset.Encode(worktree, worktrees.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{writer}}))

	pod := &corev1.Pod{
		Name: "reader", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: statusVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kube := indexedFake(scheme).
		WithStatusSubresource(worktree, claim, pod).
		WithObjects(repository, worktree, claim, workspace, lease, pod).Build()
	r := &WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	// A live Worktree never publishes DeletionBlocked.
	_, err := r.Reconcile(ctx, request)
	require.NoError(t, err)
	assert.Nil(t, deletionBlocked(t, kube, worktree))
	require.NoError(t, r.setDeletionBlocked(ctx, worktree, &cleanupWait{reason: "Probe", message: "probe"}))
	assert.Nil(t, deletionBlocked(t, kube, worktree), "DeletionBlocked is written only while deleting")

	require.NoError(t, kube.Delete(ctx, worktree))

	steps := []struct {
		reason  string
		message string
		unblock func()
	}{
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, "WorktreeExec/busy-exec", func() {
			require.NoError(t, (worktrees.MountAccess{Client: kube, Reader: kube}).Release(ctx, request.NamespacedName, worktree.UID, writer.Key()))
		}},
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts, ownershipWorkspaceName, func() { require.NoError(t, kube.Delete(ctx, workspace)) }},
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, "legacy-exec", func() { require.NoError(t, kube.Delete(ctx, lease)) }},
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, pod.Name, func() { require.NoError(t, kube.Delete(ctx, pod)) }},
	}
	for _, step := range steps {
		result, err := r.Reconcile(ctx, request)
		require.NoError(t, err)
		assert.Positive(t, result.RequeueAfter)
		condition := deletionBlocked(t, kube, worktree)
		require.NotNil(t, condition, step.reason)
		assert.Equal(t, metav1.ConditionTrue, condition.Status)
		assert.Equal(t, step.reason, condition.Reason)
		assert.Contains(t, condition.Message, step.message)
		step.unblock()
	}

	// Cleanup completes: our finalizer is gone and no stale blocker remains,
	// even though a foreign finalizer keeps the object.
	for range 3 {
		_, err = r.Reconcile(ctx, request)
		require.NoError(t, err)
	}

	assert.Nil(t, deletionBlocked(t, kube, worktree))
	assert.NotContains(t, worktree.Finalizers, worktreeDeletionFinalizer)
}

func TestWorktreeDeletionBlockedWaitsForPendingVolume(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	repository, worktree, claim := ownershipStorage(t)
	claim.Status.Phase = corev1.ClaimPending
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim).WithObjects(repository, worktree, claim).Build()
	r := &WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}
	require.NoError(t, kube.Delete(ctx, worktree))

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	condition := deletionBlocked(t, kube, worktree)
	require.NotNil(t, condition)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume, condition.Reason)
	assert.Contains(t, condition.Message, claim.Name)
}

func TestDirectPVCDeletionDoesNotPublishDeletionBlocked(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, claim := ownershipStorage(t)
	pod := &corev1.Pod{Name: "reader", Namespace: ownershipNamespace, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: statusVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}}}
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim).WithObjects(worktree, claim, pod).Build()
	require.NoError(t, kube.Delete(ctx, claim))
	r := WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	assert.Nil(t, deletionBlocked(t, kube, worktree), "storage deletion of a live Worktree is not Worktree deletion")
	assert.True(t, worktrees.MountsClosed(worktree))
}

func TestRepositoryDeletionBlockedReportsGarbageCollectionWaits(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	repository := &repositoriesv1alpha1.Repository{
		Name: statusParentName, Namespace: ownershipNamespace, UID: "parent-uid", Finalizers: []string{metav1.FinalizerDeleteDependents},
		Spec:   repositoriesv1alpha1.RepositorySpec{Storage: repositoriesv1alpha1.RepositoryStorageSpec{Size: resource.MustParse("1Gi"), StorageClassName: ownershipStorageClass}},
		Status: repositoriesv1alpha1.RepositoryStatus{VolumeClaimName: statusParentName},
	}
	claim := repoobj.ParentVolumeClaim(repository, statusParentName)
	require.NoError(t, controllerutil.SetControllerReference(repository, claim, scheme))
	claim.Finalizers = []string{"kubernetes.io/pvc-protection"}
	pod := &corev1.Pod{
		Name: "sync-pod", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: repoobj.WorkerVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: statusParentName}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kube := indexedFake(scheme).WithStatusSubresource(repository, claim, pod).WithObjects(repository, claim, pod).Build()
	r := &RepositoryReconciler{Client: kube, APIReader: kube, Scheme: scheme, RunnerImage: ownershipRunnerImage}
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(repository)}
	require.NoError(t, kube.Delete(ctx, repository))

	result, err := r.Reconcile(ctx, request)
	require.NoError(t, err)
	assert.Positive(t, result.RequeueAfter)
	condition := deletionBlocked(t, kube, repository)
	require.NotNil(t, condition)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, condition.Reason)
	assert.Contains(t, condition.Message, pod.Name)

	require.NoError(t, kube.Delete(ctx, pod))
	_, err = r.Reconcile(ctx, request)
	require.NoError(t, err)
	condition = deletionBlocked(t, kube, repository)
	require.NotNil(t, condition)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForVolume, condition.Reason)

	require.NoError(t, kube.Delete(ctx, claim))
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(claim), claim))
	claim.Finalizers = nil
	require.NoError(t, client.IgnoreNotFound(kube.Update(ctx, claim)))
	result, err = r.Reconcile(ctx, request)
	require.NoError(t, err)
	assert.Zero(t, result.RequeueAfter)
	assert.Nil(t, deletionBlocked(t, kube, repository))
}
