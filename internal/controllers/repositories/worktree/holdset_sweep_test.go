package worktreectrl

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
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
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
	state, err := worktreeobj.Decode(current)
	require.NoError(t, err)

	return state
}

func TestSweepNeverRemovesHolderWhosePodsRun(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, claim := ownershipStorage(t)
	live := writingWorkspace(worktree)
	gone := holdset.Holder{Kind: worktreeobj.KindWorktreeExec, Name: "force-deleted-exec", UID: "force-deleted-exec-uid", Mode: worktreeobj.Write}
	reader := worktreeobj.WorkspaceHolder(live, worktreeobj.Read)
	require.NoError(t, holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{gone, reader}}))

	pod := &corev1.Pod{
		Name: "orphaned-writer", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: "orphaned-data", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kube := indexedFake(scheme).WithStatusSubresource(pod, worktree).WithObjects(worktree, claim, live, pod).Build()
	r := newReconciler(t, kube, kube)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.Len(t, holdersOf(t, kube, worktree).Holders, 2, "an owner-less holder stays while a Pod still uses the volume")

	// The pass labelled the Pod, so update the current object.
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
	pod.Status.Phase = corev1.PodSucceeded
	require.NoError(t, kube.Status().Update(ctx, pod))
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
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
	gone := worktreeobj.WorkspaceHolder(writingWorkspace(worktree), worktreeobj.Write)
	require.NoError(t, holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{gone}}))
	kube := indexedFake(scheme).WithStatusSubresource(worktree).WithObjects(worktree).Build()
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	r := newReconciler(t, kube, kube)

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
	kube := indexedFake(scheme).WithStatusSubresource(worktree).WithObjects(worktree, claim, workspace).Build()
	r := newReconciler(t, kube, kube)
	key := client.ObjectKeyFromObject(worktree)
	reconcile := func() {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		require.NoError(t, err)
	}
	inUse := func() *metav1.Condition {
		current := new(repositoriesv1alpha1.Worktree)
		require.NoError(t, kube.Get(ctx, key, current))
		worktree = current

		return meta.FindStatusCondition(current.Status.Conditions, repositoriesv1alpha1.WorktreeConditionInUse)
	}

	reconcile()

	condition := inUse()
	require.NotNil(t, condition)
	assert.Equal(t, metav1.ConditionFalse, condition.Status)
	assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonIdle), condition.Reason)
	assert.Empty(t, worktree.Status.UsedBy)
	version := worktree.ResourceVersion

	reconcile()
	inUse()
	assert.Equal(t, version, worktree.ResourceVersion, "status is written only on change")

	result, err := (worktreeobj.MountAccess{Client: kube, Reader: kube}).Admit(ctx, worktree, workspace, worktreeobj.WorkspaceHolder(workspace, worktreeobj.Write))
	require.NoError(t, err)
	require.True(t, result.Admitted)
	reconcile()

	condition = inUse()
	assert.Equal(t, metav1.ConditionTrue, condition.Status)
	assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonMountedByWorkspace), condition.Reason)
	require.Len(t, worktree.Status.UsedBy, 1)
	assert.Equal(t, repositoriesv1alpha1.UsageReference{Kind: worktreeobj.KindWorkspace, Name: workspace.Name, UID: workspace.UID, Mode: string(worktreeobj.Write), Since: worktree.Status.UsedBy[0].Since}, worktree.Status.UsedBy[0])
	assert.NotNil(t, worktree.Status.UsedBy[0].Since)

	require.NoError(t, (worktreeobj.MountAccess{Client: kube, Reader: kube}).ReleaseExcept(ctx, workspace, []repositoriesv1alpha1.Worktree{*worktree}, nil))

	pod := &corev1.Pod{
		Name: "outside-reader", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: "outside-data", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	require.NoError(t, kube.Create(ctx, pod))
	reconcile()

	condition = inUse()
	assert.Equal(t, string(repositoriesv1alpha1.WorktreeReasonPodConsumer), condition.Reason)
	assert.Contains(t, condition.Message, pod.Name)
	assert.Empty(t, worktree.Status.UsedBy)
}
