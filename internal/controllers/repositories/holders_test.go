package repositories

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func writingWorkspace(worktree *repositoriesv1alpha1.Worktree) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name: ownershipWorkspaceName, Namespace: ownershipNamespace, UID: ownershipWorkspaceUID,
		Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: worktree.Name, Path: worktree.Name, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}},
	}
}

func holdersOf(t *testing.T, reader client.Reader, worktree *repositoriesv1alpha1.Worktree) holdset.State {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, reader.Get(t.Context(), client.ObjectKeyFromObject(worktree), current))
	state, err := worktrees.Decode(current)
	require.NoError(t, err)

	return state
}

func TestSweepNeverRemovesHolderWhosePodsRun(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, claim := ownershipStorage(t)
	live := writingWorkspace(worktree)
	gone := holdset.Holder{Kind: worktrees.KindWorktreeExec, Name: "force-deleted-exec", UID: "force-deleted-exec-uid", Mode: worktrees.Write}
	reader := worktrees.WorkspaceHolder(live, worktrees.Read)
	require.NoError(t, holdset.Encode(worktree, worktrees.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{gone, reader}}))

	pod := &corev1.Pod{
		Name: "orphaned-writer", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: "orphaned-data", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kube := indexedFake(scheme).WithStatusSubresource(pod).WithObjects(worktree, live, pod).Build()
	r := WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}

	changed, err := r.reconcileWorktreeHolders(ctx, worktree)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Len(t, holdersOf(t, kube, worktree).Holders, 2, "an owner-less holder stays while a Pod still uses the volume")

	pod.Status.Phase = corev1.PodSucceeded
	require.NoError(t, kube.Status().Update(ctx, pod))
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	changed, err = r.reconcileWorktreeHolders(ctx, worktree)
	require.NoError(t, err)
	assert.True(t, changed)
	state := holdersOf(t, kube, worktree)
	require.Len(t, state.Holders, 1, "a live owner is never swept")
	assert.Equal(t, reader.Key(), state.Holders[0].Key())
}

func TestForceDeletedWorkspaceHolderDoesNotDeadlockDeletion(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, _ := ownershipStorage(t)
	now := metav1.Now()
	worktree.DeletionTimestamp = &now
	// The Workspace's finalizer was removed by hand before it released its holder.
	gone := worktrees.WorkspaceHolder(writingWorkspace(worktree), worktrees.Write)
	require.NoError(t, holdset.Encode(worktree, worktrees.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{gone}}))
	kube := indexedFake(scheme).WithStatusSubresource(worktree).WithObjects(worktree).Build()
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	r := WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}

	for range 2 {
		_, err := r.Reconcile(ctx, request)
		require.NoError(t, err)
	}

	assert.True(t, apierrors.IsNotFound(kube.Get(ctx, request.NamespacedName, new(repositoriesv1alpha1.Worktree))))
}

func TestWorktreeStatusMirrorsHolders(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, claim := ownershipStorage(t)
	workspace := writingWorkspace(worktree)
	kube := indexedFake(scheme).WithStatusSubresource(worktree).WithObjects(worktree, workspace).Build()
	r := WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}
	key := client.ObjectKeyFromObject(worktree)
	inUse := func() *metav1.Condition {
		current := new(repositoriesv1alpha1.Worktree)
		require.NoError(t, kube.Get(ctx, key, current))
		worktree = current

		return meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionInUse)
	}

	require.NoError(t, r.publishUsage(ctx, key))

	condition := inUse()
	require.NotNil(t, condition)
	assert.Equal(t, metav1.ConditionFalse, condition.Status)
	assert.Equal(t, repositoriesv1alpha1.WorktreeReasonIdle, condition.Reason)
	assert.Empty(t, worktree.Status.UsedBy)
	version := worktree.ResourceVersion

	require.NoError(t, r.publishUsage(ctx, key))
	inUse()
	assert.Equal(t, version, worktree.ResourceVersion, "status is written only on change")

	result, err := (worktrees.MountAccess{Client: kube, Reader: kube}).Admit(ctx, worktree, workspace, worktrees.WorkspaceHolder(workspace, worktrees.Write))
	require.NoError(t, err)
	require.True(t, result.Admitted)
	require.NoError(t, r.publishUsage(ctx, key))

	condition = inUse()
	assert.Equal(t, metav1.ConditionTrue, condition.Status)
	assert.Equal(t, repositoriesv1alpha1.WorktreeReasonMountedByWorkspace, condition.Reason)
	require.Len(t, worktree.Status.UsedBy, 1)
	assert.Equal(t, repositoriesv1alpha1.UsageReference{Kind: worktrees.KindWorkspace, Name: workspace.Name, UID: workspace.UID, Mode: string(worktrees.Write), Since: worktree.Status.UsedBy[0].Since}, worktree.Status.UsedBy[0])
	assert.NotNil(t, worktree.Status.UsedBy[0].Since)

	require.NoError(t, (worktrees.MountAccess{Client: kube, Reader: kube}).ReleaseExcept(ctx, workspace, []repositoriesv1alpha1.Worktree{*worktree}, nil))

	pod := &corev1.Pod{
		Name: "outside-reader", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: "outside-data", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	require.NoError(t, kube.Create(ctx, pod))
	require.NoError(t, r.publishUsage(ctx, key))

	condition = inUse()
	assert.Equal(t, repositoriesv1alpha1.WorktreeReasonPodConsumer, condition.Reason)
	assert.Contains(t, condition.Message, pod.Name)
	assert.Empty(t, worktree.Status.UsedBy)
}
