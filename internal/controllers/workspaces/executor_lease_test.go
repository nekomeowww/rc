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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/executorlease"
)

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
			kube := newRetentionTestClient(t, workspace, pod, actors[0], actors[1])
			rec := &WorkspaceRetentionReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)}
			key := client.ObjectKeyFromObject(workspace)
			reconcileWorkspace := func() {
				t.Helper()

				_, err := rec.Reconcile(ctx, reconcile.Request{NamespacedName: key})
				require.NoError(t, err)
				require.NoError(t, kube.Get(ctx, key, workspace))
			}

			for _, actor := range actors {
				admitted, err := executorlease.Acquire(ctx, kube, kube, workspace, actor, now, now.Add(time.Hour))
				require.NoError(t, err)
				require.True(t, admitted)
			}

			reconcileWorkspace()
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState)
			assert.Nil(t, workspace.Status.Lifecycle.IdleSuspendAt)
			assert.Zero(t, workspace.Status.Lifecycle.ActiveExecutions, "leases do not invent WorkspaceExecs")
			require.NoError(t, executorlease.Release(ctx, kube, kube, key, actors[0].UID))
			reconcileWorkspace()
			assert.Equal(t, workspacesv1alpha1.WorkspaceDesiredStateRunning, workspace.Spec.DesiredState, "one Actor cannot release another Actor's use")

			switch scenario {
			case "release":
				require.NoError(t, executorlease.Release(ctx, kube, kube, key, actors[1].UID))
			case "expiry":
				rec.Clock = clocktesting.NewFakeClock(now.Add(executorlease.Duration + time.Second))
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
			kube := newRetentionTestClient(t, workspace, pod, actor)
			rec := &WorkspaceRetentionReconciler{Client: kube, APIReader: kube, Clock: clocktesting.NewFakeClock(now)}
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(workspace)}
			_, err := rec.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, kube.Get(ctx, request.NamespacedName, workspace))
			// Match the generation the real API assigns to automatic suspension.
			// The fake client does not implement generation updates.
			workspace.Generation++
			require.NoError(t, kube.Update(ctx, workspace))
			require.True(t, executorlease.CanWake(workspace))

			if ownerEdited {
				workspace.Generation++ // The fake client does not implement API generation.
				require.NoError(t, kube.Update(ctx, workspace))
			}

			admitted, err := executorlease.Acquire(ctx, kube, kube, workspace, actor, now, now.Add(time.Hour))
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
