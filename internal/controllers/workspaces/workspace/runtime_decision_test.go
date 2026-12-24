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
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const testPoolKey = "pool.example.com/name"

// newPoolDefinition returns an accepted RuntimeDefinition that selects every
// Workspace and places its Pod on a node pool.
func newPoolDefinition(name, pool string, policy configsv1alpha1.RuntimeDefinitionUpdatePolicy) *configsv1alpha1.RuntimeDefinition {
	return k8stest.AcceptRuntimeDefinition(&configsv1alpha1.RuntimeDefinition{
		Name:       name,
		Generation: 1,
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			UpdatePolicy: policy,
			Pod: &runtimedef.PodRequirements{
				NodeSelector: map[string]string{testPoolKey: pool},
			},
		},
	})
}

// drainEvents returns the Events recorded so far as "Type Reason Note".
func drainEvents(recorder *events.FakeRecorder) []string {
	var recorded []string

	for {
		select {
		case event := <-recorder.Events:
			recorded = append(recorded, event)
		default:
			return recorded
		}
	}
}

func hasEvent(recorded []string, eventType, reason string) bool {
	return lo.ContainsBy(recorded, func(event string) bool {
		return strings.HasPrefix(event, eventType+" "+reason+" ")
	})
}

func TestRuntimeDecision(t *testing.T) {
	t.Parallel()

	start := func(t *testing.T) (*runtimeRecoveryFixture, *events.FakeRecorder) {
		t.Helper()

		fixture := newRuntimeRecoveryFixture(t)
		fixture.setPodReady(t, "decision-runtime")
		fixture.reconcile(t)
		require.NotNil(t, fixture.workspace.Status.Runtime, "the created Pod records the preset runtime")

		// The runner takes the recorder when it is built, so the reconciler
		// restarts with one.
		recorder := events.NewFakeRecorder(32)

		fixture.restart()
		fixture.reconciler.EventRecorder = recorder

		return fixture, recorder
	}

	condition := func(t *testing.T, fixture *runtimeRecoveryFixture, condType string) *metav1.Condition {
		t.Helper()

		cond := meta.FindStatusCondition(fixture.workspace.Status.Conditions, condType)
		require.NotNil(t, cond, condType)

		return cond
	}

	currentPod := func(t *testing.T, fixture *runtimeRecoveryFixture) (*corev1.Pod, bool) {
		t.Helper()

		pod := new(corev1.Pod)
		err := fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod)
		if apierrors.IsNotFound(err) {
			return nil, false
		}

		require.NoError(t, err)

		return pod, true
	}

	t.Run("keeps a Pod that runs the current plan", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		recorded := fixture.workspace.Status.Runtime.DeepCopy()

		result := fixture.reconcile(t)
		assert.Zero(t, result.RequeueAfter)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime)
		assert.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		assert.Empty(t, drainEvents(recorder))
	})

	t.Run("adopts a running Pod without a recorded runtime", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		fixture.workspace.Status.Runtime = nil
		require.NoError(t, fixture.client.Status().Update(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "adoption keeps the Pod")
		require.NotNil(t, fixture.workspace.Status.Runtime)
		assert.NotEmpty(t, fixture.workspace.Status.Runtime.Fingerprint)
		assert.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		assert.True(t, hasEvent(drainEvents(recorder), corev1.EventTypeNormal, eventReasonRuntimeDefinitionApplied))
	})

	t.Run("replaces an idle Pod when its RuntimeDefinition advances", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		previous := fixture.workspace.Status.Runtime.Fingerprint
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))

		fixture.reconcile(t)

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced, outdated.Reason)
		assert.Equal(t, previous, fixture.workspace.Status.Runtime.Fingerprint, "the old runtime stays recorded until the replacement Pod exists")

		for range 3 {
			fixture.reconcile(t)
		}

		pod, found := currentPod(t, fixture)
		require.True(t, found, "the replacement Pod is created")
		assert.NotEqual(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, "a", pod.Spec.NodeSelector[testPoolKey])
		require.NotNil(t, fixture.workspace.Status.Runtime.Definition)
		assert.Equal(t, "pool", fixture.workspace.Status.Runtime.Definition.Name)
		assert.NotEqual(t, previous, fixture.workspace.Status.Runtime.Fingerprint)
		assert.True(t, hasEvent(drainEvents(recorder), corev1.EventTypeNormal, eventReasonRuntimeDefinitionApplied))
	})

	t.Run("keeps a pinned Pod when its RuntimeDefinition advances", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		recorded := fixture.workspace.Status.Runtime.DeepCopy()
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)))

		for range 2 {
			result := fixture.reconcile(t)
			assert.Zero(t, result.RequeueAfter)
		}

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "a pinned Pod keeps running")
		assert.Empty(t, pod.Spec.NodeSelector[testPoolKey])
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime, "a pinned Pod keeps its recorded runtime")

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced, outdated.Reason)
		assert.Contains(t, outdated.Message, "keeps running")
		assert.Empty(t, drainEvents(recorder))
	})

	t.Run("holds a running Pod when resolution fails", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		recorded := fixture.workspace.Status.Runtime.DeepCopy()
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("left", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("right", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))

		for range 2 {
			fixture.reconcile(t)
		}

		resolved := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, resolved.Reason)

		pod, found := currentPod(t, fixture)
		require.True(t, found, "Hold keeps the running Pod")
		assert.Equal(t, fixture.pod.UID, pod.UID)
		assert.Equal(t, recorded, fixture.workspace.Status.Runtime, "Hold keeps the recorded runtime")
	})

	// ROOT CAUSE:
	//
	// When a spec change altered the Workspace Plan fingerprint while
	// processes were active, replaceRunningPod reported RuntimeReady=False
	// TopologyChangeBlocked, although the Pod kept running and stayed healthy.
	// Ready then went False for a pending replacement, against
	// ADR 0016: a healthy Pod keeps RuntimeReady=True, and a pending change
	// is reported on Outdated.
	//
	// The fix keeps the observed RuntimeReady and reports Outdated=True
	// PlanChangePending until the idle Pod is replaced.
	t.Run("keeps a busy Pod Ready while a spec change waits for idle", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		process := fixture.startExecution(t)

		fixture.workspace.Spec.PriorityClassName = "example-priority"
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))
		fixture.reconcile(t)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "a Pod with active processes keeps running")

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionRuntimeReady,
			workspacesv1alpha1.WorkspaceConditionReady,
		} {
			cond := condition(t, fixture, condType)
			assert.Equal(t, metav1.ConditionTrue, cond.Status, "%s: %s %s", condType, cond.Reason, cond.Message)
		}

		outdated := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated)
		assert.Equal(t, metav1.ConditionTrue, outdated.Status)
		assert.Equal(t, workspacesv1alpha1.WorkspaceReasonPlanChangePending, outdated.Reason)

		fixture.endExecution(t, process)
		fixture.reconcile(t)

		_, found = currentPod(t, fixture)
		assert.False(t, found, "the idle Pod is replaced")
	})

	// ROOT CAUSE:
	//
	// recordSkippedDefinitions compared the skipped set of each pass with
	// status.runtime.skipped and emitted a Warning when they differed, but
	// only Adopt, Keep, and Create recorded status.runtime. A pinned Pod
	// kept its old runtime record, so a new unaccepted definition was never
	// listed as skipped and every later pass emitted the same Warning.
	//
	// The fix records the skipped set on the kept runtime record.
	t.Run("records a skipped definition once while a pinned Pod keeps running", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyPin)))
		fixture.reconcile(t)
		require.Equal(t, metav1.ConditionTrue, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionOutdated).Status)
		drainEvents(recorder)

		invalid := newPoolDefinition("invalid", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)
		invalid.Status.Conditions = nil
		require.NoError(t, fixture.client.Create(fixture.ctx, k8stest.RejectRuntimeDefinition(invalid, "when does not compile")))

		for range 3 {
			fixture.reconcile(t)
		}

		skipped := lo.Filter(drainEvents(recorder), func(event string, _ int) bool {
			return strings.HasPrefix(event, corev1.EventTypeWarning+" "+eventReasonRuntimeDefinitionSkipped+" ")
		})
		assert.Len(t, skipped, 1, "the skipped definition is reported once")
		require.NotNil(t, fixture.workspace.Status.Runtime)
		assert.Equal(t, []string{"invalid"}, lo.Map(fixture.workspace.Status.Runtime.Skipped, func(skipped runtimedef.SkippedDefinition, _ int) string {
			return skipped.Name
		}))

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		assert.Equal(t, fixture.pod.UID, pod.UID, "a pinned Pod keeps running")
	})

	// ROOT CAUSE:
	//
	// On Hold, RuntimeResolved left state.planned false, and the StorageReady
	// and MountsReady observe steps returned Unknown "Waiting for the
	// Workspace plan" without looking at the bound Home PVC or the hot
	// mounts. Both count toward Ready, so a held Workspace with a healthy
	// running Pod became unready, against ADR 0016 Hold.
	//
	// The fix observes the Home PVC and the mounts from the Workspace that
	// RuntimeResolved loaded, so only RuntimeResolved reports the failure.
	t.Run("keeps a held Pod Ready", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("left", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("right", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))

		for range 2 {
			fixture.reconcile(t)
		}

		require.Equal(t, metav1.ConditionFalse, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved).Status)

		for _, condType := range []string{
			workspacesv1alpha1.WorkspaceConditionStorageReady,
			workspacesv1alpha1.WorkspaceConditionRuntimeReady,
			workspacesv1alpha1.WorkspaceConditionMountsReady,
			workspacesv1alpha1.WorkspaceConditionReady,
		} {
			cond := condition(t, fixture, condType)
			assert.Equal(t, metav1.ConditionTrue, cond.Status, "%s: %s %s", condType, cond.Reason, cond.Message)
		}
	})

	t.Run("blocks a Workspace without a Pod when resolution fails", func(t *testing.T) {
		t.Parallel()

		fixture, _ := start(t)
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("left", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Create(fixture.ctx, newPoolDefinition("right", "b", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)))
		require.NoError(t, fixture.client.Delete(fixture.ctx, fixture.pod))

		for range 3 {
			result := fixture.reconcile(t)
			assert.Zero(t, result.RequeueAfter, "a blocked Workspace waits for a RuntimeDefinition event")
		}

		resolved := condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved)
		assert.Equal(t, metav1.ConditionFalse, resolved.Status)
		assert.Equal(t, runtimedefinition.ReasonDefinitionTie, resolved.Reason)

		_, found := currentPod(t, fixture)
		assert.False(t, found, "Block does not start a Pod")
	})

	t.Run("resolves again with an Event after the applied RuntimeDefinition is deleted while stopped", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		pool := newPoolDefinition("pool", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyReplaceWhenIdle)
		require.NoError(t, fixture.client.Create(fixture.ctx, pool))

		for range 4 {
			fixture.reconcile(t)
		}

		require.NotNil(t, fixture.workspace.Status.Runtime.Definition)
		require.Equal(t, "pool", fixture.workspace.Status.Runtime.Definition.Name)
		drainEvents(recorder)

		pod, found := currentPod(t, fixture)
		require.True(t, found)
		require.NoError(t, fixture.client.Delete(fixture.ctx, pool))
		require.NoError(t, fixture.client.Delete(fixture.ctx, pod))

		fixture.reconcile(t)

		recorded := drainEvents(recorder)
		assert.True(t, hasEvent(recorded, corev1.EventTypeWarning, eventReasonRuntimeDefinitionReplaced), recorded)
		assert.Equal(t, metav1.ConditionTrue, condition(t, fixture, workspacesv1alpha1.WorkspaceConditionRuntimeResolved).Status)

		replacement, found := currentPod(t, fixture)
		require.True(t, found, "the Workspace starts on the preset")
		assert.Empty(t, replacement.Spec.NodeSelector[testPoolKey])
		assert.Nil(t, fixture.workspace.Status.Runtime.Definition)
	})

	t.Run("records an Event for skipped RuntimeDefinitions once", func(t *testing.T) {
		t.Parallel()

		fixture, recorder := start(t)
		invalid := k8stest.RejectRuntimeDefinition(
			newPoolDefinition("invalid", "a", configsv1alpha1.RuntimeDefinitionUpdatePolicyPin),
			"spec.match.when: Invalid value: \"this is not valid CEL !!!\"",
		)
		invalid.Spec.Match.When = "this is not valid CEL !!!"
		require.NoError(t, fixture.client.Create(fixture.ctx, invalid))

		fixture.reconcile(t)
		assert.True(t, hasEvent(drainEvents(recorder), corev1.EventTypeWarning, eventReasonRuntimeDefinitionSkipped))

		fixture.reconcile(t)
		assert.False(t, hasEvent(drainEvents(recorder), corev1.EventTypeWarning, eventReasonRuntimeDefinitionSkipped),
			"an unchanged skipped set records no new Event")
	})
}
