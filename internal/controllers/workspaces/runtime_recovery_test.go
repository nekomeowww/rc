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

package workspaces

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

// ROOT CAUSE: a terminal owned runtime is never Ready, but the original
// controller treats all non-ready Pods as still starting and keeps their UID.
// A bound execution must also become Lost without ever starting on a new UID.
func TestWorkspaceTerminalRuntimeRecovery(t *testing.T) {
	t.Parallel()

	for _, phase := range []corev1.PodPhase{corev1.PodFailed, corev1.PodSucceeded} {
		for _, active := range []bool{false, true} {
			name := string(phase) + "/idle"
			if active {
				name = string(phase) + "/active"
			}

			t.Run(name, func(t *testing.T) {
				t.Parallel()

				fixture := newRuntimeRecoveryFixture(t)
				ctx, kubeClient, workspace, pod := fixture.ctx, fixture.client, fixture.workspace, fixture.pod
				key := client.ObjectKeyFromObject(workspace)
				pod.Status.Phase = phase
				pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: workspaceobj.RuntimeContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0}}}}
				require.NoError(t, kubeClient.Status().Update(ctx, pod))

				if active {
					process := &workspacesv1alpha1.WorkspaceExec{
						Name: "bound-execution", Namespace: workspace.Namespace, UID: "exec-uid",
						Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}, Command: []string{"cat"}},
						Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
					}
					require.NoError(t, kubeClient.Create(ctx, process))
				}

				fixture.reconcile(t)

				condition := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
				require.NotNil(t, condition)

				reason := "RuntimeFailed"
				if phase == corev1.PodSucceeded {
					reason = "RuntimeCompleted"
				}

				require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, condition.Reason, "terminal runtime must leave Starting")
				require.Equal(t, metav1.ConditionFalse, condition.Status)
				require.True(t, meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded))
				require.Equal(t, reason, meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded).Reason, "Degraded carries the actual exit diagnosis")
				require.Contains(t, condition.Message, "exitCode=0")

				if active {
					fixture.restart()
					fixture.reconcile(t)
					require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "wait for bound executions before deleting")

					processRuntime := &recordingProcessRuntime{}
					execReconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Runtime: processRuntime}

					execKey := client.ObjectKey{Namespace: workspace.Namespace, Name: "bound-execution"}
					for range 2 {
						_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
						require.NoError(t, err)
					}

					execution := new(workspacesv1alpha1.WorkspaceExec)
					require.NoError(t, kubeClient.Get(ctx, execKey, execution))
					require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, execution.Status.Phase)
					require.Nil(t, execution.Status.ExitCode, "runtime exit is not the execution exit code")
					fixture.reconcile(t)
					require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(corev1.Pod))))
					fixture.reconcile(t)
					replacement := fixture.setPodReady(t, testReplacementUID)
					fixture.reconcile(t)

					_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
					require.NoError(t, err)
					require.Empty(t, processRuntime.startedRequest.ID, "Lost execution never reruns on a replacement")
					require.NotEqual(t, pod.UID, replacement.UID)
				} else {
					require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(corev1.Pod))), "delete terminal runtime after recording its exit")
					fixture.reconcile(t)
					require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "recreate compute using retained home")
				}
			})
		}
	}
}

func TestWorkspaceExecTerminalPodBecomesLost(t *testing.T) {
	t.Parallel()

	for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{workspacesv1alpha1.WorkspaceExecPhasePending, workspacesv1alpha1.WorkspaceExecPhaseStarting, workspacesv1alpha1.WorkspaceExecPhaseRunning} {
		t.Run(string(phase), func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

			pod := &corev1.Pod{Name: "dead", Namespace: testNamespace, UID: "dead-uid", Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}
			process := &workspacesv1alpha1.WorkspaceExec{
				Name: "bound", Namespace: testNamespace, UID: "process-uid", Finalizers: []string{executionFinalizer},
				Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: "unready-workspace"}},
				Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: phase, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(process, pod).WithObjects(process, pod).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
			processRuntime := &recordingProcessRuntime{}
			reconciler := &WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Runtime: processRuntime}
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
			_, err := reconciler.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, kubeClient.Get(ctx, request.NamespacedName, process))
			require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
			require.Empty(t, processRuntime.startedRequest.ID)
			require.Nil(t, process.Status.ExitCode, "runtime exit is not a known child exit")
			// An RPC that completed after the loss observation cannot resurrect it.
			workspaceobj.ApplyRuntimeState(process, &workspaceobj.ResolvedProcessTarget{}, processruntime.State{Phase: testRuntimeRunningPhase})
			require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
		})
	}
}

// runtimeRecoveryFixture drives the real controller with API status subresources.
type runtimeRecoveryFixture struct {
	ctx        context.Context
	client     client.WithWatch
	reconciler *WorkspaceReconciler
	workspace  *workspacesv1alpha1.Workspace
	pod        *corev1.Pod
}

func newRuntimeRecoveryFixture(t *testing.T) *runtimeRecoveryFixture {
	t.Helper()

	ctx := context.Background()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, repositoriesv1alpha1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	workspace := &workspacesv1alpha1.Workspace{
		Name: "recovery", Namespace: testNamespace, UID: "workspace-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning, Image: testRuntimeImage,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
		},
	}
	home := &corev1.PersistentVolumeClaim{
		Name: workspace.Name, Namespace: workspace.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: workspace.UID, Controller: new(true)}},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(workspace, &workspacesv1alpha1.WorkspaceExec{}, home, &corev1.Pod{}).
		WithObjects(workspace, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).Build()
	fixture := &runtimeRecoveryFixture{ctx: ctx, client: kubeClient, workspace: workspace}
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, RunnerImage: testRunnerImage}
	fixture.reconciler = reconciler
	key := client.ObjectKeyFromObject(workspace)
	request := reconcile.Request{NamespacedName: key}
	_, err := reconciler.Reconcile(ctx, request)
	require.NoError(t, err)

	pod := new(corev1.Pod)
	require.NoError(t, kubeClient.Get(ctx, key, pod))
	pod.UID = types.UID("original-runtime-uid")
	require.NoError(t, kubeClient.Update(ctx, pod))

	require.NoError(t, kubeClient.Get(ctx, key, workspace))

	fixture.pod = pod

	return fixture
}

// admitWriter records this Workspace as the writer of a new Ready Worktree.
func (fixture *runtimeRecoveryFixture) admitWriter(t *testing.T, name string) *repositoriesv1alpha1.Worktree {
	t.Helper()

	worktree := &repositoriesv1alpha1.Worktree{Name: name, Namespace: fixture.workspace.Namespace, UID: types.UID(name + "-uid")}
	require.NoError(t, fixture.client.Create(fixture.ctx, worktree))
	reason, message, err := fixture.reconciler.admitWorktreeMounts(fixture.ctx, fixture.workspace, []*repositoriesv1alpha1.Worktree{worktree}, map[string]holdset.Mode{name: worktrees.Write})
	require.NoError(t, err)
	require.Empty(t, reason, message)

	return worktree
}

func (fixture *runtimeRecoveryFixture) holdsWriter(t *testing.T, worktree *repositoriesv1alpha1.Worktree) bool {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(worktree), current))
	state, err := worktrees.Decode(current)
	require.NoError(t, err)

	holder, found := state.Find(worktrees.WorkspaceHolder(fixture.workspace, worktrees.Write).Key())

	return found && holder.Mode == worktrees.Write
}

// restart discards controller memory while preserving only API objects.
func (fixture *runtimeRecoveryFixture) restart() {
	fixture.reconciler = &WorkspaceReconciler{Client: fixture.client, APIReader: fixture.client, Scheme: fixture.reconciler.Scheme, RunnerImage: testRunnerImage}
}

func (fixture *runtimeRecoveryFixture) reconcile(t *testing.T) reconcile.Result {
	t.Helper()

	result, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
	require.NoError(t, err)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), fixture.workspace))

	return result
}

func (fixture *runtimeRecoveryFixture) setPodReady(t *testing.T, uid string) *corev1.Pod {
	t.Helper()

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))
	pod.UID = types.UID(uid)
	require.NoError(t, fixture.client.Update(fixture.ctx, pod))
	pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
	fixture.pod = pod

	return pod
}

func TestRuntimeRecoveryWaitsForMountCleanupAndPodDeletion(t *testing.T) {
	t.Parallel()

	const recoveryMountName = "recovery-code"

	fixture := newRuntimeRecoveryFixture(t)
	fixture.pod.Spec.NodeName = "old-node"
	fixture.pod.Finalizers = []string{"test/retain-until-unmounted"}
	require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
	fixture.pod.Status.Phase = corev1.PodFailed
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
	worktree := fixture.admitWriter(t, "old-worktree")
	helper, err := workspaceobj.HotMountHelperPod(fixture.workspace, fixture.pod, workspaceobj.HotWorktreeMount{Name: recoveryMountName, Worktree: "old-worktree", Path: recoveryMountName, ClaimName: "old-pvc"}, testRunnerImage)
	require.NoError(t, err)

	helper.OwnerReferences = []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}}
	helper.Status.Phase = corev1.PodFailed
	require.NoError(t, fixture.client.Create(fixture.ctx, helper))
	fixture.reconcile(t)

	cleaner := new(corev1.Pod)
	cleanerKey := client.ObjectKey{Namespace: helper.Namespace, Name: helper.Name + "-clean"}
	require.NoError(t, fixture.client.Get(fixture.ctx, cleanerKey, cleaner))
	require.Equal(t, "old-node", cleaner.Spec.NodeName)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), fixture.pod), "keep old runtime while failed mount cleanup is incomplete")
	require.True(t, fixture.pod.DeletionTimestamp.IsZero())
	require.True(t, fixture.holdsWriter(t, worktree))

	cleaner.Status.Phase = corev1.PodSucceeded
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, cleaner))
	// First remove the helper, then its cleanup Pod, then request runtime deletion.
	for range 3 {
		fixture.restart()
		fixture.reconcile(t)
	}

	require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), new(corev1.Pod))))
	require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, cleanerKey, new(corev1.Pod))))
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), fixture.pod))
	require.False(t, fixture.pod.DeletionTimestamp.IsZero())
	fixture.reconcile(t)
	require.True(t, fixture.holdsWriter(t, worktree), "terminating runtime still holds its writer")
	fixture.pod.Finalizers = nil
	require.NoError(t, fixture.client.Update(fixture.ctx, fixture.pod))
	fixture.restart()
	fixture.reconcile(t)
	require.False(t, fixture.holdsWriter(t, worktree), "only release after runtime and helper absence")

	replacement := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), replacement))
	require.NotEqual(t, fixture.pod.UID, replacement.UID)
}

// ROOT CAUSE:
//
// Publishing Unmounting first overwrote Ready and suppressed RuntimeMissing.
// Let the running branch record the loss before waiting for the orphan helper.
func TestAbsentRuntimeKeepsWriterUntilOrphanMountIsGone(t *testing.T) {
	t.Parallel()

	fixture := newRuntimeRecoveryFixture(t)
	fixture.setPodReady(t, "ready-runtime")
	fixture.reconcile(t)
	require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
	worktree := fixture.admitWriter(t, "orphan-worktree")
	helper := &corev1.Pod{
		Name:      "orphan-helper",
		Namespace: fixture.workspace.Namespace,
		Labels: map[string]string{
			workspaceobj.WorkspaceManagedByLabel: fixture.workspace.Name,
			workspaceobj.HotMountHelperLabel:     workspaceobj.HotMountLabelValue,
		},
		OwnerReferences: []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}},
		Finalizers:      []string{"test/hold-mount"},
		Status:          corev1.PodStatus{Phase: corev1.PodRunning},
	}
	require.NoError(t, fixture.client.Create(fixture.ctx, helper))
	require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
	fixture.reconcile(t)
	ready := meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
	require.NotNil(t, ready)
	require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, ready.Reason)
	fixture.reconcile(t)
	require.True(t, fixture.holdsWriter(t, worktree))
	require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))), "do not create a runtime with stale mounts")
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), helper))
	helper.Finalizers = nil
	require.NoError(t, fixture.client.Update(fixture.ctx, helper))
	fixture.reconcile(t)
	require.False(t, fixture.holdsWriter(t, worktree))
}

func TestTerminalRuntimeRecoveryPrecedesUnavailableDependencies(t *testing.T) {
	t.Parallel()

	const missingMount = "missing"

	fixture := newRuntimeRecoveryFixture(t)
	fixture.pod.Status.Phase = corev1.PodSucceeded
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
	fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: missingMount, Path: missingMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "missing-worktree"}}}
	require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
	fixture.reconcile(t)
	require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
	require.Equal(t, "RuntimeCompleted", meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded).Reason)
	require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
	fixture.reconcile(t)
	require.Equal(t, "WorktreeNotFound", meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
}

// podListLagClient simulates an informer that has not observed helper Pods yet.
type podListLagClient struct{ client.Client }

func (cached *podListLagClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if pods, ok := list.(*corev1.PodList); ok {
		pods.Items = nil
		return nil
	}

	return cached.Client.List(ctx, list, opts...)
}

func TestRuntimeReplacementReadsMountAbsenceFromAPI(t *testing.T) {
	t.Parallel()

	fixture := newRuntimeRecoveryFixture(t)
	helper := &corev1.Pod{
		Name: "lagging-helper", Namespace: fixture.workspace.Namespace,
		Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
		OwnerReferences: []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}},
		Finalizers:      []string{"test/mounted"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	require.NoError(t, fixture.client.Create(fixture.ctx, helper))
	require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
	fixture.reconciler.APIReader = fixture.client
	fixture.reconciler.Client = &podListLagClient{Client: fixture.client}
	fixture.reconcile(t)
	require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))), "cache absence cannot admit a runtime over an old mount")
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), helper))
	require.False(t, helper.DeletionTimestamp.IsZero(), "cleanup uses the API reader's helper observation")
}

func TestQueuedExecutionDoesNotBlockTerminalRuntimeReplacement(t *testing.T) {
	t.Parallel()

	fixture := newRuntimeRecoveryFixture(t)
	queued := &workspacesv1alpha1.WorkspaceExec{
		Name: "unbound", Namespace: fixture.workspace.Namespace,
		Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name}},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhasePending},
	}
	require.NoError(t, fixture.client.Create(fixture.ctx, queued))
	fixture.pod.Status.Phase = corev1.PodFailed
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
	fixture.reconcile(t)
	require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(queued), queued))
	require.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, queued.Status.Phase)
}

// ROOT CAUSE:
// A controller can stop between recording a terminal exit and deleting its Pod.
// Re-observing API objects must finish recovery without a persistent retry policy.
func TestTerminalRecoveryResumesAfterFailedWrite(t *testing.T) {
	t.Parallel()

	for _, stage := range []string{"status", "delete"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()

			fixture := newRuntimeRecoveryFixture(t)
			fixture.pod.Status.Phase = corev1.PodFailed
			require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))

			interrupted := errors.New("controller interrupted")

			faults := interceptor.Funcs{}
			if stage == "status" {
				faults.SubResourceUpdate = func(context.Context, client.Client, string, client.Object, ...client.SubResourceUpdateOption) error {
					return interrupted
				}
			} else {
				faults.Delete = func(ctx context.Context, c client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
					current := new(workspacesv1alpha1.Workspace)
					require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(fixture.workspace), current))
					require.Equal(t, "RuntimeFailed", meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded).Reason, "persist exit before requesting deletion")

					return interrupted
				}
			}

			fixture.reconciler.Client = interceptor.NewClient(fixture.client, faults)
			_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
			require.ErrorIs(t, err, interrupted)
			require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod)), "failed write cannot bypass ordering")

			fixture.restart()
			fixture.reconcile(t)
			require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
			fixture.restart()
			fixture.reconcile(t)
			fixture.setPodReady(t, "recovered-runtime")
			fixture.reconcile(t)
			require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
			require.True(t, meta.IsStatusConditionFalse(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDegraded))
		})
	}
}

func (fixture *runtimeRecoveryFixture) replacePodBeforeDelete(t *testing.T) {
	t.Helper()

	fixture.reconciler.Client = interceptor.NewClient(fixture.client, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			options := (&client.DeleteOptions{}).ApplyOptions(opts)
			require.NotNil(t, options.Preconditions)
			require.NotNil(t, options.Preconditions.UID)
			require.Equal(t, fixture.pod.UID, *options.Preconditions.UID)
			require.NoError(t, c.Delete(ctx, obj))

			replacement := fixture.pod.DeepCopy()
			replacement.ResourceVersion, replacement.UID = "", "concurrent-replacement"
			replacement.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}
			require.NoError(t, c.Create(ctx, replacement))
			// NOTICE:
			// Simulate API server UID fencing after replacement between read and delete.
			// The fake client only checks ResourceVersion preconditions.
			// Source: controller-runtime v0.25.3, pkg/client/fake/client.go:722.
			// Remove this emulation when fake Delete enforces UID preconditions.
			return apierrors.NewConflict(corev1.Resource("pods"), obj.GetName(), errors.New("UID precondition failed"))
		},
	})
}

// ROOT CAUSE:
//
// Suspension, finalization, replacement and writer loss checked one Pod
// but issued a name-only DELETE. Reusing that name before the API handled
// DELETE could destroy the new runtime. A UID conflict must end this pass
// before publishing the old Pod's deletion or releasing its reservations.
func TestRuntimePodDelete(t *testing.T) {
	t.Parallel()

	const (
		loseWriter  = "lose writer"
		mountedTree = "mounted-tree"
	)

	for _, action := range []string{"suspend", "finalize", "replace", loseWriter} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()

			fixture := newRuntimeRecoveryFixture(t)
			ctx, c, ws, pod := fixture.ctx, fixture.client, fixture.workspace, fixture.pod
			key := client.ObjectKeyFromObject(ws)

			fixture.replacePodBeforeDelete(t)

			switch action {
			case "suspend":
				ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
				require.NoError(t, c.Update(ctx, ws))
			case "finalize":
				require.NoError(t, c.Delete(ctx, ws))
			case "replace":
				pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] = "obsolete"
				require.NoError(t, c.Update(ctx, pod))
			case loseWriter:
				pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] = "obsolete"
				pod.Annotations[workspaceobj.WorkspaceWriteWorktreesAnnotation] = `["mounted-tree"]`
				tree := &repositoriesv1alpha1.Worktree{
					Name:      mountedTree,
					Namespace: ws.Namespace,
				}
				tree.Status.VolumeClaimName = "mounted-volume"
				require.NoError(t, c.Create(ctx, tree))
				lease := &coordinationv1.Lease{
					Name:      worktrees.LegacyWriteLeaseName(tree),
					Namespace: ws.Namespace,
				}
				lease.Spec.HolderIdentity = new("other-writer")
				require.NoError(t, c.Create(ctx, lease))

				pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
					Name:                  mountedTree,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: tree.Status.VolumeClaimName},
				})
				require.NoError(t, c.Update(ctx, pod))
			}

			_, err := fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
			require.True(t, apierrors.IsConflict(err), "expected a UID conflict, got %v", err)

			current := new(corev1.Pod)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pod), current))
			require.Equal(t, types.UID("concurrent-replacement"), current.UID)

			observed := new(workspacesv1alpha1.Workspace)
			require.NoError(t, c.Get(ctx, key, observed))
			require.Contains(t, observed.Finalizers, workspaceFinalizer)
			require.Equal(t, ws.Status, observed.Status)
		})
	}
}

func TestTerminalRecoveryDeleteFencesReplacementUID(t *testing.T) {
	t.Parallel()

	fixture := newRuntimeRecoveryFixture(t)
	fixture.pod.Status.Phase = corev1.PodFailed
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
	fixture.replacePodBeforeDelete(t)
	_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
	require.True(t, apierrors.IsConflict(err))
	fixture.restart()
	fixture.reconcile(t)

	replacement := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), replacement))
	require.Equal(t, types.UID("concurrent-replacement"), replacement.UID)
	require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
}

func TestWorkspaceExecDoesNotStartWhenClaimedRuntimeTerminates(t *testing.T) {
	t.Parallel()

	fixture := newRuntimeRecoveryFixture(t)
	fixture.setPodReady(t, "claimed-runtime")
	fixture.reconcile(t)
	process := &workspacesv1alpha1.WorkspaceExec{
		Name: "claim-race", Namespace: fixture.workspace.Namespace, UID: "exec-uid", Finalizers: []string{executionFinalizer},
		Spec: workspacesv1alpha1.WorkspaceExecSpec{
			TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: fixture.workspace.Name},
			Command:   []string{"cat"},
		},
	}
	require.NoError(t, fixture.client.Create(fixture.ctx, process))
	claimClient := interceptor.NewClient(fixture.client, interceptor.Funcs{
		SubResourcePatch: func(ctx context.Context, c client.Client, subresource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			err := c.SubResource(subresource).Patch(ctx, obj, patch, opts...)
			if err != nil {
				return err
			}

			if execution, ok := obj.(*workspacesv1alpha1.WorkspaceExec); ok && execution.Status.Phase == workspacesv1alpha1.WorkspaceExecPhaseStarting {
				currentPod := new(corev1.Pod)

				err := c.Get(ctx, client.ObjectKeyFromObject(fixture.pod), currentPod)
				if err != nil {
					return err
				}

				currentPod.Status.Phase = corev1.PodSucceeded

				return c.Status().Update(ctx, currentPod)
			}

			return nil
		},
	})
	processRuntime := &recordingProcessRuntime{}
	reconciler := &WorkspaceExecReconciler{Client: claimClient, APIReader: fixture.client, Scheme: fixture.reconciler.Scheme, Runtime: processRuntime}
	_, err := reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)})
	require.NoError(t, err)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(process), process))
	require.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseLost, process.Status.Phase)
	require.Empty(t, processRuntime.startedRequest.ID, "detect terminal UID after claiming and before starting")
}

// ROOT CAUSE:
//
// Finalization trusted the cached execution list and could start deleting
// the runtime before an active execution had received its stop request.
// Check the live target index before taking down helpers or the runtime.
func TestWorkspaceFinalization(t *testing.T) {
	t.Parallel()
	t.Run("an uncached execution must stop before the runtime", func(t *testing.T) {
		t.Parallel()
		f := newRuntimeRecoveryFixture(t)
		exec := &workspacesv1alpha1.WorkspaceExec{
			Name:      "running",
			Namespace: f.workspace.Namespace,
			Spec:      workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: f.workspace.Name}},
			Status:    workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		require.NoError(t, f.client.Create(f.ctx, exec))
		require.NoError(t, f.client.Delete(f.ctx, f.workspace))
		f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, objects client.ObjectList, opts ...client.ListOption) error {
				if _, ok := objects.(*workspacesv1alpha1.WorkspaceExecList); ok {
					return nil
				}

				return c.List(ctx, objects, opts...)
			},
		})
		result := f.reconcile(t)
		require.Positive(t, result.RequeueAfter)
		require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(exec), exec))
		require.Equal(t, workspacesv1alpha1.WorkspaceExecDesiredStateStopped, exec.Spec.DesiredState)
		require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(f.pod), f.pod))
		require.True(t, f.pod.DeletionTimestamp.IsZero())
	})
}

// ROOT CAUSE:
//
// Teardown verified ownership during the live list but deleted running helpers
// and orphan cleaners by name. A replacement could be removed between the two
// requests. Fence deletion to the observed Pod and retry on conflict.
func TestHotMountTeardown(t *testing.T) {
	t.Parallel()

	for _, label := range []string{workspaceobj.HotMountHelperLabel, workspacemodel.HotMountCleanupLabel} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			f := newRuntimeRecoveryFixture(t)
			worktree := f.admitWriter(t, "previous-writer")
			f.pod.Status.Phase = corev1.PodFailed
			require.NoError(t, f.client.Status().Update(f.ctx, f.pod))
			f.workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: testMissingName}}
			require.NoError(t, f.client.Update(f.ctx, f.workspace))
			helper := &corev1.Pod{
				Name:            "old-mount",
				Namespace:       f.workspace.Namespace,
				UID:             "old-helper",
				Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: f.workspace.Name, label: workspaceobj.HotMountLabelValue},
				OwnerReferences: []metav1.OwnerReference{{UID: f.workspace.UID, Controller: new(true)}},
			}
			require.NoError(t, f.client.Create(f.ctx, helper))
			f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					require.Equal(t, helper.Name, obj.GetName())
					require.NoError(t, c.Delete(ctx, obj))

					replacement := helper.DeepCopy()
					replacement.UID = testReplacementUID
					replacement.ResourceVersion = ""
					replacement.OwnerReferences = nil
					require.NoError(t, c.Create(ctx, replacement))
					require.NoError(t, c.Update(ctx, replacement))
					// The fake client checks resourceVersion but not UID preconditions.
					return c.Delete(ctx, obj, opts...)
				},
			})
			_, err := f.reconciler.Reconcile(f.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)})
			require.True(t, apierrors.IsConflict(err), "replacement must interrupt deletion: %v", err)
			f.restart()
			result := f.reconcile(t)
			require.Positive(t, result.RequeueAfter)
			require.True(t, f.holdsWriter(t, worktree))
			require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(helper), helper))
			require.Equal(t, types.UID(testReplacementUID), helper.UID)
			require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(f.pod), f.pod))
		})
	}
}

func TestWorkspaceFinalizerRetry(t *testing.T) {
	t.Parallel()

	const worktreeStage = "worktree"

	for _, stage := range []string{worktreeStage, "repository"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			f := newRuntimeRecoveryFixture(t)
			tree := f.admitWriter(t, "former-mount")
			require.NoError(t, f.client.Delete(f.ctx, f.pod))
			require.NoError(t, f.client.Delete(f.ctx, f.workspace))
			f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
				Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
					if _, ok := obj.(*repositoriesv1alpha1.Worktree); ok && stage == worktreeStage {
						return context.DeadlineExceeded
					}

					return c.Patch(ctx, obj, p, opts...)
				},
			})
			f.reconciler.APIReader = interceptor.NewClient(f.client, interceptor.Funcs{
				List: func(ctx context.Context, c client.WithWatch, obj client.ObjectList, opts ...client.ListOption) error {
					if _, ok := obj.(*repositoriesv1alpha1.RepositoryList); ok && stage == "repository" {
						return context.DeadlineExceeded
					}

					return c.List(ctx, obj, opts...)
				},
			})
			req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)}
			_, err := f.reconciler.Reconcile(f.ctx, req)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NoError(t, f.client.Get(f.ctx, req.NamespacedName, f.workspace))
			require.Contains(t, f.workspace.Finalizers, workspaceFinalizer)
			require.Equal(t, stage == worktreeStage, f.holdsWriter(t, tree))
			f.restart()
			_, err = f.reconciler.Reconcile(f.ctx, req)
			require.NoError(t, err)
			require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, req.NamespacedName, f.workspace)))
			require.False(t, f.holdsWriter(t, tree))
		})
	}
}
