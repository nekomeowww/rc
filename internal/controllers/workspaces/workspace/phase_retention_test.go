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
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyv1 "github.com/nekomeowww/rc/apis/sdk/go/needy/v1"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	actorctrl "github.com/nekomeowww/rc/internal/controllers/needy/actor"
	daemonctrl "github.com/nekomeowww/rc/internal/controllers/needy/daemon"
	execctrl "github.com/nekomeowww/rc/internal/controllers/workspaces/exec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/needy"
)

func TestRetentionTemporaryWorkspace(t *testing.T) {
	t.Parallel()

	t.Run("deletes without depending on the runtime topology", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		completedAt := metav1.NewTime(time.Now().Add(-workspaceobj.TemporaryWorkspaceCleanupDelay - time.Second))
		workspace := &workspacesv1alpha1.Workspace{
			Name: "temporary", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
				Environments: []workspacesv1alpha1.WorkspaceEnvironmentReference{{
					Name: "missing-environment",
				}},
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "finished", Namespace: workspace.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:   []string{testTrueValue},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completedAt},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithStatusSubresource(workspace, process).WithObjects(workspace, process).Build()
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		requirements.NoError(err, "reconcile temporary Workspace with missing runtime dependency")

		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get deleting temporary Workspace")
		assertions.False(persisted.DeletionTimestamp.IsZero(), "request deletion without resolving runtime topology")
	})

	t.Run("waits during the terminal grace period", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		completedAt := metav1.Now()
		workspace := &workspacesv1alpha1.Workspace{
			Name: "observing", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer},
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
			},
		}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "finished", Namespace: workspace.Namespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:   []string{testTrueValue},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &completedAt},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithStatusSubresource(workspace, process).WithObjects(workspace, process).Build()
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		requirements.NoError(err, "reconcile recently completed temporary Workspace")

		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get retained temporary Workspace")
		assertions.True(persisted.DeletionTimestamp.IsZero(), "retain Workspace while clients observe the terminal result")
		assertions.Positive(result.RequeueAfter, "schedule cleanup after the terminal grace period")
	})

	t.Run("deletes an abandoned Workspace without a WorkspaceExec", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name: "abandoned", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer},
			CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour)),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).Build()
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		requirements.NoError(err, "reconcile abandoned temporary Workspace")

		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get deleting abandoned Workspace")
		assertions.False(persisted.DeletionTimestamp.IsZero(), "request deletion without an WorkspaceExec")
	})

	t.Run("waits for a new Workspace to create its WorkspaceExec", func(t *testing.T) {
		t.Parallel()
		assertions := assert.New(t)
		requirements := require.New(t)
		ctx := context.Background()
		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{
			Name: "starting", Namespace: testNamespace,
			CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Minute)),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RetentionPolicy: workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit,
			},
		}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).Build()
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		requirements.NoError(err, "reconcile new temporary Workspace")

		persisted := new(workspacesv1alpha1.Workspace)
		requirements.NoError(kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted), "get retained starting Workspace")
		assertions.True(persisted.DeletionTimestamp.IsZero(), "retain Workspace while its WorkspaceExec is being created")
		assertions.Positive(result.RequeueAfter, "schedule abandoned Workspace collection")
	})

	t.Run("waits for a terminal execution without a completion time", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		persisted, delay := reconcileLifecycle(t, lifecycleClient(t, workspace, lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhaseSucceeded)), now)
		assert.True(t, persisted.DeletionTimestamp.IsZero())
		assert.Positive(t, delay, "re-check later instead of deleting without a completion time")
	})
}

func TestRetentionLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("measures idleness from each origin", func(t *testing.T) {
		t.Parallel()

		const missingEnvironment = "missing"

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

		t.Run("never executed or ready", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			// ROOT CAUSE: hasProcesses and topology resolution previously excluded
			// zero-execution and unhealthy Workspaces from the idle decision entirely.
			workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: missingEnvironment}}
			persisted, _ := reconcileLifecycle(t, lifecycleClient(t, workspace), now)
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState)
		})
		t.Run("fresh Ready grants usable time", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue, LastTransitionTime: metav1.NewTime(now.Add(-10 * time.Minute))}}
			persisted, delay := reconcileLifecycle(t, lifecycleClient(t, workspace), now)
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState)
			assert.Equal(t, 50*time.Minute, delay)
		})
		t.Run("completion survives history removal and restart", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			process := lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhaseSucceeded)
			process.Status.CompletedAt = &metav1.Time{Time: now.Add(-10 * time.Minute)}
			kubeClient := lifecycleClient(t, workspace, process)
			_, delay := reconcileLifecycle(t, kubeClient, now)
			assert.Equal(t, 50*time.Minute, delay)
			require.NoError(t, kubeClient.Delete(context.Background(), process))
			persisted, delay := reconcileLifecycle(t, kubeClient, now.Add(20*time.Minute))
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState)
			assert.Equal(t, 30*time.Minute, delay)
			persisted, _ = reconcileLifecycle(t, kubeClient, now.Add(50*time.Minute))
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState)
		})
		t.Run("disabled policy keeps retained machine", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Spec.IdleTimeout = nil
			workspace.Spec.DeleteAfterSuspended = nil
			persisted, delay := reconcileLifecycle(t, lifecycleClient(t, workspace), now)
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState)
			assert.Zero(t, delay)
		})
	})

	// ROOT CAUSE:
	//
	// The WorkspaceExec finalizer wrote status.lastExecutionCompletedAt on the
	// Workspace, a second writer of Workspace status whose optimistic lock
	// lost to this controller's own status writes again and again.
	//
	// This controller now records the idle clock from the executions it
	// observes, including deleting ones; the finalizer waits for that record.
	t.Run("records the completion of a deleting execution as the idle clock", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		completed := metav1.NewTime(now.Add(-10 * time.Minute))
		workspace := lifecycleWorkspace(now)
		process := lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhaseSucceeded)
		process.Finalizers = []string{execctrl.Finalizer}
		process.Status.CompletedAt = &completed
		kubeClient := lifecycleClient(t, workspace, process)
		require.NoError(t, kubeClient.Delete(context.Background(), process))

		persisted, _ := reconcileLifecycle(t, kubeClient, now)
		require.NotNil(t, persisted.Status.LastExecutionCompletedAt)
		assert.True(t, persisted.Status.LastExecutionCompletedAt.Equal(&completed))

		older := lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhaseSucceeded)
		older.Name = "older"
		older.Status.CompletedAt = &metav1.Time{Time: completed.Add(-time.Hour)}
		require.NoError(t, kubeClient.Create(context.Background(), older))

		persisted, _ = reconcileLifecycle(t, kubeClient, now)
		assert.True(t, persisted.Status.LastExecutionCompletedAt.Equal(&completed), "the idle clock never moves back")
	})

	t.Run("blocks every stage on active executions", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

		for _, phase := range []workspacesv1alpha1.WorkspaceExecPhase{"", workspacesv1alpha1.WorkspaceExecPhasePending, workspacesv1alpha1.WorkspaceExecPhaseRunning} {
			t.Run(string(phase), func(t *testing.T) {
				t.Parallel()

				for _, stage := range []string{"suspend compute", "delete suspended", "delete temporary"} {
					t.Run(stage, func(t *testing.T) {
						t.Parallel()

						workspace := lifecycleWorkspace(now)
						if stage == "delete suspended" {
							workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
							workspace.Status.SuspendedAt = &metav1.Time{Time: now.Add(-2 * time.Hour)}
							workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: workspaceobj.ReasonSuspended}}
						}

						if stage == "delete temporary" {
							workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
						}

						persisted, _ := reconcileLifecycle(t, lifecycleClient(t, workspace, lifecycleExec(workspace, phase)), now)
						assert.True(t, persisted.DeletionTimestamp.IsZero())
						assert.Equal(t, workspace.Spec.DesiredState, persisted.Spec.DesiredState)
					})
				}
			})
		}
	})

	t.Run("uses the authoritative execution state", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		authoritative := lifecycleClient(t, workspace, lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhaseRunning))
		// The cache shares the server but has not yet observed the running execution.
		cache := interceptor.NewClient(authoritative, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*workspacesv1alpha1.WorkspaceExecList); ok {
				return nil
			}

			return c.List(ctx, list, opts...)
		}})
		_, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: cache, APIReader: authoritative, Clock: clocktesting.NewFakeClock(now)})).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, authoritative.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
		assert.True(t, persisted.DeletionTimestamp.IsZero(), "the API recheck at the deletion boundary sees the running execution")
		assert.False(t, persisted.Status.ExecutionAdmissionClosed, "the fence reopens after the recheck refuses deletion")
	})

	t.Run("keeps the suspended recovery window", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: workspaceobj.ReasonSuspended, LastTransitionTime: metav1.NewTime(now.Add(-24 * time.Hour))}}
		kubeClient := lifecycleClient(t, workspace)
		// A legacy Ready=False timestamp is not the suspension time. Grant a new
		// full grace window once, then retain it through controller reconstruction.
		persisted, delay := reconcileLifecycle(t, kubeClient, now)
		assert.Equal(t, time.Hour, delay)
		assert.True(t, persisted.DeletionTimestamp.IsZero())
		assert.True(t, persisted.Status.SuspendedAt.Time.Equal(now))
		persisted, delay = reconcileLifecycle(t, kubeClient, now.Add(30*time.Minute))
		assert.Equal(t, 30*time.Minute, delay)
		assert.True(t, persisted.DeletionTimestamp.IsZero())
		persisted, _ = reconcileLifecycle(t, kubeClient, now.Add(time.Hour))
		assert.False(t, persisted.DeletionTimestamp.IsZero())
	})

	t.Run("requires opt-in and confirmation to delete a suspended Workspace", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

		// The pass derives Ready at the generation it observes, so a Ready from
		// an older generation never reaches the deletion decision.
		const resumedScenario = "resumed"
		for _, scenario := range []string{"missing policy", "disabled", "stopping", resumedScenario} {
			t.Run(scenario, func(t *testing.T) {
				t.Parallel()

				workspace := lifecycleWorkspace(now)
				workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
				workspace.Status.SuspendedAt = &metav1.Time{Time: now.Add(-2 * time.Hour)}
				workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: workspaceobj.ReasonSuspended}}

				switch scenario {
				case "missing policy":
					workspace.Spec.IdleTimeout = nil
					workspace.Spec.DeleteAfterSuspended = nil
				case "disabled":
					workspace.Spec.DeleteAfterSuspended.Duration = 0
				case resumedScenario:
					workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
				}

				objects := []client.Object{workspace}
				if scenario == "stopping" {
					// A runtime Pod that has not finished terminating keeps the
					// Workspace stopping.
					objects = append(objects, &corev1.Pod{
						Name:       workspace.Name,
						Namespace:  workspace.Namespace,
						UID:        "stopping-runtime-uid",
						Finalizers: []string{testHoldFinalizer},
						OwnerReferences: []metav1.OwnerReference{
							{
								APIVersion: workspacesv1alpha1.GroupVersion.String(),
								Kind:       testArchiveKind,
								Name:       workspace.Name,
								UID:        workspace.UID,
								Controller: new(true),
							},
						},
					})
				}

				persisted, _ := reconcileLifecycle(t, lifecycleClient(t, objects...), now)
				assert.True(t, persisted.DeletionTimestamp.IsZero())

				if scenario == resumedScenario {
					assert.Nil(t, persisted.Status.SuspendedAt)
					assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState)
				}
			})
		}
	})

	t.Run("gives a confirmed suspension its own clock", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		// Verify SuspendedAt is stamped even when DeleteAfterSuspended is not set
		// (for example, storage archiving and suspend duration metrics still need it).
		workspace.Spec.DeleteAfterSuspended = nil
		workspace.Status.Conditions = []metav1.Condition{
			{
				Type:               workspacesv1alpha1.WorkspaceConditionReady,
				Status:             metav1.ConditionFalse,
				Reason:             "Stopping",
				LastTransitionTime: metav1.NewTime(now.Add(-24 * time.Hour)),
			},
		}
		kubeClient := lifecycleClient(t, workspace)

		persisted, _ := reconcileLifecycle(t, kubeClient, now)
		require.NotNil(t, persisted.Status.SuspendedAt)
		assert.True(t, persisted.Status.SuspendedAt.Time.Equal(now), "the Retention phase stamps confirmed suspension with its own clock")
		firstSuspension := persisted.Status.SuspendedAt.DeepCopy()

		persisted, _ = reconcileLifecycle(t, kubeClient, now.Add(10*time.Minute))
		assert.Equal(t, firstSuspension, persisted.Status.SuspendedAt, "reconciliation does not restart the clock")

		// Resuming clears SuspendedAt and advances LastActivityTime; a rapid
		// re-suspend (Stopping) clears any stale SuspendedAt before confirming again.
		persisted.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
		require.NoError(t, kubeClient.Update(context.Background(), persisted))

		resumedAt := now.Add(20 * time.Minute)
		persisted, _ = reconcileLifecycle(t, kubeClient, resumedAt)
		assert.Nil(t, persisted.Status.SuspendedAt)
		require.NotNil(t, persisted.Status.LastActivityTime)
		assert.True(t, persisted.Status.LastActivityTime.Time.Equal(resumedAt))
	})

	// ROOT CAUSE: Suspension stopped compute but had no storage-retention stage.
	t.Run("expires a suspended Workspace", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		scheme := newTestScheme(t)

		workspace := &workspacesv1alpha1.Workspace{}
		// Decode the proposed policy through the API boundary: before the change the
		// field is silently discarded and the retained Workspace is never collected.
		require.NoError(t, json.Unmarshal([]byte(`{"spec":{"desiredState":"Suspended","deleteAfterSuspended":"1h"}}`), workspace))
		workspace.ObjectMeta = metav1.ObjectMeta{Name: "suspended", Namespace: testNamespace, Finalizers: []string{workspaceFinalizer}}
		workspace.Status.SuspendedAt = &metav1.Time{Time: time.Now().Add(-2 * time.Hour)}
		workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: workspaceobj.ReasonSuspended, LastTransitionTime: metav1.NewTime(time.Now().Add(-2 * time.Hour))}}
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithObjects(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).Build()
		_, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})).Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.False(t, persisted.DeletionTimestamp.IsZero(), "collect storage after the configured suspended interval")
	})

	t.Run("ignores active executions at the maximum run duration", func(t *testing.T) {
		t.Parallel()

		started := metav1.NewTime(time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC))
		workspace := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState:   workspacesv1alpha1.WorkspaceDesiredStateRunning,
				IdleTimeout:    &metav1.Duration{Duration: time.Hour},
				MaxRunDuration: &metav1.Duration{Duration: 8 * time.Hour},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				RunningSince:     &started,
				LastActivityTime: &started,
			},
		}

		deadlines := lifecycleDeadlines(workspace, workspaceobj.WorkspaceProcesses{Active: 1, Any: true})

		assert.Nil(t, deadlines.IdleSuspendAt, "an active execution blocks idle suspension")
		require.NotNil(t, deadlines.MaxRunSuspendAt, "an active execution does not block the maximum run")
		assert.Equal(t, started.Add(8*time.Hour), *deadlines.MaxRunSuspendAt)

		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		assert.Nil(t, lifecycleDeadlines(workspace, workspaceobj.WorkspaceProcesses{}).MaxRunSuspendAt, "a suspended Workspace has no run to bound")
	})

	t.Run("stops the Workspace at the maximum run duration", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		readySince := time.Now().Add(-3 * time.Hour)
		workspace, pod := runningWorkspace("runaway", readySince)
		workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: 2 * time.Hour}
		process := &workspacesv1alpha1.WorkspaceExec{
			Name: "busy", Namespace: testNamespace,
			Spec: workspacesv1alpha1.WorkspaceExecSpec{
				TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name},
				Command:   []string{testTrueValue},
			},
			Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseRunning},
		}
		kubeClient := newRetentionTestClient(t, workspace, pod, process)
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient})

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "suspend despite the running execution")
		require.NotNil(t, persisted.Status.Lifecycle)
		assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendMaxRunDuration, persisted.Status.Lifecycle.LastAutomaticSuspendReason)
		require.NotNil(t, persisted.Status.RunningSince, "the run clock starts at Ready")
		assert.WithinDuration(t, readySince, persisted.Status.RunningSince.Time, time.Second, "API times keep whole seconds")

		stopped := new(workspacesv1alpha1.WorkspaceExec)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(process), stopped))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecDesiredStateStopped, stopped.Spec.DesiredState, "stop the execution so compute can stop")
	})

	t.Run("suspends an idle Workspace with running services", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("device", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: 8 * time.Hour}
		workspace.Spec.Services = serviceWorkspace().Spec.Services
		kubeClient := newRetentionTestClient(t,
			workspace,
			pod,
			&corev1.ConfigMap{Name: testGatewayConfigMap, Namespace: testNamespace},
			&corev1.Secret{Name: testServiceSecret, Namespace: testNamespace},
		)
		// A running service that reported no work leaves the supervisor without
		// recorded activity: its start and restarts never touch.
		activity := &stubActivityReader{}
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity})

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "services do not keep an idle Workspace running")
		require.NotNil(t, persisted.Status.Lifecycle)
		assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, persisted.Status.Lifecycle.LastAutomaticSuspendReason)
		assert.Zero(t, persisted.Status.Lifecycle.ActiveExecutions, "services are not executions")
	})

	t.Run("reads the hot-reloaded start timeout", func(t *testing.T) {
		t.Parallel()

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, nil, "rv-1")
		require.NoError(t, err)

		rec := withRetentionDefaults(t, &WorkspaceReconciler{Config: store})

		created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		workspace := &workspacesv1alpha1.Workspace{
			CreationTimestamp: metav1.NewTime(created),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				IdleTimeout:  &metav1.Duration{Duration: time.Minute},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				LastActivityTime: &metav1.Time{Time: created},
			},
		}

		d1 := workspaceobj.LifecycleDeadlinesWithTimeouts(workspace, workspaceobj.WorkspaceProcesses{}, lifecycleTimeouts(rec.Config))
		require.NotNil(t, d1.IdleSuspendAt)
		assert.Equal(t, created.Add(time.Hour), *d1.IdleSuspendAt, "default start timeout is 1h")

		_, err = store.ReloadFromYAML([]byte("lifecycle:\n  workspaceStartTimeout: 2h\n"), "rv-2")
		require.NoError(t, err)

		d2 := workspaceobj.LifecycleDeadlinesWithTimeouts(workspace, workspaceobj.WorkspaceProcesses{}, lifecycleTimeouts(rec.Config))
		require.NotNil(t, d2.IdleSuspendAt)
		assert.Equal(t, created.Add(2*time.Hour), *d2.IdleSuspendAt, "hot reload updates start timeout immediately")
	})
}

const lifecycleExecutionName = "execution"

func lifecycleDeadlines(workspace *workspacesv1alpha1.Workspace, processes workspaceobj.WorkspaceProcesses) workspaceobj.WorkspaceDeadlines {
	return workspaceobj.LifecycleDeadlinesWithTimeouts(workspace, processes, workspaceobj.DefaultLifecycleTimeouts())
}

func lifecycleClient(t *testing.T, objects ...client.Object) client.WithWatch {
	t.Helper()

	scheme := newTestScheme(t)

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&workspacesv1alpha1.Workspace{}, &workspacesv1alpha1.WorkspaceExec{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(objects...).Build()
	startReadyRuntimes(t, kubeClient, objects...)

	return kubeClient
}

func lifecycleExec(workspace *workspacesv1alpha1.Workspace, phase workspacesv1alpha1.WorkspaceExecPhase) *workspacesv1alpha1.WorkspaceExec {
	return &workspacesv1alpha1.WorkspaceExec{
		Name: lifecycleExecutionName, Namespace: workspace.Namespace,
		Spec:   workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: workspace.Name}, Command: []string{"true"}},
		Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: phase},
	}
}

func reconcileLifecycle(t *testing.T, kubeClient client.Client, now time.Time) (*workspacesv1alpha1.Workspace, time.Duration) {
	t.Helper()

	key := client.ObjectKey{Namespace: testNamespace, Name: "lifecycle"}
	// Construct a fresh reconciler each time: all deadlines must survive restart.
	result, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Clock: clocktesting.NewFakeClock(now)})).Reconcile(context.Background(), reconcile.Request{NamespacedName: key})
	require.NoError(t, err)

	persisted := new(workspacesv1alpha1.Workspace)
	require.NoError(t, kubeClient.Get(context.Background(), key, persisted))

	return persisted, result.RequeueAfter
}

func TestRetentionDeletionFence(t *testing.T) {
	t.Parallel()

	t.Run("rechecks executions at the deletion boundary", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		scheme := newTestScheme(t)

		lists := 0
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, kubeClient client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*workspacesv1alpha1.WorkspaceExecList); !ok {
					return kubeClient.List(ctx, list, opts...)
				}

				lists++
				if lists == 2 {
					require.NoError(t, kubeClient.Create(ctx, lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhasePending)))
				}

				return kubeClient.List(ctx, list, opts...)
			},
		}).Build()
		persisted, _ := reconcileLifecycle(t, kubeClient, now)
		assert.True(t, persisted.DeletionTimestamp.IsZero(), "execution arrived while activity status was being persisted")
		assert.Equal(t, 2, lists, "plan, then recheck the WorkspaceExecs at the deletion boundary")
	})

	t.Run("protects a concurrent policy edit with a delete precondition", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		scheme := newTestScheme(t)
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, opts ...client.DeleteOption) error {
				current := new(workspacesv1alpha1.Workspace)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(object), current))
				current.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyRetain
				require.NoError(t, kubeClient.Update(ctx, current))

				return kubeClient.Delete(ctx, object, opts...)
			},
		}).Build()
		_, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Clock: clocktesting.NewFakeClock(now)})).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.True(t, apierrors.IsConflict(err), "do not delete with a stale resource version: %v", err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
		assert.True(t, persisted.DeletionTimestamp.IsZero())
	})

	// ROOT CAUSE: a child CREATE does not change the Workspace resourceVersion.
	// A live LIST followed by preconditioned DELETE therefore still races a new
	// execution; the runtime controller must participate in the deletion fence.
	t.Run("fences direct API creation at delete", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.UID = "owner-uid"
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue, LastTransitionTime: metav1.NewTime(now.Add(-time.Hour))}}
		scheme := newTestScheme(t)
		armed := false

		runtimeClient := &recordingProcessRuntime{startState: processwire.State{Phase: string(workspacesv1alpha1.WorkspaceExecPhaseRunning)}}
		intercepted := false
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, &workspacesv1alpha1.WorkspaceExec{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, kubeClient client.WithWatch, object client.Object, opts ...client.DeleteOption) error {
				if _, ok := object.(*workspacesv1alpha1.Workspace); !ok || !armed {
					return kubeClient.Delete(ctx, object, opts...)
				}

				intercepted = true
				process := lifecycleExec(workspace, "")
				process.UID = "late-exec-uid"
				require.NoError(t, kubeClient.Create(ctx, process), "direct API create after the last active list")
				reconciler := &execctrl.WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Runtime: runtimeClient}
				request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
				_, err := reconciler.Reconcile(ctx, request)
				require.NoError(t, err)
				_, err = reconciler.Reconcile(ctx, request)
				require.NoError(t, err)

				return kubeClient.Delete(ctx, object, opts...)
			},
		}).Build()
		startReadyRuntimes(t, kubeClient, workspace)

		armed = true
		persisted, _ := reconcileLifecycle(t, kubeClient, now)
		require.True(t, intercepted)

		late := new(workspacesv1alpha1.WorkspaceExec)
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKey{Name: lifecycleExecutionName, Namespace: workspace.Namespace}, late))
		assert.Equal(t, workspacesv1alpha1.WorkspaceExecPhaseFailed, late.Status.Phase)
		assert.Equal(t, "WorkspaceAdmissionRejected", late.Status.TerminationReason)
		assert.Empty(t, late.OwnerReferences, "unadmitted submissions do not acquire Workspace ownership")
		assert.True(t, persisted.DeletionTimestamp.IsZero() || runtimeClient.startedRequest.ID == "", "automatic deletion must not interrupt a command admitted after the last list")
	})

	t.Run("loses to execution admission before closure", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.UID = "owner-uid"
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		workspace.Status.PodName = workspace.Name
		workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue}}
		pod := &corev1.Pod{Name: workspace.Name, Namespace: workspace.Namespace, UID: "runtime-uid", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(workspace, workspacesv1alpha1.GroupVersion.WithKind("Workspace"))}}
		scheme := newTestScheme(t)

		runtimeClient := &recordingProcessRuntime{startState: processwire.State{Phase: string(workspacesv1alpha1.WorkspaceExecPhaseRunning)}}
		intercepted := false
		kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace, &workspacesv1alpha1.WorkspaceExec{}).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace, pod).WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, kubeClient client.Client, subResource string, object client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				candidate, ok := object.(*workspacesv1alpha1.Workspace)
				if ok && candidate.Status.ExecutionAdmissionClosed && !intercepted {
					intercepted = true
					process := lifecycleExec(workspace, "")
					process.UID = "winning-execution-uid"
					require.NoError(t, kubeClient.Create(ctx, process))
					reconciler := &execctrl.WorkspaceExecReconciler{Client: kubeClient, APIReader: kubeClient, Scheme: scheme, Runtime: runtimeClient}
					request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(process)}
					_, err := reconciler.Reconcile(ctx, request)
					require.NoError(t, err)
					_, err = reconciler.Reconcile(ctx, request)
					require.NoError(t, err)
				}

				return kubeClient.SubResource(subResource).Patch(ctx, object, patch, opts...)
			},
		}).Build()
		_, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Clock: clocktesting.NewFakeClock(now)})).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.True(t, err == nil || apierrors.IsConflict(err), "%v", err)
		require.True(t, intercepted)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
		assert.True(t, persisted.DeletionTimestamp.IsZero())
		assert.False(t, persisted.Status.ExecutionAdmissionClosed)
		assert.Equal(t, lifecycleExecutionName, runtimeClient.startedRequest.ID)

		process := new(workspacesv1alpha1.WorkspaceExec)
		require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKey{Name: lifecycleExecutionName, Namespace: workspace.Namespace}, process))
		assert.True(t, metav1.IsControlledBy(process, workspace), "controller establishes ownership only after successful admission")
		// A restart must still respect the admitted active execution.
		persisted, _ = reconcileLifecycle(t, kubeClient, now)
		assert.True(t, persisted.DeletionTimestamp.IsZero())
	})

	t.Run("recovers the fence after a restart or delete error", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

		t.Run("policy cancelled after crash", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Status.ExecutionAdmissionClosed = true
			workspace.Spec.IdleTimeout = nil
			workspace.Spec.DeleteAfterSuspended = nil
			persisted, _ := reconcileLifecycle(t, lifecycleClient(t, workspace), now)
			assert.False(t, persisted.Status.ExecutionAdmissionClosed)
			assert.True(t, persisted.DeletionTimestamp.IsZero())
		})
		t.Run("active submission after crash", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Status.ExecutionAdmissionClosed = true
			persisted, _ := reconcileLifecycle(t, lifecycleClient(t, workspace, lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhasePending)), now)
			assert.False(t, persisted.Status.ExecutionAdmissionClosed)
			assert.True(t, persisted.DeletionTimestamp.IsZero())
		})
		t.Run("expired fence resumes deletion", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Status.ExecutionAdmissionClosed = true
			workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
			persisted, _ := reconcileLifecycle(t, lifecycleClient(t, workspace), now)
			assert.True(t, persisted.Status.ExecutionAdmissionClosed)
			assert.False(t, persisted.DeletionTimestamp.IsZero())
		})
		// The fence is the write-ahead step of the deletion: it is persisted
		// before the live scan and the delete, so a failure after that write
		// must leave a Workspace that no new execution can enter until a pass
		// either deletes it or finds the deadline gone.
		t.Run("delete error keeps the fence until a later pass deletes", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
			scheme := newTestScheme(t)
			failDelete := true
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*workspacesv1alpha1.Workspace); ok && failDelete {
						return errors.New("injected delete failure")
					}

					return c.Delete(ctx, obj, opts...)
				},
			}).Build()
			_, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Clock: clocktesting.NewFakeClock(now)})).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
			require.ErrorContains(t, err, "injected delete failure")

			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
			assert.True(t, persisted.Status.ExecutionAdmissionClosed, "the write-ahead fence survives the failed delete")
			assert.True(t, persisted.DeletionTimestamp.IsZero())

			failDelete = false
			persisted, _ = reconcileLifecycle(t, kubeClient, now)
			assert.False(t, persisted.DeletionTimestamp.IsZero(), "the retried pass deletes behind the same fence")
		})

		t.Run("a failed fence write issues no delete", func(t *testing.T) {
			t.Parallel()

			workspace := lifecycleWorkspace(now)
			workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
			scheme := newTestScheme(t)
			failStatus := true
			deletes := 0
			isWorkspace := func(obj client.Object) bool {
				_, ok := obj.(*workspacesv1alpha1.Workspace)
				return ok
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(workspace).WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).WithObjects(workspace).WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
					if isWorkspace(obj) && failStatus {
						return errors.New("injected status write failure")
					}

					return c.SubResource(subResourceName).Patch(ctx, obj, patch, opts...)
				},
				SubResourceUpdate: func(ctx context.Context, c client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if isWorkspace(obj) && failStatus {
						return errors.New("injected status write failure")
					}

					return c.SubResource(subResourceName).Update(ctx, obj, opts...)
				},
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if isWorkspace(obj) {
						deletes++
					}

					return c.Delete(ctx, obj, opts...)
				},
			}).Build()
			_, err := (withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Clock: clocktesting.NewFakeClock(now)})).Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
			require.ErrorContains(t, err, "injected status write failure")
			assert.Zero(t, deletes, "no delete without a persisted fence")

			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(context.Background(), client.ObjectKeyFromObject(workspace), persisted))
			assert.False(t, persisted.Status.ExecutionAdmissionClosed)
			assert.True(t, persisted.DeletionTimestamp.IsZero())

			failStatus = false
			persisted, _ = reconcileLifecycle(t, kubeClient, now)
			assert.False(t, persisted.DeletionTimestamp.IsZero(), "the retried pass writes the fence and deletes")
			assert.Equal(t, 1, deletes)
		})
	})
}

func TestRetentionIdleActivity(t *testing.T) {
	t.Parallel()

	t.Run("waits for a cold start", func(t *testing.T) {
		t.Parallel()

		created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		workspace := &workspacesv1alpha1.Workspace{
			CreationTimestamp: metav1.NewTime(created),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				IdleTimeout:  &metav1.Duration{Duration: time.Minute},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				LastActivityTime: &metav1.Time{Time: created},
				Conditions: []metav1.Condition{
					{
						Type:               workspacesv1alpha1.WorkspaceConditionReady,
						Status:             metav1.ConditionFalse,
						Reason:             "Starting",
						LastTransitionTime: metav1.NewTime(created),
					},
				},
			},
		}

		starting := lifecycleDeadlines(workspace, workspaceobj.WorkspaceProcesses{})
		require.NotNil(t, starting.IdleSuspendAt)
		assert.Equal(t, created.Add(workspaceobj.WorkspaceStartTimeout), *starting.IdleSuspendAt, "a short idle timeout does not cut the start")

		ready := created.Add(90 * time.Second)
		workspace.Status.LastActivityTime = &metav1.Time{Time: ready}
		workspace.Status.Conditions[0].Status = metav1.ConditionTrue
		workspace.Status.Conditions[0].Reason = "WorkspaceReady"
		workspace.Status.Conditions[0].LastTransitionTime = metav1.NewTime(ready)

		running := lifecycleDeadlines(workspace, workspaceobj.WorkspaceProcesses{})
		require.NotNil(t, running.IdleSuspendAt)
		assert.Equal(t, ready.Add(time.Minute), *running.IdleSuspendAt, "the idle clock runs from Ready")
	})

	t.Run("keeps a longer idle timeout while starting", func(t *testing.T) {
		t.Parallel()

		created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		workspace := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
				IdleTimeout:  &metav1.Duration{Duration: 2 * time.Hour},
			},
			Status: workspacesv1alpha1.WorkspaceStatus{
				LastActivityTime: &metav1.Time{Time: created},
			},
		}

		deadlines := lifecycleDeadlines(workspace, workspaceobj.WorkspaceProcesses{})
		require.NotNil(t, deadlines.IdleSuspendAt)
		assert.Equal(t, created.Add(2*time.Hour), *deadlines.IdleSuspendAt)
	})

	t.Run("postpones suspension for runtime activity", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("agent", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		recent := time.Now().Add(-10 * time.Minute)
		activity := &stubActivityReader{activity: processwire.Activity{LastActivity: &recent}}
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity})

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, 1, activity.calls, "ask the supervisor once, at the deadline")
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState, "recent tool calls keep the Workspace running")
		require.NotNil(t, persisted.Status.LastActivityTime)
		assert.WithinDuration(t, recent, persisted.Status.LastActivityTime.Time, time.Second, "runtime activity advances the idle clock")
		assert.InDelta(t, (50 * time.Minute).Seconds(), result.RequeueAfter.Seconds(), 5, "requeue at the new idle deadline")
	})

	t.Run("suspends without runtime activity", func(t *testing.T) {
		t.Parallel()

		for _, testCase := range []struct {
			name     string
			activity *stubActivityReader
		}{
			{
				name:     "NoRecordedActivity",
				activity: &stubActivityReader{},
			},
			{
				name:     "SupervisorTooOld",
				activity: &stubActivityReader{err: processwire.ErrActivityUnsupported},
			},
		} {
			t.Run(testCase.name, func(t *testing.T) {
				t.Parallel()

				ctx := context.Background()
				workspace, pod := runningWorkspace("idle", time.Now().Add(-2*time.Hour))
				workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
				kubeClient := newRetentionTestClient(t, workspace, pod)
				reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Activity: testCase.activity})

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
				require.NoError(t, err)

				persisted := new(workspacesv1alpha1.Workspace)
				require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
				assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState)
				require.NotNil(t, persisted.Status.Lifecycle)
				assert.Equal(t, workspacesv1alpha1.WorkspaceAutomaticSuspendIdle, persisted.Status.Lifecycle.LastAutomaticSuspendReason)
			})
		}
	})

	t.Run("keeps the Workspace when activity cannot be read", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("unreachable", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Activity:  &stubActivityReader{err: errors.New("exec failed")},
		})

		result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, persisted.Spec.DesiredState, "do not suspend work that may be in progress")
		require.NotNil(t, persisted.Status.LastActivityTime)
		assert.WithinDuration(t, time.Now(), persisted.Status.LastActivityTime.Time, 2*time.Second, "an unanswered query restarts the idle clock")
		assert.InDelta(t, time.Hour.Seconds(), result.RequeueAfter.Seconds(), 5, "ask again a full idle timeout later")
	})

	// ROOT CAUSE: one activity query timed out under load, the next one answered
	// with activity that was stale because the agent's own reports were timing
	// out too, and a device busy with agent runs was suspended as idle.
	t.Run("suspends only after a full idle timeout of answered queries", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		now := time.Now()
		clk := clocktesting.NewFakePassiveClock(now)
		idle := 5 * time.Minute
		workspace, pod := runningWorkspace("busy", now.Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: idle}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		stale := now.Add(-4 * time.Minute)
		activity := &stubActivityReader{err: context.DeadlineExceeded}
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity, Clock: clk})
		request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
		desiredState := func() workspacesv1alpha1.WorkspaceDesiredState {
			persisted := new(workspacesv1alpha1.Workspace)
			require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))

			return persisted.Spec.DesiredState
		}

		// The supervisor stays unreachable for 15 minutes: never suspended.
		for range 3 {
			_, err := reconciler.Reconcile(ctx, request)
			require.NoError(t, err)
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, desiredState(), "unreachable is not idle")

			clk.SetTime(clk.Now().Add(idle))
		}

		// It answers again with activity older than the last unanswered query.
		activity.err = nil
		activity.activity = processwire.Activity{LastActivity: &stale}

		_, err := reconciler.Reconcile(ctx, request)
		require.NoError(t, err)
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, desiredState(), "a full idle timeout of answered queries without activity suspends")
		assert.Equal(t, 4, activity.calls)
	})

	t.Run("suspends when stale activity follows an answer", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("quiet", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: 5 * time.Minute}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		stale := time.Now().Add(-10 * time.Minute)
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{
			Client:    kubeClient,
			APIReader: kubeClient,
			Activity:  &stubActivityReader{activity: processwire.Activity{LastActivity: &stale}},
		})

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})
		require.NoError(t, err)

		persisted := new(workspacesv1alpha1.Workspace)
		require.NoError(t, kubeClient.Get(ctx, client.ObjectKeyFromObject(workspace), persisted))
		assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, persisted.Spec.DesiredState, "a truly idle device still suspends on time")
	})

	t.Run("bounds the activity query", func(t *testing.T) {
		t.Parallel()

		ctx := context.Background()
		workspace, pod := runningWorkspace("silent", time.Now().Add(-2*time.Hour))
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour}
		kubeClient := newRetentionTestClient(t, workspace, pod)
		activity := &stubActivityReader{}
		reconciler := withRetentionDefaults(t, &WorkspaceReconciler{Client: kubeClient, APIReader: kubeClient, Activity: activity})

		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)})

		require.NoError(t, err)
		assert.True(t, activity.deadline, "the activity query always has a deadline")
	})
}

type stubActivityReader struct {
	calls    int
	activity processwire.Activity
	err      error
	// deadline records whether the query had a deadline, so a runtime that
	// never answers cannot hold the retention worker.
	deadline bool
}

func (reader *stubActivityReader) LastActivity(ctx context.Context, _ processwire.Target) (processwire.Activity, error) {
	reader.calls++
	_, reader.deadline = ctx.Deadline()

	return reader.activity, reader.err
}

func TestRetentionStatus(t *testing.T) {
	t.Parallel()

	t.Run("publishes lifecycle deadlines", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		created := now.Add(-2 * time.Hour)
		at := func(t time.Time) *time.Time { return &t }
		suspended := func(ws *workspacesv1alpha1.Workspace, reason string) {
			ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
			ws.Status.SuspendedAt = &metav1.Time{Time: now.Add(-30 * time.Minute)}
			ws.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: reason}}
		}

		completion := metav1.NewTime(now.Add(-time.Minute))
		for _, tc := range []struct {
			name      string
			configure func(*workspacesv1alpha1.Workspace)
			processes workspaceobj.WorkspaceProcesses
			want      workspaceobj.WorkspaceDeadlines
		}{
			{name: "idle timeout", want: workspaceobj.WorkspaceDeadlines{IdleSuspendAt: at(now.Add(-10*time.Minute + time.Hour))}},
			{name: "idle disabled", configure: func(ws *workspacesv1alpha1.Workspace) { ws.Spec.IdleTimeout = &metav1.Duration{} }},
			{name: "active blocks idle", processes: workspaceobj.WorkspaceProcesses{Active: 1, Any: true}},
			{name: "suspended confirmed", configure: func(ws *workspacesv1alpha1.Workspace) { suspended(ws, workspaceobj.ReasonSuspended) }, want: workspaceobj.WorkspaceDeadlines{DeleteAt: at(now.Add(30 * time.Minute))}},
			{name: "suspended still stopping", configure: func(ws *workspacesv1alpha1.Workspace) { suspended(ws, "Stopping") }},
			{name: "suspended without opt-in", configure: func(ws *workspacesv1alpha1.Workspace) {
				suspended(ws, workspaceobj.ReasonSuspended)
				ws.Spec.DeleteAfterSuspended = nil
			}},
			{name: "active blocks suspended deletion", configure: func(ws *workspacesv1alpha1.Workspace) { suspended(ws, workspaceobj.ReasonSuspended) }, processes: workspaceobj.WorkspaceProcesses{Active: 2, Any: true}},
			{name: "temporary never started", configure: func(ws *workspacesv1alpha1.Workspace) {
				ws.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
			}, want: workspaceobj.WorkspaceDeadlines{DeleteAt: at(created.Add(workspaceobj.TemporaryWorkspaceStartTimeout))}},
			{name: "temporary without completion time", configure: func(ws *workspacesv1alpha1.Workspace) {
				ws.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
			}, processes: workspaceobj.WorkspaceProcesses{Any: true}, want: workspaceobj.WorkspaceDeadlines{Recheck: workspaceobj.TemporaryWorkspaceCleanupDelay}},
			{name: "temporary completed", configure: func(ws *workspacesv1alpha1.Workspace) {
				ws.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
			}, processes: workspaceobj.WorkspaceProcesses{Any: true, LastCompletion: &completion}, want: workspaceobj.WorkspaceDeadlines{DeleteAt: at(completion.Add(workspaceobj.TemporaryWorkspaceCleanupDelay))}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				ws := lifecycleWorkspace(now)
				ws.CreationTimestamp = metav1.NewTime(created)

				ws.Status.LastActivityTime = &metav1.Time{Time: now.Add(-10 * time.Minute)}

				if tc.configure != nil {
					tc.configure(ws)
				}

				assert.Equal(t, tc.want, lifecycleDeadlines(ws, tc.processes))
			})
		}
	})

	t.Run("publishes the lifecycle only on change", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		ready := now.Add(-10 * time.Minute)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Hour + 500*time.Millisecond}
		workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionTrue, LastTransitionTime: metav1.NewTime(ready)}}
		base := lifecycleClient(t, workspace)
		persisted, delay := reconcileLifecycle(t, base, now)
		require.NotNil(t, persisted.Status.Lifecycle)
		assert.Equal(t, 50*time.Minute+500*time.Millisecond, delay, "RequeueAfter and status share one deadline")
		assert.Equal(t, ready.Add(time.Hour+time.Second), persisted.Status.Lifecycle.IdleSuspendAt.UTC())
		assert.Nil(t, persisted.Status.Lifecycle.DeleteAt)
		assert.Zero(t, persisted.Status.Lifecycle.ActiveExecutions)

		writes := 0
		_, _ = reconcileLifecycle(t, countStatusWrites(base, &writes), now.Add(time.Minute))
		assert.Zero(t, writes, "unchanged lifecycle and history must not patch status")

		require.NoError(t, base.Create(context.Background(), lifecycleExec(workspace, workspacesv1alpha1.WorkspaceExecPhaseRunning)))
		persisted, delay = reconcileLifecycle(t, base, now.Add(2*time.Minute))
		assert.Equal(t, int32(1), persisted.Status.Lifecycle.ActiveExecutions)
		assert.Nil(t, persisted.Status.Lifecycle.IdleSuspendAt, "active executions block idle suspension")
		assert.Zero(t, delay)
	})

	t.Run("publishes the suspended delete deadline", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		workspace := lifecycleWorkspace(now)
		workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
		workspace.Status.Conditions = []metav1.Condition{{Type: workspacesv1alpha1.WorkspaceConditionReady, Status: metav1.ConditionFalse, Reason: workspaceobj.ReasonSuspended}}
		persisted, delay := reconcileLifecycle(t, lifecycleClient(t, workspace), now)
		require.NotNil(t, persisted.Status.SuspendedAt, "stamp a legacy suspension in the same patch")
		assert.Equal(t, now.Add(time.Hour), persisted.Status.Lifecycle.DeleteAt.UTC())
		assert.Equal(t, time.Hour, delay)
	})

	t.Run("skips redundant live admission reopen GET on normal pass and reopens on crash recovery", func(t *testing.T) {
		t.Parallel()

		now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
		ready := now.Add(-10 * time.Minute)
		workspace := lifecycleWorkspace(now)
		workspace.Status.Conditions = []metav1.Condition{{
			Type:               workspacesv1alpha1.WorkspaceConditionReady,
			Status:             metav1.ConditionTrue,
			LastTransitionTime: metav1.NewTime(ready),
		}}
		base := lifecycleClient(t, workspace)

		// Pass 1 converges lifecycle status.
		_, _ = reconcileLifecycle(t, base, now)

		cachedCounter := k8stest.NewCallCounter()
		liveCounter := k8stest.NewCallCounter()
		rec := withRetentionDefaults(t, &WorkspaceReconciler{
			Client:    cachedCounter.Wrap(base),
			APIReader: liveCounter.Wrap(base),
			Clock:     clocktesting.NewFakeClock(now.Add(time.Minute)),
		})

		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
		_, err := rec.Reconcile(context.Background(), req)
		require.NoError(t, err)

		assert.Zero(t, liveCounter.Snapshot().Gets, "a converged retention pass reads only the cache")
		assert.Zero(t, cachedCounter.Snapshot().StatusWrites(), "converged retention pass must emit zero status writes")

		// Simulate crash recovery where ExecutionAdmissionClosed was left persisted as true.
		current := new(workspacesv1alpha1.Workspace)
		require.NoError(t, base.Get(context.Background(), req.NamespacedName, current))
		current.Status.ExecutionAdmissionClosed = true
		require.NoError(t, base.Status().Update(context.Background(), current))

		_, err = rec.Reconcile(context.Background(), req)
		require.NoError(t, err)

		reloaded := new(workspacesv1alpha1.Workspace)
		require.NoError(t, base.Get(context.Background(), req.NamespacedName, reloaded))
		assert.False(t, reloaded.Status.ExecutionAdmissionClosed, "persisted closed fence must still be reopened on recovery")
	})
}

const testDeletingWorkspace = "workspace deletes"

// ROOT CAUSE:
// Executor activity touched the idle clock only during tool calls. Reasoning
// between calls could suspend a bound Workspace. Per-Actor leases now keep
// idle compute awake without overriding owner suspension or maximum run.
func TestExecutorLeases(t *testing.T) {
	t.Parallel()

	for _, scenario := range []string{"release", "expiry", "owner disappears", "owner completes", "owner deletes", "owner replaced", "manual suspend", "maximum run", testDeletingWorkspace} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
			workspace, pod := runningWorkspace("executor", now.Add(-2*time.Hour))
			workspace.UID = testLeasedWorkspaceUID
			workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Minute}
			workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
			actors := []*workspacesv1alpha1.Actor{
				{Name: "first-actor", Namespace: workspace.Namespace, UID: "first-uid"},
				{Name: "second", Namespace: workspace.Namespace, UID: "second-uid"},
			}
			kube := newRetentionTestClient(t, workspace, pod, actors[0], actors[1], executorSecret(workspace))
			rec := withRetentionDefaults(t, &WorkspaceReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)})
			key := client.ObjectKeyFromObject(workspace)
			reconcileWorkspace := func() {
				t.Helper()

				_, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				require.NoError(t, kube.Get(ctx, key, workspace))
			}

			for _, actor := range actors {
				admitted, err := workspacesmodel.AcquireExecutorLease(ctx, kube, kube, workspace, actor, now, now.Add(time.Hour))
				require.NoError(t, err)
				require.True(t, admitted)
			}

			reconcileWorkspace()
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)
			assert.Nil(t, workspace.Status.Lifecycle.IdleSuspendAt)
			assert.Zero(t, workspace.Status.Lifecycle.ActiveExecutions, "leases do not invent WorkspaceExecs")
			require.NoError(t, workspacesmodel.ReleaseExecutorLease(ctx, kube, kube, key, actors[0].UID))
			reconcileWorkspace()
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState, "one Actor cannot release another Actor's use")

			switch scenario {
			case "release":
				require.NoError(t, workspacesmodel.ReleaseExecutorLease(ctx, kube, kube, key, actors[1].UID))
			case "expiry":
				rec.Clock = clocktesting.NewFakeClock(now.Add(workspacesmodel.LeaseDuration + time.Second))
			case "owner disappears":
				require.NoError(t, kube.Delete(ctx, actors[1]))
			case "owner completes":
				actors[1].Status.Phase = workspacesv1alpha1.ActorPhaseSucceeded
				require.NoError(t, kube.Status().Update(ctx, actors[1]))
			case "owner deletes":
				actors[1].Finalizers = []string{"example.com/finalizer"}
				require.NoError(t, kube.Update(ctx, actors[1]))
				require.NoError(t, kube.Delete(ctx, actors[1]))
			case "owner replaced":
				require.NoError(t, kube.Delete(ctx, actors[1]))
				replacement := &workspacesv1alpha1.Actor{Name: actors[1].Name, Namespace: actors[1].Namespace, UID: "replacement-uid"}
				require.NoError(t, kube.Create(ctx, replacement))
			case "manual suspend":
				workspace.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended
				require.NoError(t, kube.Update(ctx, workspace))
			case "maximum run":
				workspace.Spec.MaxRunDuration = &metav1.Duration{Duration: time.Minute}
				require.NoError(t, kube.Update(ctx, workspace))
			case testDeletingWorkspace:
				require.NoError(t, kube.Delete(ctx, workspace))
			}

			reconcileWorkspace()

			if scenario == testDeletingWorkspace {
				assert.NotNil(t, workspace.DeletionTimestamp)
			} else {
				assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState)
			}
		})
	}
}

func TestExecutorWake(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	for _, ownerEdited := range []bool{false, true} {
		t.Run(map[bool]string{false: "wakes only automatic idle suspension", true: "respects a later owner spec edit"}[ownerEdited], func(t *testing.T) {
			t.Parallel()

			workspace, pod := runningWorkspace("executor", now.Add(-2*time.Hour))
			workspace.UID = types.UID("executor-uid")
			workspace.Generation = 1
			workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
			workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Minute}
			actor := &workspacesv1alpha1.Actor{Name: testLeaseActorName, Namespace: workspace.Namespace, UID: "actor-uid"}
			kube := newRetentionTestClient(t, workspace, pod, actor, executorSecret(workspace))
			rec := withRetentionDefaults(t, &WorkspaceReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)})
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
			_, err := rec.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, kube.Get(ctx, request.NamespacedName, workspace))
			// Match the generation the real API assigns to automatic suspension.
			// The fake client does not implement generation updates.
			workspace.Generation++
			require.NoError(t, kube.Update(ctx, workspace))
			require.True(t, workspacesmodel.CanWakeExecutor(workspace))

			if ownerEdited {
				workspace.Generation++ // The fake client does not implement API generation.
				require.NoError(t, kube.Update(ctx, workspace))
			}

			admitted, err := workspacesmodel.AcquireExecutorLease(ctx, kube, kube, workspace, actor, now, now.Add(time.Hour))
			require.NoError(t, err)
			assert.Equal(t, !ownerEdited, admitted)

			_, err = rec.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, kube.Get(ctx, request.NamespacedName, workspace))

			expected := workspacesv1alpha1.WorkspaceDesiredStateRunning
			if ownerEdited {
				expected = workspacesv1alpha1.WorkspaceDesiredStateSuspended
			}

			assert.Equal(t, expected, workspace.Spec.DesiredState)
		})
	}
}

const (
	testLeasedWorkspaceUID = "leased-workspace-uid"
	testLeaseActorName     = "lease-owner"
)

type executorDaemon struct {
	connected bool
	run       needy.Run
	created   int
}

func (d *executorDaemon) Dial(context.Context, string, string) (needy.Daemon, error) { return d, nil }

func (*executorDaemon) Close() error { return nil }

func (*executorDaemon) CheckPlacement(context.Context, string) error { return nil }

func (*executorDaemon) IsActorRunnerConnected(context.Context, string) (bool, error) {
	return true, nil
}

func (d *executorDaemon) IsExecutorRunnerConnected(context.Context, string) (bool, error) {
	return d.connected, nil
}

func (*executorDaemon) MintRunnerCredential(_ context.Context, name string, _ time.Duration) (string, error) {
	return "needy-runner." + name + ".token", nil
}

func (*executorDaemon) RevokeRunnerCredential(context.Context, string) error { return nil }

func (*executorDaemon) StopRun(context.Context, string, time.Duration) error { return nil }

func (d *executorDaemon) CreateRun(context.Context, needy.RunSpec) (needy.Run, error) {
	d.created++
	d.run = needy.Run{ID: "run", State: needyv1.RunState_RUN_STATE_RUNNING}

	return d.run, nil
}

func (d *executorDaemon) GetRun(context.Context, string) (needy.Run, error) {
	if d.run.ID == "" {
		return needy.Run{}, needy.ErrNotFound
	}

	return d.run, nil
}

// ROOT CAUSE:
// Actor and namespace controllers read static flags while Workspaces read the
// ConfigMap, and Actor bindings neither woke compute nor retained executor use.
// One shared Store and a lifecycle-owned lease now coordinate all three paths.
func TestActorExecutorLifecycle(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	scheme := newTestScheme(t)

	workspace, _ := runningWorkspace("executor", now.Add(-2*time.Hour))
	workspace.UID = testLeasedWorkspaceUID
	workspace.Spec.Needy = &workspacesv1alpha1.WorkspaceNeedy{Executor: &workspacesv1alpha1.WorkspaceNeedyExecutor{}}
	workspace.Spec.IdleTimeout = &metav1.Duration{Duration: time.Minute}
	actor := &workspacesv1alpha1.Actor{
		Name:              testLeaseActorName,
		Namespace:         workspace.Namespace,
		UID:               "0123abcd-89ab-cdef-0123-456789abcdef",
		CreationTimestamp: metav1.NewTime(now),
		Spec: workspacesv1alpha1.ActorSpec{
			Profile:   workspacesv1alpha1.ActorProfile{Inline: "actor:\n  driver: linux-firecracker\n  command: [echo, smoke]\nexecutors:\n  dev-binding:\n    driver: native\ncommands:\n  - match: 'echo **'\n    to: dev-binding\n"},
			Executors: []workspacesv1alpha1.ActorExecutor{{Name: "dev-binding", WorkspaceRef: &corev1.LocalObjectReference{Name: workspace.Name}}},
		},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).
		WithStatusSubresource(workspace, actor, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}, &appsv1.Deployment{}).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, executionTargetIndex, executionTargetNames).WithIndex(newWorktreeIndexObject(), worktreeHolderIndexName, worktreeHolderNames).WithIndex(newLeaseIndexObject(), repositoryHolderIndexName, repositoryHolderNames).
		WithObjects(workspace, actor, executorSecret(workspace)).Build()
	startReadyRuntimes(t, kube, workspace)

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte("needy:\n  image: registry.example.com/needy:1\n  kvmResource: example.com/kvm\n"), "1")
	require.NoError(t, err)

	namespace := daemonctrl.NewReconciler(
		kube,
		scheme,
		needyobj.Config{},
		daemonctrl.WithManagerConfig(store),
	)
	_, err = namespace.Reconcile(ctx, reconcile.Request{Namespace: workspace.Namespace, Name: "needy-daemon"})
	require.NoError(t, err)

	var deployment appsv1.Deployment
	require.NoError(t, kube.Get(ctx, client.ObjectKey{Namespace: workspace.Namespace, Name: "needy-daemon"}, &deployment))
	assert.Equal(t, store.Current().Config.Needy.Image, deployment.Spec.Template.Spec.Containers[0].Image)
	deployment.Status.AvailableReplicas = 1
	require.NoError(t, kube.Status().Update(ctx, &deployment))

	workspaceRec := &WorkspaceReconciler{Config: store}
	cfg := resolveTestWorkspaceConfig(t, workspaceRec, ctx, workspace)
	assert.Equal(t, deployment.Spec.Template.Spec.Containers[0].Image, cfg.Effective.Needy.Image)

	services, _, reason, _ := workspaceobj.CompileWorkspaceServices(workspace)
	require.Empty(t, reason)
	require.Len(t, services, 1)
	assert.Equal(t, workspaceobj.NeedyExecutorServiceName, services[0].Name)

	retention := withRetentionDefaults(t, &WorkspaceReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)})
	wsRequest := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	require.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState)
	// The fake client does not increment generation on the spec transition.
	workspace.Generation++
	require.NoError(t, kube.Update(ctx, workspace))

	daemon := &executorDaemon{}
	actorRec := actorctrl.NewReconciler(
		kube,
		scheme,
		needyobj.Config{},
		actorctrl.WithAPIReader(kube),
		actorctrl.WithManagerConfig(store),
		actorctrl.WithDialer(daemon),
		actorctrl.WithClock(func() time.Time { return now }),
	)
	actorRequest := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(actor)}
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, "WaitingForExecutor", meta.FindStatusCondition(actor.Status.Conditions, workspacesv1alpha1.ActorConditionReady).Reason)
	assert.Zero(t, daemon.created)

	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)
	require.True(t, meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady), "the wake keeps the running runtime")

	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, "ExecutorWarming", meta.FindStatusCondition(actor.Status.Conditions, workspacesv1alpha1.ActorConditionReady).Reason)

	daemon.connected = true
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	assert.Equal(t, 1, daemon.created)
	// A reasoning turn produces no executor traffic. Renew before the short
	// lease expires and verify retention still ignores an already-due idle clock.
	now = now.Add(40 * time.Second)
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)

	retention.Clock = clocktesting.NewFakeClock(now)
	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)

	daemon.run.State = needyv1.RunState_RUN_STATE_FINISHED
	daemon.run.ExitCode = new(int32(0))
	_, err = actorRec.Reconcile(ctx, actorRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, actorRequest.NamespacedName, actor))
	assert.Equal(t, workspacesv1alpha1.ActorPhaseSucceeded, actor.Status.Phase)

	_, err = retention.Reconcile(ctx, wsRequest)
	require.NoError(t, err)
	require.NoError(t, kube.Get(ctx, wsRequest.NamespacedName, workspace))
	assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateSuspended, workspace.Spec.DesiredState, "completion restores normal idle policy")
}

// executorSecret is the executor runner credential the needy namespace
// controller creates for an executor Workspace.
func executorSecret(workspace *workspacesv1alpha1.Workspace) *corev1.Secret {
	return &corev1.Secret{
		Name:      needyobj.ExecutorSecretName(workspace.Name),
		Namespace: workspace.Namespace,
	}
}

func TestExecutorLeasesPhase(t *testing.T) {
	t.Parallel()

	t.Run("leaves a Workspace without executor leases alone", func(t *testing.T) {
		t.Parallel()

		phase, err := NewExecutorLeasesPhase()(NewExecutorLeasesPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
		assert.True(t, state.leaseExpiry.IsZero())
		assert.False(t, state.woken)
	})
}

func TestRetentionPhase(t *testing.T) {
	t.Parallel()

	t.Run("does not decide on a suspension ExecutorLeases just undid", func(t *testing.T) {
		t.Parallel()

		phase, err := NewRetentionPhase()(NewRetentionPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())
		state.woken = true

		observed, err := phase.Act(state)
		require.NoError(t, err)
		assert.True(t, observed.IsZero())
		assert.Nil(t, state.raw().Status.Lifecycle, "the activity clocks wait for the next pass")
	})

	t.Run("records the activity clocks", func(t *testing.T) {
		t.Parallel()

		phase, err := NewRetentionPhase()(NewRetentionPhaseParams{})
		require.NoError(t, err)

		state := newPhaseTestState(t, newPhaseTestWorkspace())

		_, err = phase.Act(state)
		require.NoError(t, err)
		require.NotNil(t, state.raw().Status.LastActivityTime)
		assert.NotNil(t, state.raw().Status.Lifecycle)
	})
}

func TestHistoryPruningPhase(t *testing.T) {
	t.Parallel()

	t.Run("needs a history retention", func(t *testing.T) {
		t.Parallel()

		_, err := NewHistoryPruningPhase()(NewHistoryPruningPhaseParams{})
		require.ErrorContains(t, err, "needs History")
	})
}
