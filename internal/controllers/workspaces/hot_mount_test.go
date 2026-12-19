package workspaces

import (
	"context"
	stderrors "errors"
	"testing"
	"time"

	clocktesting "k8s.io/utils/clock/testing"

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
	"github.com/nekomeowww/rc/internal/worktrees"
)

func TestControllerUpgradeReplacesIdleWorkspaceRuntime(t *testing.T) {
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
}

func TestHotWorktreeMountKeepsRuntimeAndActiveProcess(t *testing.T) {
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
}

func TestFailedHotMountCreatesCleanupPodWithoutPVC(t *testing.T) {
	t.Parallel()

	fixture := newRuntimeRecoveryFixture(t)
	workspace := fixture.workspace
	ctx, kubeClient := fixture.ctx, fixture.client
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
	helper.Labels = map[string]string{workspaceobj.WorkspaceManagedByLabel: workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue}
	helper.OwnerReferences = []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}}
	helper.Status.Phase = corev1.PodFailed
	require.NoError(t, kubeClient.Create(ctx, helper))

	fixture.pod.Status.Phase = corev1.PodFailed
	require.NoError(t, kubeClient.Status().Update(ctx, fixture.pod))
	result := fixture.reconcile(t)
	require.Positive(t, result.RequeueAfter)

	cleaner := new(corev1.Pod)
	require.NoError(t, kubeClient.Get(ctx, client.ObjectKey{Name: helper.Name + "-clean", Namespace: testNamespace}, cleaner))
	assert.Equal(t, "node-a", cleaner.Spec.NodeName)
	assert.Len(t, cleaner.Spec.Volumes, 2, "cleanup does not require the failed Worktree PVC")

	for _, volume := range cleaner.Spec.Volumes {
		assert.NotNil(t, volume.HostPath)
	}

	cleaner.Status.Phase = corev1.PodSucceeded
	require.NoError(t, kubeClient.Status().Update(ctx, cleaner))
	fixture.restart()
	fixture.reconcile(t)
	assert.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, client.ObjectKeyFromObject(helper), new(corev1.Pod))))
}

const testHotMountNodeName = "node-a"
const testHotMountName = "extra"

func newHotMountFixture(t *testing.T) *runtimeRecoveryFixture {
	t.Helper()

	fixture := newRuntimeRecoveryFixture(t)
	fixture.setPodReady(t, "ready-runtime")
	fixture.pod.Spec.NodeName = testHotMountNodeName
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
					Reason: testReadyReason,
				},
			},
		},
	}
	require.NoError(t, fixture.client.Create(fixture.ctx, wt))

	fixture.workspace.Generation = 3
	fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{
		{
			Name: testHotMountName,
			Path: testHotMountName,
			WorktreeRef: &workspacesv1alpha1.LocalReference{
				Name: wt.Name,
			},
		},
	}
	require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

	return fixture
}

// A node reboot can restart the runtime in place while terminating helpers.
// Remount once cleanup succeeds, even if a process is still running.
func TestHotMountRecovery(t *testing.T) {
	t.Parallel()

	t.Run("suspension waits for node cleanup before deleting the helper, cleaner and runtime in order", func(t *testing.T) {
		t.Parallel()
		f := newHotMountFixture(t)
		f.reconcile(t)
		runtimeKey := client.ObjectKeyFromObject(f.pod)
		helperKey := client.ObjectKey{Name: workspaceobj.HotMountHelperName(f.workspace, workspaceobj.HotWorktreeMount{Name: testHotMountName}), Namespace: f.workspace.Namespace}
		cleanerKey := client.ObjectKey{Name: helperKey.Name + "-clean", Namespace: helperKey.Namespace}

		helper := new(corev1.Pod)
		require.NoError(t, f.client.Get(f.ctx, helperKey, helper))
		helper.Status.Phase = corev1.PodFailed
		require.NoError(t, f.client.Status().Update(f.ctx, helper))

		f.workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		require.NoError(t, f.client.Update(f.ctx, f.workspace))

		cleaner := new(corev1.Pod)
		for range 2 {
			require.Positive(t, f.reconcile(t).RequeueAfter)
			ready := meta.FindStatusCondition(f.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
			require.NotNil(t, ready)
			require.Equal(t, reasonUnmounting, ready.Reason)
			require.NoError(t, f.client.Get(f.ctx, cleanerKey, cleaner))
			require.NoError(t, f.client.Get(f.ctx, helperKey, helper))
			require.NoError(t, f.client.Get(f.ctx, runtimeKey, new(corev1.Pod)))
		}

		cleaner.Status.Phase = corev1.PodSucceeded
		require.NoError(t, f.client.Status().Update(f.ctx, cleaner))
		f.reconcile(t)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, helperKey, helper)))
		require.NoError(t, f.client.Get(f.ctx, cleanerKey, cleaner))
		f.reconcile(t)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, cleanerKey, cleaner)))
		require.NoError(t, f.client.Get(f.ctx, runtimeKey, new(corev1.Pod)))
		f.reconcile(t)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, runtimeKey, new(corev1.Pod))))
	})

	for _, tc := range []struct {
		name   string
		phase  corev1.PodPhase
		active bool
	}{
		{name: "restores an exited mount during an active process", phase: corev1.PodSucceeded, active: true},
		{name: "backs off repeated failures until the helper becomes ready", phase: corev1.PodFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newHotMountFixture(t)
			clock := clocktesting.NewFakeClock(time.Unix(1, 0))
			f.reconciler.hotMountRetries.clk = clock

			if tc.active {
				process := &workspacesv1alpha1.WorkspaceExec{
					Name:      "remount-process",
					Namespace: f.workspace.Namespace,
					Spec: workspacesv1alpha1.WorkspaceExecSpec{
						TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: f.workspace.Name},
						Command:   []string{"tail", "-f", "/dev/null"},
					},
					Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
				}
				require.NoError(t, f.client.Create(f.ctx, process))
				require.NoError(t, f.client.Status().Update(f.ctx, process))
			}

			helperKey := client.ObjectKey{Name: workspaceobj.HotMountHelperName(f.workspace, workspaceobj.HotWorktreeMount{Name: testHotMountName}), Namespace: f.workspace.Namespace}
			cleanerKey := client.ObjectKey{Name: helperKey.Name + "-clean", Namespace: helperKey.Namespace}
			setPhase := func(key client.ObjectKey, phase corev1.PodPhase, ready corev1.ConditionStatus) {
				t.Helper()

				pod := new(corev1.Pod)
				require.NoError(t, f.client.Get(f.ctx, key, pod))
				pod.Status.Phase = phase
				pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
				require.NoError(t, f.client.Status().Update(f.ctx, pod))
			}
			observe := func(reason string) (string, time.Duration) {
				t.Helper()
				result := f.reconcile(t)
				ready := meta.FindStatusCondition(f.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
				require.NotNil(t, ready)
				require.Equal(t, reason, ready.Reason)
				assert.Equal(t, reason == "WorkspaceReady", ready.Status == metav1.ConditionTrue)

				return ready.Message, result.RequeueAfter
			}
			exit := func() {
				t.Helper()
				setPhase(helperKey, tc.phase, corev1.ConditionFalse)
				observe("HotMountCleanup")
				setPhase(cleanerKey, corev1.PodSucceeded, corev1.ConditionFalse)

				message, _ := observe("HotMountFailed")
				require.Equal(t, "Hot Worktree mount extra exited; remounting", message)
				require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, helperKey, new(corev1.Pod))))
				observe("Unmounting")
				require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, cleanerKey, new(corev1.Pod))))
			}

			observe("Mounting")
			if tc.active {
				setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)
				observe("WorkspaceReady")
			}

			exit()
			observe("Mounting")
			if !tc.active {
				exit()

				message, delay := observe("HotMountFailed")
				require.Contains(t, message, "backing off")
				require.Positive(t, delay)
				require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, helperKey, new(corev1.Pod))))
				clock.Step(delay)
				observe("Mounting")
			}

			helper := new(corev1.Pod)
			require.NoError(t, f.client.Get(f.ctx, helperKey, helper))
			require.Empty(t, helper.Status.Phase)
			require.Equal(t, string(f.pod.UID), helper.Annotations[workspaceobj.HotMountRuntimeUIDAnnotation])
			setPhase(helperKey, corev1.PodRunning, corev1.ConditionTrue)
			observe("WorkspaceReady")
			// A successful mount resets the exit counter.
			exit()
			observe("Mounting")
		})
	}
}

// ROOT CAUSE:
//
// WorkspaceReconciler.Reconcile recorded admission rejections for hot-mount
// helper Pods in r.admissionRetries, but never checked
// r.admissionRetries.pending(hotMountRetryKey) before recreating a helper.
// Any unrelated watch event (for example status update or informer resync)
// immediately retried helper Pod creation in a tight loop, ignoring backoff.
//
// Check r.admissionRetries.pending(hotMountRetryKey) before creating
// helpers and return RequeueAfter while backoff is pending.
func TestHotMountAdmissionBackoff(t *testing.T) {
	t.Parallel()

	t.Run("skips hot-mount helper pod creation while admission retry backoff is pending", func(t *testing.T) {
		t.Parallel()

		fixture := newHotMountFixture(t)
		createAttempts := 0
		wrapped := interceptor.NewClient(fixture.client, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Pod); ok {
					createAttempts++
					return apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, obj.GetName(), stderrors.New("violates PodSecurity: privileged"))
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
		require.NoError(t, fixture.client.Get(fixture.ctx, req.NamespacedName, fixture.workspace))
		ready := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		require.NotNil(t, ready)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, ready.Reason)
		assert.Contains(t, ready.Message, "Hot Worktree mount extra Pod was rejected by the API server")
		assert.Contains(t, ready.Message, "privileged")

		res2, err := fixture.reconciler.Reconcile(fixture.ctx, req)
		require.NoError(t, err)
		assert.Equal(t, 1, createAttempts, "immediate retry during backoff must not re-attempt helper Pod creation")
		assert.Positive(t, res2.RequeueAfter)
	})
}
