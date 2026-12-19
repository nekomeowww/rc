package repositories

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacecontroller "github.com/nekomeowww/rc/internal/controllers/workspaces"
	"github.com/nekomeowww/rc/internal/worktrees"
)

// The legacy label lacks the batch.kubernetes.io prefix on batchv1.JobNameLabel.
const legacyJobNameLabel = "job-name"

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
			if ok && !controllerutil.ContainsFinalizer(wt, worktreeDeletionFinalizer) && !inserted {
				inserted = true
				token := false
				workspace := &workspacesv1alpha1.Workspace{Name: "late-consumer", Namespace: ownershipNamespace, UID: "late-consumer-uid", Spec: workspacesv1alpha1.WorkspaceSpec{Image: ownershipRunnerImage, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}, AutomountServiceAccountToken: &token, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: ownershipWorktreeName, Path: ownershipWorktreeName, ReadOnly: true, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}}}
				require.NoError(t, c.Create(ctx, workspace))
				home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
				require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))
				require.NoError(t, c.Create(ctx, home))
				r := workspacecontroller.WorkspaceReconciler{Client: c, APIReader: c, Scheme: scheme, RunnerImage: ownershipRunnerImage}
				_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
				require.NoError(t, err)
				assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(workspace), new(corev1.Pod))), "a late direct-API mount must not create a runtime against a deleting Worktree")
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r := WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}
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
				remaining, err := (worktrees.MountAccess{Client: c, Reader: c}).Close(ctx, worktree)
				require.NoError(t, err)
				require.Empty(t, remaining)
			}

			return c.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	r := WorktreeExecReconciler{Client: kube, APIReader: kube, Scheme: scheme, RunnerImage: ownershipRunnerImage}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
	require.NoError(t, err)
	require.True(t, injected)

	jobs := new(batchv1.JobList)
	require.NoError(t, kube.List(ctx, jobs))
	assert.Empty(t, jobs.Items, "admission after Close cannot reopen the Worktree")
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	state, err := worktrees.Decode(worktree)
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
	r := WorktreeExecReconciler{Client: kube, APIReader: kube, Scheme: scheme, RunnerImage: ownershipRunnerImage}
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)})
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(exec), new(batchv1.Job)), "the admitted exec created its Job")
	require.NoError(t, kube.Delete(ctx, worktree))
	cleanup := WorktreeReconciler{Client: kube, APIReader: kube, Scheme: scheme}
	result, err := cleanup.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(worktree)})
	require.NoError(t, err)
	assert.Positive(t, result.RequeueAfter)
	require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
	condition := meta.FindStatusCondition(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionDeletionBlocked)
	require.NotNil(t, condition)
	assert.Equal(t, repositoriesv1alpha1.DeletionBlockedReasonWaitingForWriter, condition.Reason)
	assert.Contains(t, condition.Message, "WorktreeExec/early-exec")
}

// ROOT CAUSE:
//
// WorktreeExec treated an empty cached Pod list after Job loss as proof
// that the writer had stopped. Verify absence through the live API before
// releasing the writer or publishing a terminal result.
func TestWorktreeExecJobLoss(t *testing.T) {
	t.Parallel()
	t.Run("an empty cache cannot release a live writer", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		scheme := ownershipScheme(t)
		_, worktree, _ := ownershipStorage(t)
		exec, job := runningWorktreeExec(t, scheme)
		exec.Status = repositoriesv1alpha1.WorktreeExecStatus{}
		live := indexedFake(scheme).WithStatusSubresource(exec, worktree).WithObjects(exec, worktree).Build()
		cached := interceptor.NewClient(live, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*corev1.PodList); ok {
					return nil
				}

				return c.List(ctx, list, opts...)
			},
		})
		r := WorktreeExecReconciler{Client: cached, APIReader: live, Scheme: scheme, RunnerImage: ownershipRunnerImage}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)}
		_, err := r.Reconcile(ctx, req)
		require.NoError(t, err)
		require.NoError(t, live.Get(ctx, req.NamespacedName, job))
		require.NoError(t, live.Delete(ctx, job))
		pod := &corev1.Pod{
			Name:        "remaining",
			Spec:        job.Spec.Template.Spec,
			Annotations: job.Spec.Template.Annotations,
			Namespace:   exec.Namespace,
			Labels:      map[string]string{legacyJobNameLabel: job.Name},
			Finalizers:  []string{foreignFinalizer},
		}
		job.UID = "lost-job"
		require.NoError(t, controllerutil.SetControllerReference(job, pod, scheme))
		require.NoError(t, live.Create(ctx, pod))

		for range 2 {
			result, err := r.Reconcile(ctx, req)
			require.NoError(t, err)
			require.Positive(t, result.RequeueAfter)
			require.NoError(t, live.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
			state, err := worktrees.Decode(worktree)
			require.NoError(t, err)
			require.Len(t, state.Holders, 1)
			require.NoError(t, live.Get(ctx, req.NamespacedName, exec))
			assert.Nil(t, exec.Status.CompletedAt)
		}

		require.NoError(t, live.Get(ctx, client.ObjectKeyFromObject(pod), pod))
		pod.Finalizers = nil
		require.NoError(t, live.Update(ctx, pod))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)
		require.NoError(t, live.Get(ctx, req.NamespacedName, exec))
		require.NotNil(t, exec.Status.CompletedAt)
		require.NoError(t, live.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		state, err := worktrees.Decode(worktree)
		require.NoError(t, err)
		assert.Empty(t, state.Holders)

		jobs := new(batchv1.JobList)
		require.NoError(t, live.List(ctx, jobs))
		assert.Empty(t, jobs.Items)
	})
}

// ROOT CAUSE:
//
// Job names can be reused. The controller used a matching label as
// permission to delete another Pod, and a replacement Job as proof that
// the old writer was gone. Check execution identity and live mounts.
func TestWorktreeExecJobIdentity(t *testing.T) {
	t.Parallel()
	t.Run("does not delete unrelated Pods with the same Job label", func(t *testing.T) {
		t.Parallel()
		check := require.New(t)
		ctx := t.Context()
		scheme := ownershipScheme(t)
		_, tree, _ := ownershipStorage(t)
		exec, _ := runningWorktreeExec(t, scheme)
		foreign := &corev1.Pod{
			Name:      "unrelated",
			Namespace: exec.Namespace,
			Labels:    map[string]string{legacyJobNameLabel: exec.Name},
		}
		live := indexedFake(scheme).WithStatusSubresource(exec, tree).WithObjects(tree, exec, foreign).Build()
		r := WorktreeExecReconciler{Client: live, APIReader: live, Scheme: scheme, RunnerImage: ownershipRunnerImage}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)}
		result, err := r.Reconcile(ctx, req)
		check.NoError(err)
		check.NoError(live.Get(ctx, client.ObjectKeyFromObject(foreign), foreign))
		check.True(foreign.DeletionTimestamp.IsZero())
		check.Zero(result)
		check.NoError(live.Get(ctx, req.NamespacedName, exec))
		check.NotNil(exec.Status.CompletedAt)
	})

	t.Run("a replacement Job does not release the previous writer", func(t *testing.T) {
		t.Parallel()
		check := require.New(t)
		ctx := t.Context()
		scheme := ownershipScheme(t)
		_, tree, _ := ownershipStorage(t)
		exec, job := runningWorktreeExec(t, scheme)
		exec.Status = repositoriesv1alpha1.WorktreeExecStatus{}
		live := indexedFake(scheme).WithStatusSubresource(exec, tree).WithObjects(tree, exec).Build()
		r := WorktreeExecReconciler{Client: live, APIReader: live, Scheme: scheme, RunnerImage: ownershipRunnerImage}
		req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exec)}
		_, err := r.Reconcile(ctx, req)
		check.NoError(err)
		check.NoError(live.Get(ctx, req.NamespacedName, job))
		// Simulate a legacy Pod with no execution UID, still using the claim.
		pod := &corev1.Pod{
			Name:      "old-writer",
			Namespace: exec.Namespace,
			Labels:    map[string]string{batchv1.JobNameLabel: job.Name},
			Spec:      job.Spec.Template.Spec,
		}
		check.NoError(live.Create(ctx, pod))
		check.NoError(live.Delete(ctx, job))
		replacement := &batchv1.Job{Name: job.Name, Namespace: job.Namespace, UID: "new-job"}
		check.NoError(live.Create(ctx, replacement))

		for range 2 {
			result, err := r.Reconcile(ctx, req)
			check.NoError(err)
			check.Positive(result.RequeueAfter)
			check.NoError(live.Get(ctx, req.NamespacedName, exec))
			check.Nil(exec.Status.CompletedAt)
			check.Equal(job.Name, exec.Status.JobName)
			check.NoError(live.Get(ctx, client.ObjectKeyFromObject(tree), tree))
			state, err := worktrees.Decode(tree)
			check.NoError(err)
			check.Len(state.Holders, 1)
		}

		check.NoError(live.Delete(ctx, pod))
		result, err := r.Reconcile(ctx, req)
		check.NoError(err)
		check.Zero(result)
		check.NoError(live.Get(ctx, req.NamespacedName, exec))
		check.NotNil(exec.Status.CompletedAt)
		check.NoError(live.Get(ctx, req.NamespacedName, replacement))
		check.Equal("new-job", string(replacement.UID))
		check.NoError(live.Get(ctx, client.ObjectKeyFromObject(tree), tree))
		state, err := worktrees.Decode(tree)
		check.NoError(err)
		check.Empty(state.Holders)
	})
}
