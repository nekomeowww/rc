package worktreectrl

import (
	"context"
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
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/repositories/repotest"
	worktreeexecctrl "github.com/nekomeowww/rc/internal/controllers/repositories/worktreeexec"
	workspacectrl "github.com/nekomeowww/rc/internal/controllers/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	repoobj "github.com/nekomeowww/rc/internal/objects/repositories"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspace "github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	ownershipRunnerImage  = "ownership-runner:test"
	ownershipStorageClass = "standard"
)

func ownershipScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, batchv1.AddToScheme, coordinationv1.AddToScheme, repositoriesv1alpha1.AddToScheme, workspacesv1alpha1.AddToScheme} {
		require.NoError(t, add(scheme))
	}

	return scheme
}

// indexedFake registers the Workspace mount index the manager registers.
// indexedFake registers the field indexes of the manager cache, including
// the ones the Workspace controller lists by.
func indexedFake(scheme *runtime.Scheme) *fake.ClientBuilder {
	return fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.Workspace{}, worktreeobj.WorkspaceWorktreeIndex, worktreeobj.WorkspaceWorktreeIndexValues).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithIndex(&repositoriesv1alpha1.Worktree{}, workspace.WorktreeHolderIndex, workspace.WorktreeHolderIndexValues).
		WithIndex(&coordinationv1.Lease{}, workspace.RepositoryHolderIndex, workspace.RepositoryHolderIndexValues)
}

func ownershipStorage(t *testing.T) (*repositoriesv1alpha1.Repository, *repositoriesv1alpha1.Worktree, *corev1.PersistentVolumeClaim) {
	t.Helper()

	repository := &repositoriesv1alpha1.Repository{Name: "ownership-parent", Namespace: ownershipNamespace, Spec: repositoriesv1alpha1.RepositorySpec{Storage: repositoriesv1alpha1.RepositoryStorageSpec{Size: resource.MustParse("1Gi"), StorageClassName: ownershipStorageClass}}, Status: repositoriesv1alpha1.RepositoryStatus{VolumeClaimName: "ownership-parent"}}
	claimName := volumeclaim.Name(volumeclaim.Worktree, ownershipWorktreeName, 0)
	worktree := &repositoriesv1alpha1.Worktree{Name: ownershipWorktreeName, Namespace: ownershipNamespace, UID: ownershipWorktreeUID, Finalizers: []string{worktreeobj.DeletionFinalizer}, Labels: map[string]string{worktreeobj.GeneratedForLabel: ownershipWorkspaceName}, Spec: repositoriesv1alpha1.WorktreeSpec{RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name}, Branch: "feature"}, Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: claimName, Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}, {Type: repositoriesv1alpha1.WorktreeConditionVolumeReady, Status: metav1.ConditionTrue}}}}
	claim := repoobj.WorktreeVolumeClaim(worktree, claimName, repository.Name, worktreeobj.Plan{StorageClassName: ownershipStorageClass, Size: resource.MustParse("1Gi"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany}}, false)
	require.NoError(t, controllerutil.SetControllerReference(worktree, claim, ownershipScheme(t)))
	claim.Status.Phase = corev1.ClaimBound

	return repository, worktree, claim
}

func TestDirectLiveWorktreePVCDeletionConverges(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	repository, worktree, claim := ownershipStorage(t)
	scheme := ownershipScheme(t)
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim).WithObjects(repository, worktree, claim).Build()
	require.NoError(t, kube.Delete(ctx, claim))
	r := newReconciler(t, kube, kube)
	// ROOT CAUSE: the live Worktree path skipped terminating PVCs in
	// EnsureVolumeProtection and kept reporting Ready, with no finalizer owner
	// ever releasing the storage guard. A delete must fence use and converge.
	for range 3 {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
		require.NoError(t, err)
	}

	assert.True(t, apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(claim), new(corev1.PersistentVolumeClaim))), "unused directly deleted PVC must finish deleting")
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	assert.False(t, meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady))
	assert.True(t, worktree.DeletionTimestamp.IsZero(), "a storage delete must not implicitly delete the independent Worktree")
}

func TestDirectPVCDeletionWaitsForConsumerAndNeverReclones(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, claim := ownershipStorage(t)
	scheme := ownershipScheme(t)
	pod := &corev1.Pod{Name: "external-reader", Namespace: ownershipNamespace, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "data", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name, ReadOnly: true}}}}}
	// The Repository is intentionally absent. Storage cleanup must remain reachable.
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim).WithObjects(worktree, claim, pod).Build()
	require.NoError(t, kube.Delete(ctx, claim))
	r := newReconciler(t, kube, kube)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}
	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)

	current := new(corev1.PersistentVolumeClaim)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(claim), current))
	assert.Contains(t, current.Finalizers, worktreeobj.VolumeProtectionFinalizer, "do not remove protection from an actual consumer")
	require.NoError(t, kube.Delete(ctx, pod))

	for range 3 {
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)
	}

	assert.True(t, apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(claim), current)))
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	require.Equal(t, string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost), meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady).Reason)
	version := worktree.ResourceVersion
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	assert.Equal(t, version, worktree.ResourceVersion, "terminal storage deletion must not cause status update loops")
}

func TestDirectPVCDeletionIgnoresUnadmittedDesiredMount(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, claim := ownershipStorage(t)
	scheme := ownershipScheme(t)
	consumer := &workspacesv1alpha1.Workspace{Name: "suspended-consumer", Namespace: ownershipNamespace, Spec: workspacesv1alpha1.WorkspaceSpec{DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: ownershipWorktreeName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}, ReadOnly: true}}}}
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim).WithObjects(worktree, claim, consumer).Build()
	require.NoError(t, kube.Delete(ctx, claim))

	r := newReconciler(t, kube, kube)
	for range 3 {
		_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
		require.NoError(t, err)
	}

	assert.True(t, apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(claim), new(corev1.PersistentVolumeClaim))))
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	assert.True(t, worktreeobj.MountsClosed(worktree))
}

const (
	ownershipNamespace     = "test"
	ownershipWorktreeName  = "code"
	ownershipWorkspaceName = "owner"
	ownershipWorkspaceUID  = "owner-uid"
	ownershipWorktreeUID   = "code-uid"
)

func TestDeletingWorkspaceDoesNotBlockWorktreeGC(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	now := metav1.Now()
	consumer := &workspacesv1alpha1.Workspace{Name: ownershipWorkspaceName, Namespace: ownershipNamespace, UID: ownershipWorkspaceUID, DeletionTimestamp: &now, Finalizers: []string{metav1.FinalizerDeleteDependents}, Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: ownershipWorktreeName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: ownershipWorktreeName}}}}}
	worktree := &repositoriesv1alpha1.Worktree{Name: ownershipWorktreeName, Namespace: ownershipNamespace, UID: ownershipWorktreeUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.DeletionFinalizer}}
	kube := indexedFake(scheme).WithObjects(consumer, worktree).Build()
	r := newReconciler(t, kube, kube)
	// ROOT CAUSE: foreground GC waits for the dependent's finalizer, while
	// the finalizer counted its deleting owner as a live reference forever.
	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	assert.Zero(t, result.RequeueAfter)
	assert.True(t, apierrors.IsNotFound(kube.Get(t.Context(), client.ObjectKeyFromObject(worktree), new(repositoriesv1alpha1.Worktree))))
}

func TestWorktreeGCWaitsForRuntimeCleanupAndWriterThenFinishes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	now := metav1.Now()
	owner := &workspacesv1alpha1.Workspace{Name: ownershipWorkspaceName, Namespace: ownershipNamespace, UID: ownershipWorkspaceUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.WorkspaceCleanupFinalizer, metav1.FinalizerDeleteDependents}, Spec: workspacesv1alpha1.WorkspaceSpec{Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: ownershipWorktreeName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: ownershipWorktreeName}}}}}
	worktree := &repositoriesv1alpha1.Worktree{Name: ownershipWorktreeName, Namespace: ownershipNamespace, UID: ownershipWorktreeUID, DeletionTimestamp: &now, Finalizers: []string{worktreeobj.DeletionFinalizer}}
	writer := holdset.Holder{Kind: worktreeobj.KindWorktreeExec, Name: "independent-writer", UID: "independent-writer-uid", Mode: worktreeobj.Write}
	exec := &repositoriesv1alpha1.WorktreeExec{Name: writer.Name, Namespace: ownershipNamespace, UID: writer.UID}
	require.NoError(t, holdset.Encode(worktree, worktreeobj.HoldersAnnotation, holdset.State{Holders: []holdset.Holder{writer}}))
	kube := indexedFake(scheme).WithStatusSubresource(worktree).WithObjects(owner, worktree, exec).Build()
	r := newReconciler(t, kube, kube)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	// The Worktree controller waits for watch events, never for a timer.
	result, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.Zero(t, result.RequeueAfter)
	blocked := deletionBlocked(t, kube, worktree)
	require.NotNil(t, blocked)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, blocked.Reason, "an independent writer must still finish")

	require.NoError(t, (worktreeobj.MountAccess{Client: kube, Reader: kube}).Release(ctx, client.ObjectKeyFromObject(worktree), worktree.UID, writer.Key()))
	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	blocked = deletionBlocked(t, kube, worktree)
	require.NotNil(t, blocked)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForMounts, blocked.Reason, "runtime teardown still protects read-only and hot mounts")
	assert.Contains(t, blocked.Message, owner.Name)

	owner.Finalizers = []string{metav1.FinalizerDeleteDependents}
	require.NoError(t, kube.Update(ctx, owner))
	reconcileUntilGone(t, r, kube, req)
}

func TestWorktreeDeletionFinishesWhenGCRacesFinalizerPatch(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, _ := ownershipStorage(t)
	now := metav1.Now()
	worktree.DeletionTimestamp = &now
	injected := false
	kube := indexedFake(ownershipScheme(t)).WithObjects(worktree).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if current, ok := obj.(*repositoriesv1alpha1.Worktree); ok && !controllerutil.ContainsFinalizer(current, worktreeobj.DeletionFinalizer) {
				// ROOT CAUSE: real foreground GC can finish deletion between the final
				// GET and PATCH. NotFound means cleanup already converged, not failure.
				injected = true
				latest := new(repositoriesv1alpha1.Worktree)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(current), latest))
				latest.Finalizers = nil
				require.NoError(t, c.Update(ctx, latest))
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r := newReconciler(t, kube, kube)
	result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	assert.True(t, injected)
	assert.Zero(t, result.RequeueAfter)
	assert.True(t, apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(worktree), new(repositoriesv1alpha1.Worktree))))
}

// TestWorktreeCleanupWaitsForWriterAdmittedDuringClose checks the fence: a
// writer whose admission commits while cleanup closes the Worktree keeps
// deletion waiting.
func TestWorktreeCleanupWaitsForWriterAdmittedDuringClose(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	_, worktree, _ := ownershipStorage(t)
	now := metav1.Now()
	worktree.DeletionTimestamp = &now
	writer := holdset.Holder{Kind: worktreeobj.KindWorktreeExec, Name: "racing-exec", UID: "racing-exec-uid", Mode: worktreeobj.Write}
	exec := &repositoriesv1alpha1.WorktreeExec{Name: writer.Name, Namespace: worktree.Namespace, UID: writer.UID}
	injected := false
	kube := indexedFake(ownershipScheme(t)).WithStatusSubresource(worktree).WithObjects(worktree, exec).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok && !injected {
				// ROOT CAUSE: a writer admitted between the fence's read and its write
				// must either fail its CAS or be visible to the retried fence.
				injected = true
				_, err := holdset.Update(ctx, (worktreeobj.MountAccess{Client: c, Reader: c}).Store(client.ObjectKeyFromObject(worktree), worktree.UID), func(_ client.Object, state *holdset.State) (bool, error) {
					state.Put(writer)
					return true, nil
				})
				require.NoError(t, err)
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r := newReconciler(t, kube, kube)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	// The close loses its compare-and-swap. The competing write wakes the
	// next pass, so this one ends without a requeue.
	result, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	assert.True(t, injected)
	assert.Zero(t, result.RequeueAfter)

	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, req.NamespacedName, worktree))
	assert.Contains(t, worktree.Finalizers, worktreeobj.DeletionFinalizer)
	assert.True(t, worktreeobj.MountsClosed(worktree))
	blocked := deletionBlocked(t, kube, worktree)
	require.NotNil(t, blocked)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, blocked.Reason)

	require.NoError(t, (worktreeobj.MountAccess{Client: kube, Reader: kube}).Release(ctx, req.NamespacedName, worktree.UID, writer.Key()))
	reconcileUntilGone(t, r, kube, req)
}

// ROOT CAUSE:
//
// Deleting a pending clone released the clone reservation only if the cached
// Lease already showed it. When the Lease informer delivered the reservation
// after the Worktree had recorded its lost volume, every later pass returned
// early, so the reservation stayed. The Worktree still exists, so the
// Repository's sweep of gone owners could not remove it either.
//
// A Worktree that recorded VolumeClaimLost still releases a clone reservation
// the cache shows later.
func TestDeletedVolumeReleasesLateCloneReservation(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	repository, worktree, claim := ownershipStorage(t)
	repository.UID = "ownership-parent-uid"
	scheme := ownershipScheme(t)
	kube := indexedFake(scheme).WithStatusSubresource(worktree, claim, repository).WithObjects(repository, worktree, claim).Build()
	require.NoError(t, kube.Delete(ctx, claim))
	r := newReconciler(t, kube, kube)
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)}

	for range 3 {
		_, err := r.Reconcile(ctx, req)
		require.NoError(t, err)
	}

	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	require.Equal(t, string(repositoriesv1alpha1.WorktreeReasonVolumeClaimLost), meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady).Reason)

	// The Lease informer delivers the clone reservation only now.
	gate := volumeaccess.Gate{Client: kube, Reader: kube}
	_, err := holdset.Update(ctx, gate.Store(repository), func(_ client.Object, state *holdset.State) (bool, error) {
		state.Put(repoobj.CloneHolder(worktree))
		return true, nil
	})
	require.NoError(t, err)

	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)

	busy, err := gate.Busy(ctx, repository, "next-writer")
	require.NoError(t, err)
	assert.False(t, busy, "the late clone reservation is released")
}

func TestMountInsertedAfterFinalDeletionListIsNeverAdmitted(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, _ := ownershipStorage(t)
	now := metav1.Now()
	worktree.DeletionTimestamp = &now
	inserted := false
	kube := indexedFake(scheme).WithStatusSubresource(worktree, &workspacesv1alpha1.Workspace{}, &corev1.PersistentVolumeClaim{}).WithObjects(worktree).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			wt, ok := obj.(*repositoriesv1alpha1.Worktree)
			if ok && !controllerutil.ContainsFinalizer(wt, worktreeobj.DeletionFinalizer) && !inserted {
				inserted = true
				token := false
				workspace := &workspacesv1alpha1.Workspace{Name: "late-consumer", Namespace: ownershipNamespace, UID: "late-consumer-uid", Spec: workspacesv1alpha1.WorkspaceSpec{Image: ownershipRunnerImage, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}, AutomountServiceAccountToken: &token, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: ownershipWorktreeName, Path: ownershipWorktreeName, ReadOnly: true, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}}}
				require.NoError(t, c.Create(ctx, workspace))
				home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
				require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))
				require.NoError(t, c.Create(ctx, home))

				store, storeErr := managerconfig.NewStore(managerconfig.ManagerConfig{
					Runtime: managerconfig.RuntimeConfig{RunnerImage: ownershipRunnerImage},
				}, nil, "")
				require.NoError(t, storeErr)

				r := workspacectrl.WorkspaceReconciler{Client: c, APIReader: c, Scheme: scheme, Config: store}
				_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
				require.NoError(t, err)
				assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(workspace), new(corev1.Pod))), "a late direct-API mount must not create a runtime against a deleting Worktree")
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r := newReconciler(t, kube, kube)
	// ROOT CAUSE: inserting after both mount lists bypassed the finalizer check,
	// and Workspace resolution accepted the still-Ready deleting Worktree.
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	assert.True(t, inserted, "inject immediately before the actual finalizer removal")
}

// Formerly TestExecCannotStartAfterDeletionLeaseDisappears: foreground GC
// could remove the deletion Lease and let a writer acquire the vacant name.
// Writers now admit by CAS on the Worktree itself, so the equivalent premise is
// that an exec cannot start after Close, even when Close commits between the
// exec's admission read and its write (the WorktreeExec CAS race).
func TestExecCannotStartAfterClose(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, _ := ownershipStorage(t)
	exec := &repositoriesv1alpha1.WorktreeExec{Name: "late-exec", Namespace: ownershipNamespace, UID: "late-exec-uid", Spec: repositoriesv1alpha1.WorktreeExecSpec{WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: worktree.Name}, Command: []string{"probe-closed-storage"}}}
	injected := false
	kube := indexedFake(scheme).WithStatusSubresource(exec).WithObjects(worktree, exec).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok && !injected {
				injected = true
				// ROOT CAUSE: a writer that resolved Ready before the fence must not
				// create its Job once the fence has committed.
				remaining, err := (worktreeobj.MountAccess{Client: c, Reader: c}).Close(ctx, worktree)
				require.NoError(t, err)
				require.Empty(t, remaining)
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r, err := worktreeexecctrl.New(repotest.Kube(kube), ownershipRunnerImage)
	require.NoError(t, err)
	_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
	require.NoError(t, err)
	require.True(t, injected)

	jobs := new(batchv1.JobList)
	require.NoError(t, kube.List(ctx, jobs))
	assert.Empty(t, jobs.Items, "admission after Close cannot reopen the Worktree")
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	state, err := worktreeobj.Decode(worktree)
	require.NoError(t, err)
	assert.True(t, state.Closed)
	assert.Empty(t, state.Holders, "the rejected exec holds nothing")
}

func TestExecAdmittedBeforeCloseKeepsCleanupWaiting(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := ownershipScheme(t)
	_, worktree, _ := ownershipStorage(t)
	exec := &repositoriesv1alpha1.WorktreeExec{Name: "early-exec", Namespace: ownershipNamespace, UID: "early-exec-uid", Spec: repositoriesv1alpha1.WorktreeExecSpec{WorktreeRef: repositoriesv1alpha1.WorktreeReference{Name: worktree.Name}, Command: []string{"probe-early-writer"}}}
	kube := indexedFake(scheme).WithStatusSubresource(exec, worktree).WithObjects(worktree, exec).Build()
	r, err := worktreeexecctrl.New(repotest.Kube(kube), ownershipRunnerImage)
	require.NoError(t, err)
	_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(exec), new(batchv1.Job)), "the admitted exec created its Job")
	require.NoError(t, kube.Delete(ctx, worktree))
	cleanup := newReconciler(t, kube, kube)
	result, err := cleanup.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	// The exec's release changes the Worktree, which wakes the next pass.
	assert.Zero(t, result.RequeueAfter)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	condition := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionDeletionBlocked)
	require.NotNil(t, condition)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, condition.Reason)
	assert.Contains(t, condition.Message, "WorktreeExec/early-exec")
}
