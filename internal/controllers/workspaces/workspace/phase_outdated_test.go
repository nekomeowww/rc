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
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// legacyPodAnnotations are the drift records an older manager wrote on a
// runtime Pod. The values are not the ones this manager computes.
var legacyPodAnnotations = map[string]string{
	"workspaces.rc.ayaka.io/topology":                  "5f2b8d0c4a1e7b3f9c6d2e8a0b4f1c7d3e9a5b2c8f0d6e1a7b3c9d5f2e8a4b0c",
	"workspaces.rc.ayaka.io/runtime-config-hash":       "0123456789abcdef",
	"workspaces.rc.ayaka.io/runtime-policy":            "platform-v3",
	"workspaces.rc.ayaka.io/worktree-mount-generation": "1",
	"workspaces.rc.ayaka.io/write-worktrees":           "[]",
}

// upgradedFixture returns a running Workspace whose Pod and status look as an
// older manager left them: legacy Pod annotations, no recorded runtime, and a
// condition the current condition set does not declare.
func upgradedFixture(t *testing.T) *runtimeRecoveryFixture {
	t.Helper()

	fixture := newRuntimeRecoveryFixture(t)
	fixture.setPodReady(t, "upgraded-runtime")
	fixture.reconcile(t)

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))
	pod.Annotations = maps.Clone(legacyPodAnnotations)
	require.NoError(t, fixture.client.Update(fixture.ctx, pod))
	fixture.pod = pod

	fixture.workspace.Status.Runtime = nil
	meta.SetStatusCondition(&fixture.workspace.Status.Conditions, metav1.Condition{
		Type:   "Degraded",
		Status: metav1.ConditionFalse,
		Reason: "AsExpected",
	})
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

	fixture.restart()

	return fixture
}

func (fixture *runtimeRecoveryFixture) condition(t *testing.T, condType string) metav1.Condition {
	t.Helper()

	cond := meta.FindStatusCondition(fixture.workspace.Status.Conditions, condType)
	require.NotNil(t, cond, condType)

	return *cond
}

func (fixture *runtimeRecoveryFixture) currentPodUID(t *testing.T) string {
	t.Helper()

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))
	require.True(t, pod.DeletionTimestamp.IsZero(), "the runtime Pod is not being deleted")

	return string(pod.UID)
}

func TestManagerUpgrade(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Pods an older manager created carry a topology hash, a manager
	// runtime-config hash, and a runtime-policy version, all computed by
	// that manager. The Workspace controller compared them with what it
	// computes now: a different topology hash reported RuntimeReady=False
	// TopologyChangeBlocked while processes ran and replaced the Pod once
	// they ended, and a different runtime-config hash reported
	// Outdated=True ManagerConfigChanged. Both broke ADR 0016: only a change
	// of the Workspace Plan makes a Workspace Outdated or replaces its Pod,
	// and a Pod without a recorded fingerprint adopts the current plan.
	//
	// The Pod now records the Workspace Plan fingerprint under its own
	// annotation. A Pod without it adopts the current one; the legacy
	// annotations are no longer read.
	t.Run("keeps a Pod an older manager created while processes run and after they end", func(t *testing.T) {
		t.Parallel()

		fixture := upgradedFixture(t)
		podUID := string(fixture.pod.UID)
		process := fixture.startExecution(t)

		fixture.reconcile(t)

		assert.Equal(t, metav1.ConditionTrue, fixture.condition(t, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Status)
		assert.Equal(t, metav1.ConditionFalse, fixture.condition(t, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		assert.Equal(t, metav1.ConditionTrue, fixture.condition(t, workspacesv1alpha1.WorkspaceConditionReady).Status)
		assert.Nil(t, meta.FindStatusCondition(fixture.workspace.Status.Conditions, "Degraded"), "the old manager's condition is removed")
		require.NotNil(t, fixture.workspace.Status.Runtime, "the first pass records the current plan")
		assert.NotEmpty(t, fixture.workspace.Status.Runtime.Fingerprint)

		fixture.endExecution(t, process)

		for range 3 {
			fixture.reconcile(t)
		}

		assert.Equal(t, podUID, fixture.currentPodUID(t), "no replacement after the processes end")
		assert.Equal(t, metav1.ConditionTrue, fixture.condition(t, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Status)
		assert.Equal(t, metav1.ConditionFalse, fixture.condition(t, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
	})

	t.Run("reports an image change on a Pod an older manager created and keeps it", func(t *testing.T) {
		t.Parallel()

		fixture := upgradedFixture(t)
		podUID := string(fixture.pod.UID)
		process := fixture.startExecution(t)

		fixture.workspace.Spec.Image = testRuntimeImage + "-next"
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)

		outdated := fixture.condition(t, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonImageChangePending, outdated.Reason)
		assert.Equal(t, metav1.ConditionTrue, fixture.condition(t, workspacesv1alpha1.WorkspaceConditionRuntimeReady).Status)

		fixture.endExecution(t, process)

		for range 3 {
			fixture.reconcile(t)
		}

		assert.Equal(t, podUID, fixture.currentPodUID(t), "ADR 0011: an image change never replaces a running Pod")
	})
}

func TestOutdatedPhase(t *testing.T) {
	t.Parallel()

	t.Run("waits for the plan when no Outdated condition was recorded", func(t *testing.T) {
		t.Parallel()

		phase, err := NewOutdatedPhase()(NewOutdatedPhaseParams{})
		require.NoError(t, err)

		observed, err := phase.Observe(newPhaseTestState(t, newPhaseTestWorkspace()))
		require.NoError(t, err)
		assert.Equal(t, reconcilex.ReasonNotObserved, observed.Reason())
	})

	t.Run("repeats the recorded condition without a plan", func(t *testing.T) {
		t.Parallel()

		phase, err := NewOutdatedPhase()(NewOutdatedPhaseParams{})
		require.NoError(t, err)

		ws := newPhaseTestWorkspace()
		ws.Status.Conditions = []metav1.Condition{{
			Type:    workspacesv1alpha1.WorkspaceConditionOutdated,
			Status:  metav1.ConditionTrue,
			Reason:  reasonEnvironmentAdvanced,
			Message: "Workspace uses an older Environment revision or image",
		}}

		observed, err := phase.Observe(newPhaseTestState(t, ws))
		require.NoError(t, err)
		assert.False(t, observed.IsHealthy(), "Outdated=True is unhealthy")
		assert.Equal(t, reasonEnvironmentAdvanced, observed.Reason())
	})
}

func TestResourcesResizingPhase(t *testing.T) {
	t.Parallel()

	t.Run("clears the allocated resources without a runtime Pod", func(t *testing.T) {
		t.Parallel()

		phase, err := NewResourcesResizingPhase()(NewResourcesResizingPhaseParams{})
		require.NoError(t, err)

		ws := newPhaseTestWorkspace()
		ws.Status.AllocatedResources = &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")}}
		state := newPhaseTestState(t, ws)

		observed, err := phase.Observe(state)
		require.NoError(t, err)
		assert.True(t, observed.IsHealthy())
		assert.Equal(t, reasonNotResizing, observed.Reason())
		assert.Nil(t, state.raw().Status.AllocatedResources)
	})
}

func TestStorageResizingPhase(t *testing.T) {
	t.Parallel()

	t.Run("reports a matching Home volume before any resize is evaluated", func(t *testing.T) {
		t.Parallel()

		phase, err := NewStorageResizingPhase()(NewStorageResizingPhaseParams{})
		require.NoError(t, err)

		observed, err := phase.Observe(newPhaseTestState(t, newPhaseTestWorkspace()))
		require.NoError(t, err)
		assert.True(t, observed.IsHealthy())
		assert.Equal(t, reasonNotResizing, observed.Reason())
	})
}
