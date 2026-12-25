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
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	warmpoolctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/warmpool"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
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
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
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
			Labels:          map[string]string{archiveobj.WorkspaceManagedByLabel: fixture.workspace.Name, workspaceobj.HotMountHelperLabel: workspaceobj.HotMountLabelValue},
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

					access := worktreeobj.MountAccess{Client: fixture.reconciler.Client, Reader: fixture.reconciler.APIReader}
					res, admitErr := access.Admit(ctx, tree, other, worktreeobj.WorkspaceHolder(other, worktreeobj.Write))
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

// admitWriter records this Workspace as the writer of a new Ready Worktree.
func (fixture *runtimeRecoveryFixture) admitWriter(t *testing.T, name string) *repositoriesv1alpha1.Worktree {
	t.Helper()

	worktree := &repositoriesv1alpha1.Worktree{Name: name, Namespace: fixture.workspace.Namespace, UID: types.UID(name + "-uid")}
	require.NoError(t, fixture.client.Create(fixture.ctx, worktree))
	err := workspace.AdmitWorktreeMounts(fixture.ctx, fixture.reconciler.kube().Client(), fixture.reconciler.kube().LiveReader(), fixture.workspace, []*repositoriesv1alpha1.Worktree{worktree}, map[string]holdset.Mode{name: worktreeobj.Write})
	require.NoError(t, err)

	return worktree
}

func (fixture *runtimeRecoveryFixture) holdsWriter(t *testing.T, worktree *repositoriesv1alpha1.Worktree) bool {
	t.Helper()

	current := new(repositoriesv1alpha1.Worktree)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(worktree), current))
	state, err := worktreeobj.Decode(current)
	require.NoError(t, err)

	holder, found := state.Find(worktreeobj.WorkspaceHolder(fixture.workspace, worktreeobj.Write).Key())

	return found && holder.Mode == worktreeobj.Write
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

type warmClaimFixture struct {
	kube     client.WithWatch
	config   *managerconfig.Store
	pool     *workspacesv1alpha1.WorkspaceWarmPool
	ws       *workspacesv1alpha1.Workspace
	resolved *workspaceobj.ResolvedWorkspace
	pods     []corev1.Pod
}

func (f warmClaimFixture) reconciler(writer client.Client) *WorkspaceReconciler {
	return &WorkspaceReconciler{
		Client:    writer,
		APIReader: f.kube,
		Scheme:    f.kube.Scheme(),
		Config:    f.config,
	}
}

func newWarmClaimFixture(t *testing.T, replicas int32) warmClaimFixture {
	t.Helper()
	check := require.New(t)
	store := newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.Runtime.RCKubeImage = testRCKubeImage
	})
	pool := &workspacesv1alpha1.WorkspaceWarmPool{
		Name:      "warm",
		Namespace: testNamespace,
		UID:       "pool-uid",
		Spec: workspacesv1alpha1.WorkspaceWarmPoolSpec{
			Replicas: replicas,
			Image:    testRunnerImage,
			Storage:  workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
		},
	}
	ws := &workspacesv1alpha1.Workspace{
		Name:       "warm-client",
		Namespace:  testNamespace,
		UID:        "first-uid",
		Finalizers: []string{workspaceFinalizer},
		Spec: workspacesv1alpha1.WorkspaceSpec{
			Image:       testRunnerImage,
			WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: pool.Name},
			Storage:     pool.Spec.Storage.DeepCopy(),
		},
	}
	kube := k8stest.NewFakeClientBuilder(t, pool, ws).
		WithStatusSubresource(pool).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		Build()
	poolController := warmpoolctrl.WorkspaceWarmPoolReconciler{
		Client:    kube,
		APIReader: kube,
		Scheme:    kube.Scheme(),
		Config:    store,
	}
	_, err := poolController.Reconcile(t.Context(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(pool)})
	check.NoError(err)

	pods := new(corev1.PodList)
	check.NoError(kube.List(t.Context(), pods, client.InNamespace(testNamespace)))
	check.Len(pods.Items, int(replicas))

	for i := range pods.Items {
		pod := &pods.Items[i]
		pod.Status.Phase = corev1.PodRunning
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
		check.NoError(kube.Status().Update(t.Context(), pod))
	}

	platform, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	check.NoError(err)

	f := warmClaimFixture{
		kube:   kube,
		config: store,
		ws:     ws,
		pool:   pool,
		pods:   pods.Items,
	}
	f.resolved = plannedWarmWorkspace(t, ws, platform, testRunnerImage, resolveTestWorkspaceConfig(t, f.reconciler(kube), t.Context(), ws))

	return f
}

func tryClaimWarmPool(
	t *testing.T,
	ctx context.Context,
	r *WorkspaceReconciler,
	ws *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) (bool, error) {
	t.Helper()

	claim, err := (&workspace.Workspace{Raw: ws, Plan: resolved}).TryClaimWarmPoolPod(ctx, clientWarmPoolAccess{ctx: ctx, r: r, owner: ws})
	if err != nil || claim == nil {
		return false, err
	}

	// Stands in for the status write at the end of the pass, which publishes
	// what the ClaimWarmPod phase recorded.
	before := ws.DeepCopy()
	ws.Status.PodName = claim.PodName
	ws.Status.HomeVolumeClaimName = claim.HomeClaimName

	if ws.Status.RuntimeImage == "" {
		ws.Status.RuntimeImage = resolved.Image
	}

	err = r.Client.Status().Patch(ctx, ws, client.MergeFrom(before))
	if err != nil {
		return false, err
	}

	return true, nil
}

// clientWarmPoolAccess backs a direct claim call with the reconciler's
// clients. It adopts like reconcilex.Pass.Adopt, without the expectation.
type clientWarmPoolAccess struct {
	ctx   context.Context
	r     *WorkspaceReconciler
	owner *workspacesv1alpha1.Workspace
}

func (a clientWarmPoolAccess) ListPods(opts ...client.ListOption) ([]corev1.Pod, error) {
	list := new(corev1.PodList)

	err := a.r.List(a.ctx, list, opts...)
	if err != nil {
		return nil, err
	}

	return list.Items, nil
}

func (a clientWarmPoolAccess) GetClaimLive(key client.ObjectKey) (*corev1.PersistentVolumeClaim, error) {
	claim := new(corev1.PersistentVolumeClaim)

	err := a.r.APIReader.Get(a.ctx, key, claim)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}

	return claim, err
}

func (a clientWarmPoolAccess) AdoptPod(pod *corev1.Pod, mutate func(*corev1.Pod)) error {
	return a.adopt(pod, func() { mutate(pod) })
}

func (a clientWarmPoolAccess) AdoptClaim(claim *corev1.PersistentVolumeClaim, mutate func(*corev1.PersistentVolumeClaim)) error {
	return a.adopt(claim, func() { mutate(claim) })
}

func (a clientWarmPoolAccess) adopt(child client.Object, mutate func()) error {
	child.SetOwnerReferences(nil)

	err := controllerutil.SetControllerReference(a.owner, child, a.r.Scheme)
	if err != nil {
		return err
	}

	mutate()

	return a.r.Update(a.ctx, child)
}

func TestWarmPoolClaim(t *testing.T) {
	t.Parallel()

	t.Run("falls back without a matching Pod", func(t *testing.T) {
		t.Parallel()

		t.Run("empty pool provisions a new home", func(t *testing.T) {
			t.Parallel()
			f := newWarmClaimFixture(t, 0)
			ctx := t.Context()
			check := require.New(t)
			key := client.ObjectKeyFromObject(f.ws)
			_, err := f.reconciler(f.kube).Reconcile(ctx, reconcile.Request{NamespacedName: key})
			check.NoError(err)
			check.NoError(f.kube.Get(ctx, key, f.ws))
			check.NotEmpty(f.ws.Status.HomeVolumeClaimName)

			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: f.ws.Status.HomeVolumeClaimName}, home))
			assert.True(t, metav1.IsControlledBy(home, f.ws))
		})

		for _, tc := range []struct {
			name   string
			change func(*testing.T, *warmClaimFixture)
		}{
			{
				name: "pod is running but not ready",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					pod := &f.pods[0]
					pod.Status.Conditions[0].Status = corev1.ConditionFalse
					require.NoError(t, f.kube.Status().Update(t.Context(), pod))
				},
			},
			{
				name: "ready pod is being deleted",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					pod := &f.pods[0]
					pod.Finalizers = []string{testHoldFinalizer}
					require.NoError(t, f.kube.Update(t.Context(), pod))
					require.NoError(t, f.kube.Delete(t.Context(), pod))
				},
			},
			{
				// ROOT CAUSE:
				// Comparing class names alone missed label-selected placement
				// requirements on Workspaces sharing a class with the pool.
				name: "same class but a different RuntimeDefinition placement",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					f.ws.Labels = map[string]string{"tier": "scheduled"}
					cfg := resolveTestWorkspaceConfig(t, f.reconciler(f.kube), t.Context(), f.ws)
					def := *k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
						Name: "scheduled-runtime",
						Spec: configsv1alpha1.RuntimeDefinitionSpec{
							Match: configsv1alpha1.RuntimeDefinitionMatch{Labels: map[string]string{"tier": "scheduled"}},
							Pod:   &runtimedef.PodRequirements{NodeSelector: map[string]string{"storage": "ssd"}},
						},
					})
					plan, err := cfg.PlanRuntimeDefinitionForWorkspace(f.ws, f.resolved, []configsv1alpha1.RuntimeDefinition{def}, false)
					require.NoError(t, err)
					require.Equal(t, "ssd", plan.Placement.NodeSelector["storage"])

					f.resolved.ManagerConfig = cfg
					f.resolved.RuntimeDef = plan
				},
			},
			{
				name: "different injected rc-kube image",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()
					f.resolved.ManagerConfig = newTestWorkspaceManagerConfig(t, f.ws, func(cfg *managerconfig.ManagerConfig) {
						cfg.Runtime.RCKubeImage = "example.com/rc-kube:v2"
					})
				},
			},
			{
				name: "missing compatibility fingerprint",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					pod := &f.pods[0]
					pod.Annotations = nil
					require.NoError(t, f.kube.Update(t.Context(), pod))
				},
			},
			{
				name:   "pod image differs",
				change: func(_ *testing.T, f *warmClaimFixture) { f.resolved.Image = "example.com/other:v2" },
			},
			{
				name: "workspace requires a Docker sidecar",
				change: func(t *testing.T, f *warmClaimFixture) {
					t.Helper()

					f.ws.Spec.Docker = &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true}
					cfg := newTestWorkspaceManagerConfig(t, f.ws, func(c *managerconfig.ManagerConfig) {
						c.Runtime.RCKubeImage = testRCKubeImage
						c.Docker.AllowUnsafeDefaultRuntime = new(true)
					})
					f.resolved = plannedWarmWorkspace(t, f.ws, f.resolved.Runtime, f.resolved.Image, cfg)
				},
			},
			{
				name: "workspace needs a data plane identity",
				change: func(_ *testing.T, f *warmClaimFixture) {
					f.ws.Spec.DataPlane = &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newWarmClaimFixture(t, 1)
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				tc.change(t, &f)

				pod := &f.pods[0]
				r := f.reconciler(f.kube)
				claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
				check.NoError(err)
				verify.False(claimed)
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
				verify.True(metav1.IsControlledBy(pod, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, pod.Labels[workspaceobj.WarmPoolStateLabel])

				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
				verify.True(metav1.IsControlledBy(home, f.pool))
			})
		}
	})

	t.Run("recovers an interrupted claim", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name           string
			failHomeUpdate bool
		}{
			{name: "status retry keeps the original pod and home"},
			{name: "retry finishes a failed home transfer", failHomeUpdate: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				f := newWarmClaimFixture(t, 2)
				failure := errors.New("injected write failure")
				writer := interceptor.NewClient(f.kube, interceptor.Funcs{
					Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						if _, ok := obj.(*corev1.PersistentVolumeClaim); ok && tc.failHomeUpdate {
							return failure
						}

						return c.Update(ctx, obj, opts...)
					},
					SubResourcePatch: func(_ context.Context, _ client.Client, sub string, obj client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
						check.False(tc.failHomeUpdate, "status must wait for home adoption")

						const statusSubresource = "status"

						check.Equal(statusSubresource, sub)
						check.IsType(f.ws, obj)

						return failure
					},
				})
				rWriter := f.reconciler(writer)
				claimed, err := tryClaimWarmPool(t, ctx, rWriter, f.ws, f.resolved)
				check.ErrorIs(err, failure)
				verify.False(claimed)

				key := client.ObjectKeyFromObject(f.ws)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				check.Empty(f.ws.Status.PodName)
				check.Empty(f.ws.Status.HomeVolumeClaimName)

				pods := new(corev1.PodList)
				selector := client.MatchingLabels{workspaceobj.WarmPoolStateLabel: warmPoolStateClaimed}
				check.NoError(f.kube.List(ctx, pods, selector))
				check.Len(pods.Items, 1)
				first := pods.Items[0]
				check.True(metav1.IsControlledBy(&first, f.ws))

				home := new(corev1.PersistentVolumeClaim)
				homeKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&first)}
				check.NoError(f.kube.Get(ctx, homeKey, home))

				if tc.failHomeUpdate {
					check.True(metav1.IsControlledBy(home, f.pool))
				} else {
					check.True(metav1.IsControlledBy(home, f.ws))
				}

				// A fresh reconciler has only the persisted ownership to recover from.
				// A new default must not disqualify a Pod already adopted on the first pass.
				f.resolved.Storage.StorageClassName = "new-default"
				rFresh := f.reconciler(f.kube)
				claimed, err = tryClaimWarmPool(t, ctx, rFresh, f.ws, f.resolved)
				check.NoError(err)
				check.True(claimed)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				verify.Equal(first.Name, f.ws.Status.PodName)
				verify.Equal(home.Name, f.ws.Status.HomeVolumeClaimName)
				verify.Equal(testRunnerImage, f.ws.Status.RuntimeImage)
				check.NoError(f.kube.Get(ctx, homeKey, home))
				verify.True(metav1.IsControlledBy(home, f.ws))
				verify.Equal(warmPoolStateClaimed, home.Labels[workspaceobj.WarmPoolStateLabel])

				// Check the original spare by name so deletion cannot pass a claimed-count check.
				for i := range f.pods {
					spare := &f.pods[i]
					if spare.Name == first.Name {
						continue
					}

					spareHome := workspaceobj.PodHomeClaimName(spare)
					check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(spare), spare))
					verify.True(metav1.IsControlledBy(spare, f.pool))
					verify.Equal(workspaceobj.WarmPoolStateAvailable, spare.Labels[workspaceobj.WarmPoolStateLabel])
					verify.Equal(spareHome, workspaceobj.PodHomeClaimName(spare))
					verify.True(conditions.IsPodReady(spare))
					verify.Nil(spare.DeletionTimestamp)

					pvc := new(corev1.PersistentVolumeClaim)
					check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: spareHome}, pvc))
					verify.True(metav1.IsControlledBy(pvc, f.pool))
					verify.Equal(workspaceobj.WarmPoolStateAvailable, pvc.Labels[workspaceobj.WarmPoolStateLabel])
					verify.Nil(pvc.DeletionTimestamp)
				}
			})
		}
	})

	// ROOT CAUSE:
	//
	// finalizeWarmPodClaim checked the pool owner only for the Home PVC it
	// had read before adopting the Pod. PVCs it read itself (the Docker PVC,
	// and the Home PVC on a retry after an interrupted claim) were adopted
	// whatever controlled them: AdoptClaim cleared their owner references,
	// so deleting the Workspace would later garbage-collect another
	// workload's storage.
	//
	// The fix adopts a PVC only when the Workspace or the Pod's warm pool
	// controls it, and fails the claim otherwise.
	t.Run("does not adopt a foreign PVC on an interrupted claim", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		check := require.New(t)
		verify := assert.New(t)
		f := newWarmClaimFixture(t, 1)
		failure := errors.New("injected write failure")
		writer := interceptor.NewClient(f.kube, interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
					return failure
				}

				return c.Update(ctx, obj, opts...)
			},
		})
		_, err := tryClaimWarmPool(t, ctx, f.reconciler(writer), f.ws, f.resolved)
		check.ErrorIs(err, failure)

		// Between the passes, the Home name is taken by another workload's PVC.
		homeKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&f.pods[0])}
		home := new(corev1.PersistentVolumeClaim)
		check.NoError(f.kube.Get(ctx, homeKey, home))
		check.NoError(f.kube.Delete(ctx, home))

		foreignOwner := metav1.OwnerReference{
			APIVersion: testForeignOwnerAPIVersion,
			Kind:       "StatefulSet",
			Name:       testForeignOwnerName,
			UID:        "other-app-uid",
			Controller: new(true),
		}
		foreign := &corev1.PersistentVolumeClaim{
			Name:            homeKey.Name,
			Namespace:       testNamespace,
			OwnerReferences: []metav1.OwnerReference{foreignOwner},
			Spec:            *home.Spec.DeepCopy(),
		}
		check.NoError(f.kube.Create(ctx, foreign))

		claimed, err := tryClaimWarmPool(t, ctx, f.reconciler(f.kube), f.ws, f.resolved)
		check.Error(err)
		verify.False(claimed)

		check.NoError(f.kube.Get(ctx, homeKey, foreign))
		verify.Equal([]metav1.OwnerReference{foreignOwner}, foreign.OwnerReferences, "a foreign PVC must keep its owner")
	})

	t.Run("handles a claim conflict", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name     string
			replicas int32
		}{
			{name: "a competing workspace wins the last pod", replicas: 1},
			{name: "a conflict leaves another pod available to claim", replicas: 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				f := newWarmClaimFixture(t, tc.replicas)
				winner := f.ws.DeepCopy()
				winner.Name = "contender"
				winner.UID = "second-uid"
				winner.ResourceVersion = ""
				check.NoError(f.kube.Create(ctx, winner))

				// Interleave the other claim between listing the pod and writing its resource version.
				var (
					staleWrite error
					contested  string
				)

				// Give the contender only the selected pod, independent of list order.
				other := f.reconciler(f.kube)
				other.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
					List: func(ctx context.Context, reader client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						err := reader.List(ctx, list, opts...)
						if err != nil {
							return err
						}

						if pods, ok := list.(*corev1.PodList); ok {
							pods.Items = slices.DeleteFunc(pods.Items, func(p corev1.Pod) bool {
								return p.Name != contested
							})
						}

						return nil
					},
				})

				writer := interceptor.NewClient(f.kube, interceptor.Funcs{
					Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
						if pod, ok := obj.(*corev1.Pod); ok && contested == "" {
							contested = pod.Name
							claimed, err := tryClaimWarmPool(t, ctx, other, winner, f.resolved)
							check.NoError(err)
							check.True(claimed)

							staleWrite = c.Update(ctx, obj, opts...)

							return staleWrite
						}

						return c.Update(ctx, obj, opts...)
					},
				})
				rWriter := f.reconciler(writer)
				claimed, err := tryClaimWarmPool(t, ctx, rWriter, f.ws, f.resolved)
				check.NoError(err)
				check.True(apierrors.IsConflict(staleWrite), "both workspaces must have selected the same pod")
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(winner), winner))
				verify.Equal(contested, winner.Status.PodName)

				if tc.replicas == 1 {
					verify.False(claimed)
					verify.Empty(f.ws.Status.PodName)
					verify.Empty(f.ws.Status.HomeVolumeClaimName)
				} else {
					verify.True(claimed)
					verify.NotEqual(winner.Status.HomeVolumeClaimName, f.ws.Status.HomeVolumeClaimName)
				}

				for i := range f.pods {
					pod := &f.pods[i]

					owner := f.ws
					if pod.Name == contested {
						owner = winner
					}

					check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
					verify.True(metav1.IsControlledBy(pod, owner))
					verify.Equal(pod.Name, owner.Status.PodName)

					home := new(corev1.PersistentVolumeClaim)
					check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))
					verify.True(metav1.IsControlledBy(home, owner))
					verify.Equal(home.Name, owner.Status.HomeVolumeClaimName)
				}
			})
		}
	})

	// ROOT CAUSE:
	//
	// Warm claims checked the Home volume mode but ignored the StorageClass
	// selected for cold provisioning. An available Pod could therefore change
	// the class a Workspace received. Check the actual PVC before adopting the Pod.
	t.Run("matches the storage class", func(t *testing.T) {
		t.Parallel()

		const (
			bulk = "bulk"
			fast = "fast"
		)
		for _, tc := range []struct {
			name           string
			explicit       string
			managerDefault string
			warmClass      string
			wantClass      string
			wantWarm       bool
		}{
			{name: "explicit class rejects a different home", explicit: fast, warmClass: bulk, wantClass: fast},
			{name: "manager default rejects a different home", managerDefault: fast, warmClass: bulk, wantClass: fast},
			{name: "a required class rejects an unclassified home", explicit: fast, wantClass: fast},
			{name: "explicit class overrides the manager default", explicit: bulk, managerDefault: fast, warmClass: bulk, wantClass: bulk, wantWarm: true},
			{name: "manager default accepts a matching home", managerDefault: fast, warmClass: fast, wantClass: fast, wantWarm: true},
			{name: "an unspecified class accepts the pool home", warmClass: bulk, wantClass: bulk, wantWarm: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				verify := assert.New(t)
				f := newWarmClaimFixture(t, 1)
				r := f.reconciler(f.kube)

				if tc.managerDefault != "" {
					cfg := []byte(`apiVersion: config.rc.ayaka.io/v1alpha1
defaults:
  workspace:
    storage:
      storageClassName: ` + tc.managerDefault)
					store, err := managerconfig.NewStore(managerconfig.ManagerConfig{
						Runtime: managerconfig.RuntimeConfig{
							RCKubeImage:       testRCKubeImage,
							PodLevelResources: new(false),
						},
					}, cfg, "rv-1")
					check.NoError(err)

					r.Config = store
				}

				pod := &f.pods[0]
				warmKey := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}
				warm := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, warmKey, warm))
				// Simulate a class assigned at provisioning, absent from the pool template.
				if tc.warmClass != "" {
					warm.Spec.StorageClassName = &tc.warmClass
					check.NoError(f.kube.Update(ctx, warm))
				}

				key := client.ObjectKeyFromObject(f.ws)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				f.ws.Spec.Storage.StorageClassName = tc.explicit
				check.NoError(f.kube.Update(ctx, f.ws))
				_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				check.NoError(err)
				check.NoError(f.kube.Get(ctx, key, f.ws))
				check.NotEmpty(f.ws.Status.HomeVolumeClaimName)

				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: f.ws.Status.HomeVolumeClaimName}, home))
				verify.Equal(&tc.wantClass, home.Spec.StorageClassName)
				verify.True(metav1.IsControlledBy(home, f.ws))
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))

				if tc.wantWarm {
					verify.Equal(pod.Name, f.ws.Status.PodName)
					verify.Equal(warm.Name, home.Name)
					verify.True(metav1.IsControlledBy(pod, f.ws))

					return
				}

				verify.NotEqual(warm.Name, home.Name)
				verify.True(metav1.IsControlledBy(pod, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, pod.Labels[workspaceobj.WarmPoolStateLabel])
				check.NoError(f.kube.Get(ctx, warmKey, warm))
				verify.True(metav1.IsControlledBy(warm, f.pool))
				verify.Equal(workspaceobj.WarmPoolStateAvailable, warm.Labels[workspaceobj.WarmPoolStateLabel])
			})
		}
	})

	t.Run("selects a warm home", func(t *testing.T) {
		t.Parallel()

		const requiredClass = "fast"

		// ROOT CAUSE:
		//
		// Finalization fetched the matching Home again after Pod adoption.
		// Reuse the checked PVC and let its resource version guard the update.
		t.Run("skips an incompatible home and claims the next pod", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 2)
			f.resolved.Storage.StorageClassName = requiredClass
			first, second := &f.pods[0], &f.pods[1]
			home := new(corev1.PersistentVolumeClaim)
			check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(second)}, home))
			home.Spec.StorageClassName = &f.resolved.Storage.StorageClassName
			check.NoError(f.kube.Update(ctx, home))

			// Present the incompatible Pod first regardless of the API's list order.
			var homeReads []string

			r := f.reconciler(f.kube)
			r.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.PersistentVolumeClaim); ok {
						homeReads = append(homeReads, key.Name)
					}

					return c.Get(ctx, key, obj, opts...)
				},
				List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					err := c.List(ctx, list, opts...)
					if err != nil {
						return err
					}

					if pods, ok := list.(*corev1.PodList); ok && len(pods.Items) == 2 && pods.Items[0].Name != first.Name {
						slices.Reverse(pods.Items)
					}

					return nil
				},
			})

			claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
			check.NoError(err)
			check.True(claimed)
			assert.Equal(t, []string{workspaceobj.PodHomeClaimName(first), home.Name}, homeReads)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(f.ws), f.ws))
			assert.Equal(t, second.Name, f.ws.Status.PodName)
			assert.Equal(t, home.Name, f.ws.Status.HomeVolumeClaimName)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(first), first))
			assert.True(t, metav1.IsControlledBy(first, f.pool))
		})

		for _, tc := range []struct {
			name        string
			terminating bool
		}{
			{name: "a missing home leaves the pod in the pool"},
			{name: "a terminating home cannot be claimed even if the class matches", terminating: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := t.Context()
				check := require.New(t)
				f := newWarmClaimFixture(t, 1)
				f.resolved.Storage.StorageClassName = requiredClass
				pod := &f.pods[0]
				home := new(corev1.PersistentVolumeClaim)
				check.NoError(f.kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}, home))

				if tc.terminating {
					home.Spec.StorageClassName = &f.resolved.Storage.StorageClassName
					home.Finalizers = []string{"example.com/hold-home"}
					check.NoError(f.kube.Update(ctx, home))
				}

				check.NoError(f.kube.Delete(ctx, home))

				r := f.reconciler(f.kube)
				claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
				check.NoError(err)
				assert.False(t, claimed)
				check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
				assert.True(t, metav1.IsControlledBy(pod, f.pool))
			})
		}

		t.Run("a home read error stops the claim before pod adoption", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 1)
			f.resolved.Storage.StorageClassName = requiredClass
			pod := &f.pods[0]
			failure := errors.New("home lookup failed")
			r := f.reconciler(f.kube)
			r.APIReader = interceptor.NewClient(f.kube, interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if key.Name == workspaceobj.PodHomeClaimName(pod) {
						return failure
					}

					return c.Get(ctx, key, obj, opts...)
				},
			})

			claimed, err := tryClaimWarmPool(t, ctx, r, f.ws, f.resolved)
			check.ErrorIs(err, failure)
			assert.False(t, claimed)
			check.NoError(f.kube.Get(ctx, client.ObjectKeyFromObject(pod), pod))
			assert.True(t, metav1.IsControlledBy(pod, f.pool))
		})
	})

	t.Run("handles a warm home conflict", func(t *testing.T) {
		t.Parallel()

		t.Run("retry reads the current home of the adopted pod", func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			check := require.New(t)
			f := newWarmClaimFixture(t, 1)
			f.resolved.Storage.StorageClassName = "fast"
			home := new(corev1.PersistentVolumeClaim)
			key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(&f.pods[0])}
			check.NoError(f.kube.Get(ctx, key, home))
			home.Spec.StorageClassName = &f.resolved.Storage.StorageClassName
			check.NoError(f.kube.Update(ctx, home))

			const concurrentValue = "updated"

			// Another writer changes the PVC between class validation and adoption.
			writer := interceptor.NewClient(f.kube, interceptor.Funcs{
				Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if _, ok := obj.(*corev1.Pod); ok {
						home.Labels["other-writer"] = concurrentValue
						check.NoError(c.Update(ctx, home))
					}

					return c.Update(ctx, obj, opts...)
				},
			})
			rWriter := f.reconciler(writer)
			claimed, err := tryClaimWarmPool(t, ctx, rWriter, f.ws, f.resolved)
			check.True(apierrors.IsConflict(err), "expected a PVC conflict, got %v", err)
			check.False(claimed)

			rFresh := f.reconciler(f.kube)
			claimed, err = tryClaimWarmPool(t, ctx, rFresh, f.ws, f.resolved)
			check.NoError(err)
			check.True(claimed)
			check.NoError(f.kube.Get(ctx, key, home))
			assert.True(t, metav1.IsControlledBy(home, f.ws))
			assert.Equal(t, concurrentValue, home.Labels["other-writer"])
		})
	})

	// ROOT CAUSE:
	// Checking only the Pod mount shape allowed a mismatched PVC to be adopted
	// when no storage class was requested. Check the live Home before adoption (#526).
	t.Run("matches the home volume mode", func(t *testing.T) {
		t.Parallel()

		f := newWarmClaimFixture(t, 1)
		pod := &f.pods[0]
		home := new(corev1.PersistentVolumeClaim)
		key := client.ObjectKey{Namespace: testNamespace, Name: workspaceobj.PodHomeClaimName(pod)}
		require.NoError(t, f.kube.Get(t.Context(), key, home))
		home.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
		require.NoError(t, f.kube.Update(t.Context(), home))

		r := f.reconciler(f.kube)
		claimed, err := tryClaimWarmPool(t, t.Context(), r, f.ws, f.resolved)
		require.NoError(t, err)
		assert.False(t, claimed)
		require.NoError(t, f.kube.Get(t.Context(), client.ObjectKeyFromObject(pod), pod))
		assert.True(t, metav1.IsControlledBy(pod, f.pool))
	})
}

func TestRecoverTerminalRuntimePhase(t *testing.T) {
	t.Parallel()

	t.Run("needs a hot mounter", func(t *testing.T) {
		t.Parallel()

		_, err := NewRecoverTerminalRuntimePhase()(NewRecoverTerminalRuntimePhaseParams{})
		require.ErrorContains(t, err, "needs HotMounter")
	})

	t.Run("does nothing without a runtime Pod", func(t *testing.T) {
		t.Parallel()

		_, mounter, _ := newPhaseTestCollaborators(t)
		phase, err := NewRecoverTerminalRuntimePhase()(NewRecoverTerminalRuntimePhaseParams{HotMounter: mounter})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
		assert.Nil(t, state.terminal, "no diagnosis without a terminal Pod")
	})
}

func TestClaimWarmPodPhase(t *testing.T) {
	t.Parallel()

	t.Run("claims no warm Pod before the Workspace is planned", func(t *testing.T) {
		t.Parallel()

		phase, err := NewClaimWarmPodPhase()(NewClaimWarmPodPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
		assert.Nil(t, state.warmClaim)
		assert.Empty(t, state.raw().Status.PodName)
	})
}
