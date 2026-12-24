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

package workspacectrl

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/worktrees"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

func TestRuntimeRecovery(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE: a terminal owned runtime is never Ready, but the original
	// controller treats all non-ready Pods as still starting and keeps their UID.
	// A bound execution must also become Lost without ever starting on a new UID.
	t.Run("recovers a terminal runtime", func(t *testing.T) {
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
					ctx, kubeClient, wsObj, pod := fixture.ctx, fixture.client, fixture.workspace, fixture.pod
					key := client.ObjectKeyFromObject(wsObj)
					pod.Status.Phase = phase
					pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: workspaceobj.RuntimeContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0}}}}
					require.NoError(t, kubeClient.Status().Update(ctx, pod))

					if active {
						process := &workspacesv1alpha1.WorkspaceExec{
							Name: "bound-execution", Namespace: wsObj.Namespace, UID: "exec-uid",
							Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: wsObj.Name}, Command: []string{"cat"}},
							Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning, RuntimePodName: pod.Name, RuntimePodUID: string(pod.UID)},
						}
						require.NoError(t, kubeClient.Create(ctx, process))
					}

					fixture.reconcile(t)

					condition := meta.FindStatusCondition(wsObj.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
					require.NotNil(t, condition)

					require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, condition.Reason, "terminal runtime must leave Starting")
					require.Equal(t, metav1.ConditionFalse, condition.Status)
					runtimeReady := meta.FindStatusCondition(wsObj.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady)
					require.NotNil(t, runtimeReady)
					require.Equal(t, metav1.ConditionFalse, runtimeReady.Status)
					require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, runtimeReady.Reason)
					require.Contains(t, runtimeReady.Message, "phase="+string(phase), "RuntimeReady carries the actual exit diagnosis")
					require.Contains(t, condition.Message, "exitCode=0")

					if active {
						fixture.restart()
						fixture.reconcile(t)
						require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "wait for bound executions before deleting")

						processRuntime := &recordingProcessRuntime{}
						execReconciler := &execctrl.WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Runtime: processRuntime}

						execKey := client.ObjectKey{Namespace: wsObj.Namespace, Name: "bound-execution"}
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
						replacement := fixture.setPodReady(t, "replacement")
						fixture.reconcile(t)

						_, err := execReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: execKey})
						require.NoError(t, err)
						require.Empty(t, processRuntime.startedRequest.ID, "Lost execution never reruns on a replacement")
						require.NotEqual(t, pod.UID, replacement.UID)
					} else {
						require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "record the exit before deleting the runtime")
						// The status write starts the next pass, which deletes the
						// runtime whose exit is now recorded.
						fixture.reconcile(t)
						require.True(t, apierrors.IsNotFound(kubeClient.Get(ctx, key, new(corev1.Pod))), "delete terminal runtime after recording its exit")
						fixture.reconcile(t)
						require.NoError(t, kubeClient.Get(ctx, key, new(corev1.Pod)), "recreate compute using retained home")
					}
				})
			}
		}
	})

	t.Run("waits for mount cleanup and Pod deletion", func(t *testing.T) {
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
	})

	t.Run("keeps the writer of an absent runtime until its orphan mount is gone", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		worktree := fixture.admitWriter(t, "orphan-worktree")
		helper := &corev1.Pod{
			Name: "orphan-helper", Namespace: fixture.workspace.Namespace,
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
			OwnerReferences: []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}},
			Finalizers:      []string{"test/hold-mount"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
		require.NoError(t, fixture.client.Create(fixture.ctx, helper))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.reconcile(t)
		require.True(t, fixture.holdsWriter(t, worktree))
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))), "do not create a runtime with stale mounts")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), helper))
		helper.Finalizers = nil
		require.NoError(t, fixture.client.Update(fixture.ctx, helper))
		fixture.reconcile(t)
		require.False(t, fixture.holdsWriter(t, worktree))
	})

	t.Run("runs before unavailable dependencies are reported", func(t *testing.T) {
		t.Parallel()

		const missingMount = "missing"

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Status.Phase = corev1.PodSucceeded
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
		fixture.workspace.Spec.Mounts = []workspacesv1alpha1.WorkspaceMount{{Name: missingMount, Path: missingMount, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: "missing-worktree"}}}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		fixture.reconcile(t)
		require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
		require.Contains(t, meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Message, "phase=Succeeded")
		fixture.reconcile(t)
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
		fixture.reconcile(t)
		require.Equal(t, "WorktreeNotFound", meta.FindStatusCondition(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady).Reason)
	})

	t.Run("reads mount absence from the API", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		helper := &corev1.Pod{
			Name: "lagging-helper", Namespace: fixture.workspace.Namespace,
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
			OwnerReferences: []metav1.OwnerReference{{UID: fixture.workspace.UID, Controller: new(true)}},
			Finalizers:      []string{"test/mounted"}, Status: corev1.PodStatus{Phase: corev1.PodRunning}}
		require.NoError(t, fixture.client.Create(fixture.ctx, helper))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))
		fixture.reconciler = withClients(fixture.reconciler, &podListLagClient{Client: fixture.client}, fixture.client)
		fixture.reconcile(t)
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))), "cache absence cannot admit a runtime over an old mount")
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(helper), helper))
		require.False(t, helper.DeletionTimestamp.IsZero(), "cleanup uses the API reader's helper observation")
	})

	t.Run("is not blocked by a queued execution", func(t *testing.T) {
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
		fixture.reconcile(t)
		require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(queued), queued))
		require.Equal(t, workspacesv1alpha1.WorkspaceExecPhasePending, queued.Status.Phase)
	})

	// ROOT CAUSE:
	// A controller can stop between recording a terminal exit and deleting its Pod.
	// Re-observing API objects must finish recovery without a persistent retry policy.
	t.Run("resumes after a failed write", func(t *testing.T) {
		t.Parallel()

		for _, stage := range []string{stageStatus, "delete"} {
			t.Run(stage, func(t *testing.T) {
				t.Parallel()

				fixture := newRuntimeRecoveryFixture(t)
				fixture.pod.Status.Phase = corev1.PodFailed
				require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))

				interrupted := errors.New("controller interrupted")

				faults := interceptor.Funcs{}
				if stage == stageStatus {
					faults.SubResourcePatch = func(context.Context, client.Client, string, client.Object, client.Patch, ...client.SubResourcePatchOption) error {
						return interrupted
					}
				} else {
					faults.Delete = func(ctx context.Context, c client.WithWatch, _ client.Object, _ ...client.DeleteOption) error {
						current := new(workspacesv1alpha1.Workspace)
						require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(fixture.workspace), current))
						require.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Reason, "persist exit before requesting deletion")

						return interrupted
					}
				}

				if stage == "delete" {
					// The first pass records the exit; the delete comes in the
					// pass its status write starts.
					fixture.reconcile(t)
				}

				fixture.reconciler = withClients(fixture.reconciler, interceptor.NewClient(fixture.client, faults), fixture.reconciler.APIReader)
				_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
				require.ErrorIs(t, err, interrupted)
				require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod)), "failed write cannot bypass ordering")

				fixture.restart()
				fixture.reconcile(t)

				if stage == stageStatus {
					fixture.reconcile(t)
				}

				require.True(t, apierrors.IsNotFound(fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), new(corev1.Pod))))
				fixture.restart()
				fixture.reconcile(t)
				fixture.setPodReady(t, "recovered-runtime")
				fixture.reconcile(t)
				require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
				require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionRuntimeReady))
			})
		}
	})

	// ROOT CAUSE:
	//
	// Suspension, finalization, replacement and writer loss checked one Pod
	// but issued a name-only DELETE. Reusing that name before the API handled
	// DELETE could destroy the new runtime. A UID conflict must end this pass
	// before publishing the old Pod's deletion or releasing its reservations.
	t.Run("deletes the runtime Pod", func(t *testing.T) {
		t.Parallel()

		const (
			loseWriter  = "lose writer"
			mountedTree = "mounted-tree"
		)

		for _, action := range []string{actionSuspend, "finalize", "replace", loseWriter} {
			t.Run(action, func(t *testing.T) {
				t.Parallel()

				fixture := newRuntimeRecoveryFixture(t)
				ctx, c, ws, pod := fixture.ctx, fixture.client, fixture.workspace, fixture.pod
				key := client.ObjectKeyFromObject(ws)

				fixture.replacePodBeforeDelete(t)

				switch action {
				case actionSuspend:
					ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
					require.NoError(t, c.Update(ctx, ws))
				case "finalize":
					require.NoError(t, c.Delete(ctx, ws))
				case "replace":
					pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation] = "obsolete"
					require.NoError(t, c.Update(ctx, pod))
				case loseWriter:
					tree := &repositoriesv1alpha1.Worktree{
						Name:      mountedTree,
						Namespace: ws.Namespace,
						UID:       "mounted-tree-uid",
					}
					tree.Status.VolumeClaimName = "mounted-volume"
					require.NoError(t, c.Create(ctx, tree))

					other := &workspacesv1alpha1.Workspace{
						Name:      "other-writer",
						Namespace: ws.Namespace,
						UID:       "other-writer-uid",
					}
					require.NoError(t, c.Create(ctx, other))

					access := worktrees.MountAccess{Client: fixture.reconciler.Client, Reader: fixture.reconciler.APIReader}
					res, admitErr := access.Admit(ctx, tree, other, worktrees.WorkspaceHolder(other, worktrees.Write))
					require.NoError(t, admitErr)
					require.True(t, res.Admitted)

					pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
						Name:                  mountedTree,
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: tree.Status.VolumeClaimName},
					})
					require.NoError(t, c.Update(ctx, pod))
				}

				var err error
				if action == loseWriter {
					fixture.reconciler.ensureCollaborators()

					resolved := &workspaceobj.ResolvedWorkspace{
						WriteClaims: []workspaceobj.WorkspaceWriteClaim{{Worktree: mountedTree}},
					}
					err = (&workspace.Workspace{Raw: ws, Plan: resolved, Pod: pod}).EnforceRunningWriteClaims(ctx, fixture.reconciler.kube().Client(), fixture.reconciler.kube().LiveReader(), pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation], fixture.reconciler.hotMounter)
				} else {
					_, err = fixture.reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				}

				require.True(t, apierrors.IsConflict(err), "expected a UID conflict, got %v", err)

				current := new(corev1.Pod)
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pod), current))
				require.Equal(t, types.UID("concurrent-replacement"), current.UID)

				observed := new(workspacesv1alpha1.Workspace)
				require.NoError(t, c.Get(ctx, key, observed))
				require.Contains(t, observed.Finalizers, workspaceFinalizer)

				want := ws.Status.DeepCopy()
				if action == actionSuspend {
					// Suspended reports Stopping from the requested state alone,
					// before the pass deletes anything; nothing else may move.
					for _, status := range []*workspacesv1alpha1.WorkspaceStatus{want, &observed.Status} {
						meta.RemoveStatusCondition(&status.Conditions, workspacesv1alpha1.WorkspaceConditionSuspended)
						meta.RemoveStatusCondition(&status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
					}
				}

				require.Equal(t, *want, observed.Status)
			})
		}
	})

	t.Run("fences the replacement UID on delete", func(t *testing.T) {
		t.Parallel()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.pod.Status.Phase = corev1.PodFailed
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.pod))
		// The first pass records the terminal diagnosis; the next deletes.
		fixture.reconcile(t)
		fixture.replacePodBeforeDelete(t)
		_, err := fixture.reconciler.Reconcile(fixture.ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(fixture.workspace)})
		require.True(t, apierrors.IsConflict(err))
		fixture.restart()
		fixture.reconcile(t)

		replacement := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.pod), replacement))
		require.Equal(t, types.UID("concurrent-replacement"), replacement.UID)
		require.True(t, meta.IsStatusConditionTrue(fixture.workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady))
	})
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
	scheme := newTestScheme(t)

	ws := &workspacesv1alpha1.Workspace{
		Name: "recovery", Namespace: testNamespace, UID: "workspace-uid",
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning, Image: testRuntimeImage,
			Storage: &workspacesv1alpha1.PersistentStorageSpec{StorageClassName: testStorageClass, Size: resource.MustParse("1Gi")},
		},
	}
	home := &corev1.PersistentVolumeClaim{
		Name: ws.Name, Namespace: ws.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: ws.UID, Controller: new(true)}},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(ws, &workspacesv1alpha1.WorkspaceExec{}, home, &corev1.Pod{}).
		WithObjects(ws, home).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
	fixture := &runtimeRecoveryFixture{ctx: ctx, client: kubeClient, workspace: ws}
	reconciler := &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Config: newTestManagerConfigStore(t)}
	fixture.reconciler = reconciler
	key := client.ObjectKeyFromObject(ws)
	request := reconcile.Request{NamespacedName: key}
	_, err := reconciler.Reconcile(ctx, request)
	require.NoError(t, err)

	pod := new(corev1.Pod)
	require.NoError(t, kubeClient.Get(ctx, key, pod))
	pod.UID = types.UID("original-runtime-uid")
	require.NoError(t, kubeClient.Update(ctx, pod))

	require.NoError(t, kubeClient.Get(ctx, key, ws))
	require.NoError(t, kubeClient.Get(ctx, key, pod))

	fixture.pod = pod

	return fixture
}

// admitWriter records this Workspace as the writer of a new Ready Worktree.
func (fixture *runtimeRecoveryFixture) admitWriter(t *testing.T, name string) *repositoriesv1alpha1.Worktree {
	t.Helper()

	worktree := &repositoriesv1alpha1.Worktree{Name: name, Namespace: fixture.workspace.Namespace, UID: types.UID(name + "-uid")}
	require.NoError(t, fixture.client.Create(fixture.ctx, worktree))
	err := workspace.AdmitWorktreeMounts(fixture.ctx, fixture.reconciler.kube().Client(), fixture.reconciler.kube().LiveReader(), fixture.workspace, []*repositoriesv1alpha1.Worktree{worktree}, map[string]holdset.Mode{name: worktrees.Write})
	require.NoError(t, err)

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
	fixture.reconciler = &WorkspaceReconciler{Client: fixture.client, APIReader: fixture.client, Scheme: fixture.reconciler.Scheme, Config: fixture.reconciler.Config}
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

// podListLagClient simulates an informer that has not observed helper Pods yet.
type podListLagClient struct{ client.Client }

func (cached *podListLagClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if pods, ok := list.(*corev1.PodList); ok {
		pods.Items = nil
		return nil
	}

	return cached.Client.List(ctx, list, opts...)
}

func (fixture *runtimeRecoveryFixture) replacePodBeforeDelete(t *testing.T) {
	t.Helper()

	fixture.reconciler = withClients(fixture.reconciler, interceptor.NewClient(fixture.client, interceptor.Funcs{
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
	}), fixture.reconciler.APIReader)
}
