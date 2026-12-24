package workspacectrl

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	repositoryaccess "github.com/nekomeowww/rc/internal/repositoryaccess"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func TestWorktreeAdmission(t *testing.T) {
	t.Parallel()

	t.Run("releases the parent before dependency checks", func(t *testing.T) {
		const missingEnvironmentReason = "EnvironmentNotFound"

		t.Parallel()

		for _, wantReason := range []string{missingEnvironmentReason, "WorktreeNotFound"} {
			t.Run(wantReason, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()

				scheme := newTestScheme(t)

				parent := &repositoriesv1alpha1.Repository{
					Name: "mounted-parent", Namespace: testNamespace, UID: "parent-uid", Generation: 1,
					Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: "mounted-parent", Conditions: []metav1.Condition{{
						Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1,
					}}},
				}

				workspace := &workspacesv1alpha1.Workspace{
					Name: "dependency-blocked", Namespace: testNamespace, UID: "workspace",
					Spec: workspacesv1alpha1.WorkspaceSpec{
						Image:        testRuntimeImage,
						DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
						Storage:      &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
						Mounts:       []workspacesv1alpha1.WorkspaceMount{{Name: "parent-mount", Path: "parent", RepositoryRef: &workspacesv1alpha1.LocalReference{Name: parent.Name}}},
					},
					// The Workspace records the runtime Pod its reservation was
					// admitted for.
					Status: workspacesv1alpha1.WorkspaceStatus{PodName: "dependency-blocked"},
				}
				if wantReason == missingEnvironmentReason {
					workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: "missing-environment"}}
				} else {
					workspace.Spec.Mounts = append(workspace.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{Name: "child-mount", Path: "child", WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "missing-child"}})
				}

				home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
				require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))
				pod := &corev1.Pod{Name: workspace.Name, Namespace: workspace.Namespace}
				c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(parent, workspace, home, pod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
				gate := repositoryaccess.Gate{Client: c, Reader: c}
				admission, err := gate.Acquire(ctx, parent, repositoryaccess.Holder(repositoryaccess.KindWorkspace, workspace, repositoryaccess.Mount), true)
				require.NoError(t, err)
				require.Equal(t, repositoryaccess.Admitted, admission)

				r := WorkspaceReconciler{Client: c, APIReader: c, Scheme: scheme, Config: newTestManagerConfigStore(t)}
				key := client.ObjectKeyFromObject(workspace)
				_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				busy, err := gate.Busy(ctx, parent, "sync")
				require.NoError(t, err)
				require.True(t, busy, "a present Pod must retain the parent reservation")
				require.NoError(t, c.Delete(ctx, pod))

				// The old dependency checks returned before reservation cleanup. A missing
				// dependency then blocked sync even after the runtime Pod disappeared.
				_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				require.NoError(t, c.Get(ctx, key, workspace))
				// Ready names the suspension; the condition of the missing
				// dependency names the dependency.
				require.True(t, slices.ContainsFunc(workspace.Status.Conditions, func(condition metav1.Condition) bool {
					return condition.Status == metav1.ConditionFalse && condition.Reason == wantReason
				}), "report %s on a condition", wantReason)

				busy, err = gate.Busy(ctx, parent, "sync")
				require.NoError(t, err)
				require.False(t, busy, "an absent Pod must release its reservation despite unavailable dependencies")

				admission, err = gate.Acquire(ctx, parent, holdset.Holder{Kind: repositoryaccess.KindRepositorySync, Name: "sync", UID: "sync-uid", Mode: repositoryaccess.Write}, true)
				require.NoError(t, err)
				require.Equal(t, repositoryaccess.Admitted, admission, "sync can proceed without deleting the Workspace")
			})
		}
	})

	t.Run("admits current mounts of a ready Workspace without listing Worktrees", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name: "admission", Namespace: testNamespace, UID: "admission-uid", Generation: 1,
			Spec: workspacesv1alpha1.WorkspaceSpec{Image: testRunnerImage, AutomountServiceAccountToken: new(false), Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}},
		}
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "mounted", Namespace: workspace.Namespace, UID: "mounted-uid",
			Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "mounted", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}},
		}
		workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: worktree.Name, Path: worktree.Name, ReadOnly: true, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}
		home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

		lists, patches, reads := 0, 0, 0
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, &corev1.Pod{}).WithObjects(workspace, worktree, home).WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				// The holder index lookup reads only the Worktrees ws holds
				// from the cache; count enumerations of the namespace.
				var listOpts client.ListOptions
				listOpts.ApplyOptions(opts)

				scoped := false
				if listOpts.FieldSelector != nil {
					_, scoped = listOpts.FieldSelector.RequiresExactMatch(worktreeHolderIndexName)
				}

				if _, ok := list.(*repositoriesv1alpha1.WorktreeList); ok && !scoped {
					lists++
				}

				return c.List(ctx, list, opts...)
			},
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok {
					reads++
				}

				return c.Get(ctx, key, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok {
					patches++
				}

				return c.Patch(ctx, obj, patch, opts...)
			},
		}).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		r := WorkspaceReconciler{Client: kube, APIReader: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
		_, err := r.Reconcile(ctx, req)
		require.NoError(t, err)

		pod := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, req.NamespacedName, pod))
		pod.Spec.NodeName = "admission-node"
		require.NoError(t, kube.Update(ctx, pod))
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kube.Status().Update(ctx, pod))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)

		helper := new(corev1.Pod)
		require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: workspaceobj.HotMountHelperName(workspace, workspaceobj.HotWorktreeMount{Name: worktree.Name})}, helper))
		helper.Status = pod.Status
		require.NoError(t, kube.Status().Update(ctx, helper))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)

		// ROOT CAUSE: every Ready reconciliation scanned all Worktrees to release old
		// mounts. Stable topology only needs idempotent admission of current mounts.
		lists, patches, reads = 0, 0, 0

		for range 3 {
			_, err = r.Reconcile(ctx, req)
			require.NoError(t, err)
		}

		assert.Zero(t, lists, "stable Ready must not enumerate namespace Worktrees")
		assert.Zero(t, patches, "existing admissions are idempotent")
		assert.Positive(t, reads, "current mounts still pass admission checks")

		// A removed mount remains reserved until its helper has actually disappeared.
		require.NoError(t, kube.Get(ctx, req.NamespacedName, workspace))
		workspace.Spec.Mounts = nil
		workspace.Generation++
		require.NoError(t, kube.Update(ctx, workspace))

		helper.Finalizers = []string{"test/hold"}
		require.NoError(t, kube.Update(ctx, helper))
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)

		gate := worktrees.MountAccess{Client: kube, Reader: kube}
		remaining, err := gate.Close(ctx, worktree)
		require.NoError(t, err)
		assert.NotEmpty(t, remaining, "terminating helpers retain their admission")
		require.NoError(t, kube.Get(ctx, client.ObjectKeyFromObject(helper), helper))
		helper.Finalizers = nil
		require.NoError(t, kube.Update(ctx, helper))
		r = WorkspaceReconciler{Client: kube, APIReader: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)
		remaining, err = gate.Close(ctx, worktree)
		require.NoError(t, err)
		assert.Empty(t, remaining, "topology cleanup releases a removed Worktree")

		lists = 0
		_, err = r.Reconcile(ctx, req)
		require.NoError(t, err)
		assert.Zero(t, lists, "cleanup does not recur after topology converges")
	})

	// ROOT CAUSE:
	//
	// The suspended path skipped the release when the Workspace recorded no
	// runtime Pod and the cache showed no Worktree it held. A Repository mount
	// hold admitted for a Pod that was never created (a crash between the
	// admission and the create, or a suspend in that window) stayed held, and
	// blocked the Repository's writers, until the Workspace next stopped a Pod
	// or was deleted.
	//
	// Repository holds are now found in the cache through
	// RepositoryHolderIndex, and the suspended path releases them too.
	t.Run("releases a Repository hold of a suspended Workspace that records no Pod", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

		scheme := newTestScheme(t)

		parent := &repositoriesv1alpha1.Repository{
			Name: "orphan-parent", Namespace: testNamespace, UID: "orphan-parent-uid", Generation: 1,
			Status: repositoriesv1alpha1.RepositoryStatus{ObservedGeneration: 1, VolumeClaimName: "orphan-parent", Conditions: []metav1.Condition{{
				Type: repositoriesv1alpha1.RepositoryConditionStorageReady, Status: metav1.ConditionTrue, ObservedGeneration: 1,
			}}},
		}
		workspace := &workspacesv1alpha1.Workspace{
			Name: "orphan-hold", Namespace: testNamespace, UID: "orphan-hold-uid",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:        testRuntimeImage,
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended,
				Storage:      &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
				Mounts:       []workspacesv1alpha1.WorkspaceMount{{Name: "parent-mount", Path: "parent", RepositoryRef: &workspacesv1alpha1.LocalReference{Name: parent.Name}}},
			},
		}
		home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))

		c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(parent, workspace, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		gate := repositoryaccess.Gate{Client: c, Reader: c}
		admission, err := gate.Acquire(ctx, parent, repositoryaccess.Holder(repositoryaccess.KindWorkspace, workspace, repositoryaccess.Mount), true)
		require.NoError(t, err)
		require.Equal(t, repositoryaccess.Admitted, admission)

		r := WorkspaceReconciler{Client: c, APIReader: c, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		_, err = r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		busy, err := gate.Busy(ctx, parent, "sync")
		require.NoError(t, err)
		assert.False(t, busy, "a suspended Workspace without a Pod must release its Repository hold")
	})

	t.Run("releases a closed mount while suspending", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()

		scheme := newTestScheme(t)

		worktree := &repositoriesv1alpha1.Worktree{Name: "closed", Namespace: testNamespace, UID: "closed-uid", Status: repositoriesv1alpha1.WorktreeStatus{VolumeClaimName: "closed", Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue}}}}
		workspace := &workspacesv1alpha1.Workspace{Name: "suspend-closed", Namespace: testNamespace, UID: "suspend-closed-uid", Spec: workspacesv1alpha1.WorkspaceSpec{Image: testRunnerImage, Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")}, DesiredState: workspacesv1alpha1.WorkspaceDesiredStateSuspended, Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: worktree.Name, Path: worktree.Name, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}, ReadOnly: true}}}}
		home := &corev1.PersistentVolumeClaim{Name: workspace.Name, Namespace: workspace.Namespace, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
		pod := &corev1.Pod{Name: workspace.Name, Namespace: workspace.Namespace}
		require.NoError(t, controllerutil.SetControllerReference(workspace, home, scheme))
		require.NoError(t, controllerutil.SetControllerReference(workspace, pod, scheme))
		kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(worktree, workspace, home).WithObjects(worktree, workspace, home, pod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		gate := worktrees.MountAccess{Client: kube, Reader: kube}
		admitted, err := gate.Admit(ctx, worktree, workspace, worktrees.WorkspaceHolder(workspace, worktrees.Read))
		require.NoError(t, err)
		require.True(t, admitted.Admitted)

		remaining, err := gate.Close(ctx, worktree)
		require.NoError(t, err)
		require.NotEmpty(t, remaining)

		r := WorkspaceReconciler{Client: kube, APIReader: kube, Scheme: scheme, Config: newTestManagerConfigStore(t)}
		// ROOT CAUSE: dependency resolution rejected the deletion fence before the
		// suspend path could tear down its runtime and release the admitted mount.
		for range 3 {
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
			require.NoError(t, err)
		}

		assert.True(t, apierrors.IsNotFound(kube.Get(ctx, client.ObjectKeyFromObject(pod), new(corev1.Pod))))
		remaining, err = gate.Close(ctx, worktree)
		require.NoError(t, err)
		assert.Empty(t, remaining, "suspension must drain storage even after admission closes")
	})
}
