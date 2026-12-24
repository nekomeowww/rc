package worktreectrl

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestWorktreeDeletionWaitsForPendingClaim(t *testing.T) {
	t.Parallel()

	typedName := volumeclaim.Name(volumeclaim.Worktree, testWorktreeName, 0)
	for _, scenario := range []struct {
		name      string
		claimName string
		recorded  bool
	}{
		{name: "typed-recorded", claimName: typedName, recorded: true},
		{name: "typed-before-status-write", claimName: typedName},
		{name: "legacy-recorded", claimName: "retained-checkout", recorded: true},
		{name: "legacy-before-status-write", claimName: testWorktreeName},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			kube, repository, _ := syncFixture(t)

			worktree := &repositoriesv1alpha1.Worktree{
				Name: testWorktreeName, Namespace: repository.Namespace, UID: "pending-worktree", Finalizers: []string{worktreeobj.DeletionFinalizer},
				Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}},
			}
			if scenario.recorded {
				worktree.Status.VolumeClaimName = scenario.claimName
			}

			require.NoError(t, kube.Create(t.Context(), worktree))
			gate := volumeaccess.Gate{Client: kube, Reader: kube}
			admission, err := gate.Acquire(t.Context(), repository, repoobj.CloneHolder(worktree), true)
			require.NoError(t, err)
			require.Equal(t, volumeaccess.Admitted, admission)

			claim := repoobj.WorktreeVolumeClaim(worktree, scenario.claimName, repository.Status.VolumeClaimName, worktreeobj.Plan{StorageClassName: repository.Spec.Storage.StorageClassName, Size: repository.Spec.Storage.Size, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}}, false)
			require.NoError(t, controllerutil.SetControllerReference(worktree, claim, kube.Scheme()))
			claim.Status.Phase = corev1.ClaimPending
			require.NoError(t, kube.Create(t.Context(), claim))

			if scenario.claimName != typedName && scenario.recorded {
				// A Bound typed-name decoy must not override the recorded legacy claim.
				decoy := claim.DeepCopy()
				decoy.Name, decoy.ResourceVersion, decoy.UID = typedName, "", ""
				decoy.Status.Phase = corev1.ClaimBound
				require.NoError(t, kube.Create(t.Context(), decoy))
			}

			require.NoError(t, kube.Delete(t.Context(), worktree))
			reconciler := newReconciler(t, kube, kube)
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

			// ROOT CAUSE:
			// Deletion looked up the CR name instead of the selected PVC reference.
			// A Pending typed PVC therefore appeared absent, releasing its clone
			// reservation and finalizer while CSI could still be copying the source.
			for range 2 {
				result, err := reconciler.Reconcile(t.Context(), request)
				require.NoError(t, err)
				// The claim's events wake the next pass; nothing polls it.
				assert.Zero(t, result.RequeueAfter, "wait for the actual Pending clone")
				busy, err := gate.Busy(t.Context(), repository, "other-writer")
				require.NoError(t, err)
				assert.True(t, busy, "retain the clone reservation while its PVC is Pending")

				current := new(repositoriesv1alpha1.Worktree)
				require.NoError(t, kube.Get(t.Context(), request.NamespacedName, current), "retain the deleting Worktree")
				require.Contains(t, current.Finalizers, worktreeobj.DeletionFinalizer)
				require.Equal(t, worktree.Status.VolumeClaimName, current.Status.VolumeClaimName, "deletion must not replace a recorded legacy reference")
			}

			claim.Status.Phase = corev1.ClaimBound
			require.NoError(t, kube.Status().Update(t.Context(), claim))
			reconcileUntilGone(t, reconciler, kube, request)
			busy, err := gate.Busy(t.Context(), repository, "other-writer")
			require.NoError(t, err)
			assert.False(t, busy, "release the source reservation after clone completion")
		})
	}
}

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
	writer := holdset.Holder{Kind: worktreeobj.KindWorktreeExec, Name: "busy-exec", UID: "busy-exec-uid", Mode: worktreeobj.Write}
	exec := &repositoriesv1alpha1.WorktreeExec{Name: writer.Name, Namespace: ownershipNamespace, UID: writer.UID}
	require.NoError(t, holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{writer}}))

	pod := &corev1.Pod{
		Name: "reader", Namespace: ownershipNamespace,
		Spec:   corev1.PodSpec{Volumes: []corev1.Volume{{Name: statusVolumeName, PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	kube := indexedFake(scheme).
		WithStatusSubresource(worktree, claim, pod).
		WithObjects(repository, worktree, claim, workspace, exec, pod).Build()
	r := newReconciler(t, kube, kube)
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	// A live Worktree never publishes DeletionBlocked.
	_, err := r.Reconcile(ctx, request)
	require.NoError(t, err)
	assert.Nil(t, deletionBlocked(t, kube, worktree))

	require.NoError(t, kube.Delete(ctx, worktree))

	steps := []struct {
		reason  string
		message string
		unblock func()
	}{
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, "WorktreeExec/busy-exec", func() {
			require.NoError(t, (worktreeobj.MountAccess{Client: kube, Reader: kube}).Release(ctx, request.NamespacedName, worktree.UID, writer.Key()))
		}},
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts, ownershipWorkspaceName, func() { require.NoError(t, kube.Delete(ctx, workspace)) }},
		{repositoriesv1alpha1.DeletionBlockedReasonWaitingForPods, pod.Name, func() { require.NoError(t, kube.Delete(ctx, pod)) }},
	}
	for _, step := range steps {
		result, err := r.Reconcile(ctx, request)
		require.NoError(t, err)
		// Each wait ends with a watch event on what it waits for.
		assert.Zero(t, result.RequeueAfter)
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
	assert.NotContains(t, worktree.Finalizers, worktreeobj.DeletionFinalizer)
}

func TestWorktreeDeletionBlockedWaitsForPendingVolume(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	repository, worktree, claim := ownershipStorage(t)
	claim.Status.Phase = corev1.ClaimPending
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim).WithObjects(repository, worktree, claim).Build()
	r := newReconciler(t, kube, kube)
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
	r := newReconciler(t, kube, kube)

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	assert.Nil(t, deletionBlocked(t, kube, worktree), "storage deletion of a live Worktree is not Worktree deletion")
	assert.True(t, worktreeobj.MountsClosed(worktree))
}
