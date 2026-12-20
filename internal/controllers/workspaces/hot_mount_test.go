package workspaces

import (
	"context"
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/internal/worktrees"
)

func TestHotMount(t *testing.T) {
	t.Parallel()

	t.Run("keeps ready Worktree mounts out of the topology", func(t *testing.T) {
		t.Parallel()

		const (
			firstMount  = "code"
			secondMount = "second"
		)

		workspace := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Mounts: []workspacesv1alpha1.WorkspaceMount{{Name: firstMount, Path: firstMount}},
			},
		}
		resolved := &workspaceobj.ResolvedWorkspace{Runtime: testRCPlatform(t), Image: testRunnerImage}
		baseHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, "00a91221ed6ed3c1fa84ea61df8776d479c0b230f8c903495aed55a13bc0c386", baseHash, "controller upgrade changes the runtime topology")

		workspace.Spec.Mounts = append(workspace.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{
			Name: secondMount, Path: secondMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: secondMount},
		})
		afterMountHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.Equal(t, baseHash, afterMountHash)

		resolved.StaticWorktreeMounts = []workspacesv1alpha1.WorkspaceMount{workspace.Spec.Mounts[1]}
		deferredHash, err := workspaceobj.ComputeTopologyHash(workspace, resolved)
		require.NoError(t, err)
		assert.NotEqual(t, baseHash, deferredHash)
	})

	t.Run("replaces an idle runtime after a controller upgrade", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, coordinationv1.AddToScheme(scheme))
		require.NoError(t, rbacv1.AddToScheme(scheme))
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
			Name: "upgrade", Namespace: testNamespace, UID: types.UID("upgrade-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:   testRunnerImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("20Gi")},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name: workspace.Name, Namespace: workspace.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		oldPod := &corev1.Pod{
			Name: workspace.Name, Namespace: workspace.Namespace, Annotations: map[string]string{workspaceobj.WorkspaceTopologyAnnotation: "platform-v2"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: workspacesv1alpha1.GroupVersion.String(), Kind: "Workspace", Name: workspace.Name, UID: workspace.UID, Controller: new(true)}},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(workspace, home, oldPod).WithObjects(workspace, home, oldPod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
		key := client.ObjectKeyFromObject(workspace)
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.Error(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "replace the old runtime Pod")

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		newPod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, newPod))
		assert.Equal(t, workspaceobj.WorkspaceRuntimePolicyVersion, newPod.Annotations[workspaceobj.WorkspaceRuntimePolicyAnnotation])
		assert.NotEmpty(t, newPod.Spec.Volumes[1].HostPath, "new Linux runtime supports hot Worktree mounts")
	})

	t.Run("keeps the runtime and an active process", func(t *testing.T) {
		t.Parallel()

		const mountName = "new"

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, coordinationv1.AddToScheme(scheme))
		require.NoError(t, rbacv1.AddToScheme(scheme))
		require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
			Name: "hot-workspace", Namespace: testNamespace, UID: types.UID("workspace-uid"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image: testRunnerImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					StorageClassName: testStorageClass, Size: resource.MustParse("20Gi"),
				},
			},
		}
		home := &corev1.PersistentVolumeClaim{
			Name: workspace.Name, Namespace: workspace.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).
			WithStatusSubresource(workspace, home, &corev1.Pod{}, &workspacesv1alpha1.WorkspaceExec{}, &repositoriesv1alpha1.Worktree{}).
			WithObjects(workspace, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
		key := client.ObjectKeyFromObject(workspace)
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)

		runtimePod := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		assert.Empty(t, runtimePod.Spec.Volumes[0].HostPath, "home stays a PVC")

		runtimeUID := types.UID("runtime-uid")
		runtimePod.UID = runtimeUID
		runtimePod.Spec.NodeName = "node-a"
		require.NoError(t, kubeClient.Update(ctx, runtimePod))
		runtimePod.Status.Phase = corev1.PodRunning
		runtimePod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, runtimePod))

		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "active", Namespace: workspace.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:   []string{"sleep", "3600"},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		require.NoError(t, kubeClient.Create(ctx, process))
		require.NoError(t, kubeClient.Status().Update(ctx, process))
		worktree := &repositoriesv1alpha1.Worktree{
			Name: "new-worktree", Namespace: workspace.Namespace, UID: types.UID("worktree-uid"),
			Status: repositoriesv1alpha1.WorktreeStatus{
				VolumeClaimName: "new-worktree", WorktreePath: repositoryRootMountPath,
				Conditions: []metav1.Condition{{Type: repositoriesv1alpha1.WorktreeConditionReady, Status: metav1.ConditionTrue, Reason: "Ready"}},
			},
		}
		require.NoError(t, kubeClient.Create(ctx, worktree))
		require.NoError(t, kubeClient.Status().Update(ctx, worktree))
		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: mountName, Path: mountName, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}}}
		require.NoError(t, kubeClient.Update(ctx, workspace))

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		assert.Equal(t, runtimeUID, runtimePod.UID, "adding a Worktree retains the runtime Pod")

		mount := workspaceobj.HotWorktreeMount{Name: mountName, Worktree: worktree.Name, Path: mountName, ClaimName: worktree.Name}
		helper := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: workspaceobj.HotMountHelperName(workspace, mount), Namespace: workspace.Namespace}, helper))
		assert.Equal(t, "node-a", helper.Spec.NodeName)
		assert.Equal(t, worktree.Name, helper.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
		assert.True(t, *helper.Spec.Containers[0].SecurityContext.Privileged)
		assert.Equal(t, corev1.MountPropagationBidirectional, *helper.Spec.Containers[0].VolumeMounts[1].MountPropagation)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(worktree), worktree))
		state, err := worktrees.Decode(worktree)
		require.NoError(t, err)
		require.Len(t, state.Holders, 1)
		assert.Equal(t, workspace.UID, state.Holders[0].UID)
		assert.Equal(t, worktrees.Write, state.Holders[0].Mode, "a writable hot mount holds the Worktree writer")
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(process), process))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseRunning, process.Status.Phase)

		helper.Status.Phase = corev1.PodRunning
		helper.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		require.NoError(t, kubeClient.Status().Update(ctx, helper))
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		require.NoError(t, err)
		require.NoError(t, kubeClient.Get(ctx, key, workspace))
		ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
		require.NoError(t, kubeClient.Get(ctx, key, runtimePod))
		assert.Equal(t, runtimeUID, runtimePod.UID)
	})

	t.Run("creates a cleanup Pod without the PVC after a failure", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

		workspace := &workspacesv1alpha1.Workspace{
			Name: "mount-workspace", Namespace: testNamespace, UID: types.UID("workspace-uid"),
		}
		helper := &corev1.Pod{
			Name: "workspace-hot-test", Namespace: testNamespace,
			Spec: corev1.PodSpec{
				NodeName: "node-a",
				Containers: []corev1.Container{{Env: []corev1.EnvVar{
					{Name: workspaceobj.HotMountVisibleEnv, Value: "/publish-visible/code"},
					{Name: workspaceobj.HotMountRootEnv, Value: "/publish-roots/worktree"},
				}}},
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&corev1.Pod{}).WithObjects(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
		reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
		cleaned, message, err := reconciler.cleanFailedHotMount(ctx, workspace, helper, reconciler.RunnerImage)
		require.NoError(t, err)
		assert.False(t, cleaned)
		assert.Equal(t, "Cleaning up failed hot Worktree mount", message)

		cleaner := new(corev1.Pod)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: helper.Name + "-clean", Namespace: testNamespace}, cleaner))
		assert.Equal(t, "node-a", cleaner.Spec.NodeName)
		assert.Len(t, cleaner.Spec.Volumes, 2, "cleanup does not require the failed Worktree PVC")

		for _, volume := range cleaner.Spec.Volumes {
			assert.NotNil(t, volume.HostPath)
		}

		cleaner.Status.Phase = corev1.PodSucceeded
		require.NoError(t, kubeClient.Status().Update(ctx, cleaner))
		cleaned, message, err = reconciler.cleanFailedHotMount(ctx, workspace, helper, reconciler.RunnerImage)
		require.NoError(t, err)
		assert.True(t, cleaned)
		assert.Empty(t, message)
	})

	// A node reboot restarts the runtime container in place (same Pod UID) but
	// terminates every hot mount helper, whose restart policy is Never. Once the
	// cleanup Pod has unmounted the old target, the helper must be replaced instead
	// of reporting HotMountFailed forever.
	t.Run("remounts an exited mount after cleanup", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		runtimePod := &corev1.Pod{
			Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace, UID: types.UID("runtime-uid"),
			Spec: corev1.PodSpec{NodeName: "remount-node"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}

		const mountName = "code"

		mount := workspaceobj.HotWorktreeMount{Name: mountName, Worktree: mountName, Path: mountName, ClaimName: mountName}
		reconcileMounts := func() (bool, string, string) {
			t.Helper()
			// Active processes must not block restoring a mount that is already gone.
			result, err := fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, true, fixture.reconciler.RunnerImage)
			require.NoError(t, err)

			return result.ready, result.reason, result.message
		}
		helperKey := client.ObjectKey{Name: workspaceobj.HotMountHelperName(fixture.workspace, mount), Namespace: fixture.workspace.Namespace}
		cleanerKey := client.ObjectKey{Name: helperKey.Name + "-clean", Namespace: helperKey.Namespace}
		setPhase := func(key client.ObjectKey, phase corev1.PodPhase, ready corev1.ConditionStatus) {
			t.Helper()

			pod := new(corev1.Pod)
			require.NoError(t, fixture.client.Get(fixture.ctx, key, pod))
			pod.Status.Phase = phase
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
			require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
		}

		_, reason, _ := reconcileMounts()
		require.Equal(t, "Mounting", reason)
		setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)

		ready, _, _ := reconcileMounts()
		require.True(t, ready)

		setPhase(helperKey, corev1.PodSucceeded, corev1.ConditionFalse)

		_, reason, _ = reconcileMounts()
		require.Equal(t, "HotMountCleanup", reason)
		setPhase(cleanerKey, corev1.PodSucceeded, corev1.ConditionFalse)

		_, reason, message := reconcileMounts()
		assert.Equal(t, "HotMountFailed", reason)
		assert.Equal(t, "Hot Worktree mount code exited; remounting", message)
		require.Error(t, fixture.client.Get(fixture.ctx, helperKey, new(corev1.Pod)), "exited helper is deleted")

		_, reason, _ = reconcileMounts()
		assert.Equal(t, "Unmounting", reason)
		require.Error(t, fixture.client.Get(fixture.ctx, cleanerKey, new(corev1.Pod)), "cleanup Pod of the exited helper is deleted")

		_, reason, _ = reconcileMounts()
		assert.Equal(t, "Mounting", reason)

		helper := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, helperKey, helper))
		assert.Empty(t, helper.Status.Phase, "a new helper replaces the exited one")
		assert.Equal(t, string(runtimePod.UID), helper.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation])
		setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)

		ready, _, _ = reconcileMounts()
		assert.True(t, ready)
	})

	t.Run("backs off a crash loop and resets when ready", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconciler.hotMountRetries.clk = fixture.clock

		runtimePod := &corev1.Pod{
			Name: fixture.workspace.Name, Namespace: fixture.workspace.Namespace, UID: types.UID("runtime-uid"),
			Spec: corev1.PodSpec{NodeName: "backoff-node"},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}

		const brokenMountName = "broken"

		mount := workspaceobj.HotWorktreeMount{Name: brokenMountName, Worktree: brokenMountName, Path: brokenMountName, ClaimName: brokenMountName}
		helperKey := client.ObjectKey{Name: workspaceobj.HotMountHelperName(fixture.workspace, mount), Namespace: fixture.workspace.Namespace}
		cleanerKey := client.ObjectKey{Name: helperKey.Name + "-clean", Namespace: helperKey.Namespace}

		setPhase := func(key client.ObjectKey, phase corev1.PodPhase, ready corev1.ConditionStatus) {
			t.Helper()

			pod := new(corev1.Pod)
			require.NoError(t, fixture.client.Get(fixture.ctx, key, pod))
			pod.Status.Phase = phase
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
			require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
		}

		failHelperOnce := func() {
			t.Helper()
			setPhase(helperKey, corev1.PodFailed, corev1.ConditionFalse)

			res, err := fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
			require.NoError(t, err)
			require.Equal(t, "HotMountCleanup", res.reason)

			setPhase(cleanerKey, corev1.PodSucceeded, corev1.ConditionFalse)

			res, err = fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
			require.NoError(t, err)
			require.Equal(t, "HotMountFailed", res.reason)

			res, err = fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
			require.NoError(t, err)
			require.Equal(t, "Unmounting", res.reason)
		}

		// Start helper and fail once -> immediate remount (transient exit).
		res, err := fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
		require.NoError(t, err)
		require.Equal(t, "Mounting", res.reason)

		failHelperOnce()

		res, err = fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
		require.NoError(t, err)
		require.Equal(t, "Mounting", res.reason)
		require.Zero(t, res.retryAfter)

		// Fail a second consecutive time without becoming Ready -> enters backoff.
		failHelperOnce()

		res, err = fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
		require.NoError(t, err)
		assert.False(t, res.ready)
		assert.Equal(t, "HotMountFailed", res.reason)
		assert.Contains(t, res.message, "backing off")
		assert.Positive(t, res.retryAfter)
		require.Error(t, fixture.client.Get(fixture.ctx, helperKey, new(corev1.Pod)), "no replacement helper is created during backoff")

		// Advance clock past backoff -> replacement helper is created, becomes Ready, and clears backoff.
		fixture.clock.Step(res.retryAfter)

		res, err = fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
		require.NoError(t, err)
		require.Equal(t, "Mounting", res.reason)
		require.Zero(t, res.retryAfter)

		setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)

		res, err = fixture.reconciler.reconcileHotMounts(fixture.ctx, fixture.workspace, runtimePod, []workspaceobj.HotWorktreeMount{mount}, false, fixture.reconciler.RunnerImage)
		require.NoError(t, err)
		assert.True(t, res.ready)
	})

	// ROOT CAUSE:
	//
	// WorkspaceReconciler.Reconcile recorded admission rejections for hot-mount
	// helper Pods in r.admissionRetries via hotMountRequeueAfter, but never checked
	// r.admissionRetries.pending(hotMountRetryKey) before calling reconcileHotMounts.
	// Any unrelated watch event (for example status update or informer resync)
	// immediately retried helper Pod creation in a tight loop, ignoring backoff.
	//
	// Check r.admissionRetries.pending(hotMountRetryKey) before calling
	// reconcileHotMounts and return RequeueAfter while backoff is pending.
	t.Run("backs off admission retries", func(t *testing.T) {
		t.Parallel()

		t.Run("skips hot-mount helper pod creation while admission retry backoff is pending", func(t *testing.T) {
			t.Parallel()

			fixture := newRuntimeRecoveryFixture(t)
			fixture.setPodReady(t, "ready-runtime")
			fixture.pod.Spec.NodeName = auditTestNodeName
			require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))

			wt := &repositoriesv1alpha1.Worktree{
				Name:      "backoff-wt",
				Namespace: fixture.workspace.Namespace,
				UID:       "backoff-wt-uid",
				Status: repositoriesv1alpha1.WorktreeStatus{
					VolumeClaimName: "backoff-wt-pvc",
					WorktreePath:    repositoryRootMountPath,
					Conditions: []metav1.Condition{
						{
							Type:   repositoriesv1alpha1.WorktreeConditionReady,
							Status: metav1.ConditionTrue,
							Reason: auditTestReadyReason,
						},
					},
				},
			}
			require.NoError(t, fixture.client.Create(fixture.ctx, wt))

			fixture.workspace.Generation = 3
			fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{
				{
					Name: "extra",
					Path: "extra",
					WorktreeRef: &workspacesv1alpha1.LocalReference{
						Name: wt.Name,
					},
				},
			}
			require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

			createAttempts := 0
			wrapped := interceptor.NewClient(fixture.client, interceptor.Funcs{
				Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if _, ok := obj.(*corev1.Pod); ok {
						createAttempts++
						return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, obj.GetName(), stderrors.New("pod security admission rejected"))
					}

					return c.Create(ctx, obj, opts...)
				},
			})
			fixture.reconciler.Client = wrapped
			fixture.reconciler.APIReader = wrapped

			req := reconcile.Request{
				NamespacedName: client.ObjectKeyFromObject(fixture.workspace),
			}

			res1, err := fixture.reconciler.Reconcile(fixture.ctx, req)
			require.NoError(t, err)
			assert.Equal(t, 1, createAttempts, "first reconcile should attempt helper Pod creation once")
			assert.Positive(t, res1.RequeueAfter)

			res2, err := fixture.reconciler.Reconcile(fixture.ctx, req)
			require.NoError(t, err)
			assert.Equal(t, 1, createAttempts, "immediate retry during backoff must not re-attempt helper Pod creation")
			assert.Positive(t, res2.RequeueAfter)
		})
	})

	// ROOT CAUSE:
	//
	// hotMountsGone only listed hot-mount helper Pods (ListManyHelpersOf) and
	// ignored orphan cleanup Pods (ListManyCleanupsOf). In addition,
	// releaseClaims returned nil when removeHotMounts reported removed=false,
	// allowing finalizeWorkspace to skip releasing Worktree/Repository holders
	// and remove the Workspace finalizer while a cleanup Pod still existed.
	//
	// Check both helper and cleanup Pods in hotMountsGone, and make
	// releaseClaims report whether claim release completed so finalizeWorkspace
	// keeps the finalizer and requeues until cleanup Pods are gone.
	t.Run("blocks finalization when a hot-mount cleanup pod remains", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		cleanupPod := &corev1.Pod{
			Name:       "orphan-helper-clean",
			Namespace:  fixture.workspace.Namespace,
			UID:        "orphan-cleanup-uid",
			Finalizers: []string{"example.com/keep-cleanup"},
			Labels: map[string]string{
				workspaceobj.WorkspaceManagedByLabel: fixture.workspace.Name,
				workspacemodel.HotMountCleanupLabel:  workspacemodel.HotMountLabelValue,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: workspacesv1alpha1.GroupVersion.String(),
					Kind:       testArchiveKind,
					Name:       fixture.workspace.Name,
					UID:        fixture.workspace.UID,
					Controller: new(true),
				},
			},
		}
		require.NoError(t, fixture.client.Create(fixture.ctx, cleanupPod))

		gone, err := fixture.reconciler.hotMountsGone(fixture.ctx, fixture.workspace)
		require.NoError(t, err)
		assert.False(t, gone, "hotMountsGone must return false while a hot-mount cleanup Pod still exists")

		// Verify finalizeWorkspace keeps the finalizer and reports WaitingForHotMounts.
		fixture.workspace.Finalizers = []string{workspaceFinalizer}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.workspace))

		req := reconcile.Request{
			NamespacedName: client.ObjectKeyFromObject(fixture.workspace),
		}
		res, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Positive(t, res.RequeueAfter)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, persisted))
		assert.Contains(t, persisted.Finalizers, workspaceFinalizer)
		blocked := meta.FindStatusCondition(persisted.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		require.NotNil(t, blocked)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, blocked.Reason)
	})
}
