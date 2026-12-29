package workspaces

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

func readinessCondition(conditionType string, status metav1.ConditionStatus, reason string, generation int64) metav1.Condition {
	return metav1.Condition{Type: conditionType, Status: status, Reason: reason, Message: reason + " message", ObservedGeneration: generation}
}

func readinessWorkspace(observed int64, conds ...metav1.Condition) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name:       "dev",
		Generation: 2,
		Status:     workspacesv1alpha1.WorkspaceStatus{ObservedGeneration: observed, Conditions: conds},
	}
}

func TestClassifyReadiness(t *testing.T) {
	t.Parallel()

	const (
		ready           = workspacesv1alpha1.WorkspaceConditionReady
		runtimeReady    = workspacesv1alpha1.WorkspaceConditionRuntimeReady
		runtimeResolved = workspacesv1alpha1.WorkspaceConditionRuntimeResolved
		storageReady    = workspacesv1alpha1.WorkspaceConditionStorageReady
	)

	for _, scenario := range []struct {
		name      string
		workspace *workspacesv1alpha1.Workspace
		state     ReadinessState
		condition string
	}{
		{
			name:      "is ready when Ready is True at the generation",
			workspace: readinessWorkspace(2, readinessCondition(ready, metav1.ConditionTrue, "WorkspaceReady", 2)),
			state:     ReadinessReady,
			condition: ready,
		},
		{
			name:      "waits while Ready reports an older generation",
			workspace: readinessWorkspace(1, readinessCondition(ready, metav1.ConditionFalse, "InvalidPodMetadata", 1)),
			state:     ReadinessPending,
			condition: ready,
		},
		{
			name:      "waits while Ready is Unknown",
			workspace: readinessWorkspace(2, readinessCondition(ready, metav1.ConditionUnknown, "Suspended", 2)),
			state:     ReadinessPending,
			condition: ready,
		},
		{
			name: "fails on a RuntimeDefinition tie that Ready names",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, runtimedefinition.ReasonDefinitionTie, 2),
				readinessCondition(runtimeResolved, metav1.ConditionFalse, runtimedefinition.ReasonDefinitionTie, 2),
			),
			state:     ReadinessRuntimeUnresolved,
			condition: runtimeResolved,
		},
		{
			name: "fails on a scheduling conflict even when Ready names the storage first",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, "Provisioning", 2),
				readinessCondition(storageReady, metav1.ConditionFalse, "Provisioning", 2),
				readinessCondition(runtimeResolved, metav1.ConditionFalse, runtimedefinition.ReasonSchedulingConflict, 2),
			),
			state:     ReadinessRuntimeUnresolved,
			condition: runtimeResolved,
		},
		{
			name: "waits for an Environment that has not built yet",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, "EnvironmentNotReady", 2),
				readinessCondition(runtimeResolved, metav1.ConditionFalse, "EnvironmentNotReady", 2),
			),
			state:     ReadinessPending,
			condition: ready,
		},
		{
			name: "warns while the runtime Pod cannot be scheduled",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 2),
				readinessCondition(runtimeReady, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonUnschedulable, 2),
			),
			state:     ReadinessUnschedulable,
			condition: runtimeReady,
		},
		{
			name:      "reports a Worktree another writer holds",
			workspace: readinessWorkspace(2, readinessCondition(ready, metav1.ConditionFalse, "WorktreeInUse", 2)),
			state:     ReadinessWorktreeInUse,
			condition: ready,
		},
		{
			name:      "reports an admission rejection",
			workspace: readinessWorkspace(2, readinessCondition(ready, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, 2)),
			state:     ReadinessAdmissionRejected,
			condition: ready,
		},
		{
			name: "waits for the replacement of a missing runtime Pod",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, 2),
				readinessCondition(runtimeReady, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, 2),
			),
			state:     ReadinessPending,
			condition: ready,
		},
		// ROOT CAUSE:
		//
		// transientReasons had no SecretLabeled. The controller labels an
		// unlabeled referenced Secret, reports DependenciesReady=False with
		// SecretLabeled until the cache shows the label, and RuntimeReady and
		// Ready carry that reason. A wait then ended with a runtime failure
		// although the next pass proceeds without the user.
		//
		// SecretLabeled is now a transient reason.
		{
			name: "waits while the controller labels a referenced Secret",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, workspaceobj.ReasonSecretLabeled, 2),
				readinessCondition(runtimeReady, metav1.ConditionFalse, workspaceobj.ReasonSecretLabeled, 2),
				readinessCondition(workspacesv1alpha1.WorkspaceConditionDependenciesReady, metav1.ConditionFalse, workspaceobj.ReasonSecretLabeled, 2),
			),
			state:     ReadinessPending,
			condition: ready,
		},
		{
			name: "fails on a terminal runtime Pod",
			workspace: readinessWorkspace(2,
				readinessCondition(ready, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, 2),
				readinessCondition(runtimeReady, metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, 2),
			),
			state:     ReadinessFailed,
			condition: ready,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			readiness := ClassifyReadiness(scenario.workspace, 2)

			assert.Equal(t, scenario.state, readiness.State)

			if assert.NotNil(t, readiness.Condition) {
				assert.Equal(t, scenario.condition, readiness.Condition.Type)
			}
		})
	}

	t.Run("waits before the controller publishes Ready", func(t *testing.T) {
		t.Parallel()

		readiness := ClassifyReadiness(readinessWorkspace(0), 2)

		assert.Equal(t, ReadinessPending, readiness.State)
		assert.Nil(t, readiness.Condition)
	})

	t.Run("classifies suspended Workspace at or after generation even when a newer generation is pending", func(t *testing.T) {
		t.Parallel()

		ws := readinessWorkspace(2, readinessCondition(ready, metav1.ConditionFalse, workspaceobj.ReasonSuspended, 2))
		ws.Generation = 3
		ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateSuspended

		readiness := ClassifyReadiness(ws, 2)
		assert.Equal(t, ReadinessSuspended, readiness.State)

		if assert.NotNil(t, readiness.Condition) {
			assert.Equal(t, ready, readiness.Condition.Type)
		}
	})
}
