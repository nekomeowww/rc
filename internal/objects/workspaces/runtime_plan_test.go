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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

const runtimePlanPodName = "runtime"

func TestTerminalRuntimePlanIgnoresOtherStates(t *testing.T) {
	t.Parallel()

	require.Nil(t, PlanTerminalRuntime(nil, false))

	for _, phase := range []corev1.PodPhase{"", corev1.PodPending, corev1.PodRunning, corev1.PodUnknown} {
		pod := &corev1.Pod{Status: corev1.PodStatus{Phase: phase}}
		require.Nil(t, PlanTerminalRuntime(pod, false), "nonterminal lifecycle stays in Reconcile")
	}
}

func TestTerminalRuntimePlanWaitsForBoundExecutions(t *testing.T) {
	t.Parallel()

	pod := &corev1.Pod{Name: runtimePlanPodName, UID: "first", Status: corev1.PodStatus{Phase: corev1.PodFailed}}
	before := pod.DeepCopy()
	plan := PlanTerminalRuntime(pod, true)
	require.False(t, plan.Replace)
	require.Equal(t, "RuntimeFailed", plan.Reason)
	require.Contains(t, plan.Message, "waiting for executions")
	require.True(t, PlanTerminalRuntime(pod, false).Replace)
	require.Equal(t, before, pod, "planning must not mutate API observations")
}

func TestRuntimeDiagnosisRetainsGracefulEvictionAndInitializerExit(t *testing.T) {
	t.Parallel()

	pod := &corev1.Pod{
		Name: runtimePlanPodName, UID: "uid",
		Spec: corev1.PodSpec{NodeName: "disk-pressure-node"},
		Status: corev1.PodStatus{
			Phase:             corev1.PodSucceeded,
			Conditions:        []corev1.PodCondition{{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue, Reason: "TerminationByKubelet", Message: "ephemeral-storage exhausted"}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: RuntimeContainerName, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0}}}},
		},
	}
	plan := PlanTerminalRuntime(pod, false)
	require.Equal(t, "RuntimeCompleted", plan.Reason)
	require.Contains(t, plan.Message, "TerminationByKubelet")
	require.Contains(t, plan.Message, "ephemeral-storage")
	require.Contains(t, plan.Message, "exitCode=0")
	require.Contains(t, plan.Message, "disk-pressure-node")

	pod.Status.Phase = corev1.PodFailed
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "initialize", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", ExitCode: 17}}}}
	plan = PlanTerminalRuntime(pod, false)
	require.True(t, plan.Replace, "terminal initialization failure also gets recovery")
	require.Contains(t, plan.Message, "initialize exitCode=17")
}

func TestWorkspaceInitializationFailureReportsCrashLoopExit(t *testing.T) {
	t.Parallel()

	pod := &corev1.Pod{Status: corev1.PodStatus{InitContainerStatuses: []corev1.ContainerStatus{{
		Name: testInitializerName,
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
			Reason: testCrashLoopBackOffReason,
		}},
		LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 17}},
	}}}}
	reason, message := WorkspaceInitializationFailure(pod)
	assert.Equal(t, "InitializationFailed", reason)
	assert.Contains(t, message, testInitializerName)
	assert.Contains(t, message, "17")
}

func TestRuntimePodDiagnosisModuleTable(t *testing.T) {
	t.Parallel()

	failed := &podmanifest.ModuleReport{
		Cause: "dataplane-identity",
		Modules: []podmanifest.ModuleStatus{
			{Name: "dataplane-identity", State: podmanifest.ModuleFailed, Reason: podmanifest.ReasonStartFailed, Message: "fetch X.509 SVID: context deadline exceeded"},
			{Name: "supervisor", State: podmanifest.ModuleUnavailable, Reason: podmanifest.ReasonDependencyUnavailable, Message: "not started"},
		},
	}
	clean := &podmanifest.ModuleReport{
		Modules: []podmanifest.ModuleStatus{{Name: "supervisor", State: podmanifest.ModuleRunning}},
	}

	diagnose := func(exitCode int32, message string) string {
		return RuntimePodDiagnosis(&corev1.Pod{
			Name: runtimePlanPodName,
			Status: corev1.PodStatus{
				Phase: corev1.PodFailed,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name:  RuntimeContainerName,
					State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: exitCode, Message: message}},
				}},
			},
		})
	}

	t.Run("names the required Module that ended the run", func(t *testing.T) {
		t.Parallel()

		diagnosis := diagnose(2, string(failed.EncodeTerminationMessage()))
		assert.Contains(t, diagnosis, "exitCode=2")
		assert.Contains(t, diagnosis, ": Module dataplane-identity is Failed (StartFailed): fetch X.509 SVID: context deadline exceeded")
		assert.NotContains(t, diagnosis, `"v":1`, "the raw table does not reach the condition")
		assert.NotContains(t, diagnosis, "supervisor")
	})

	t.Run("ignores the table of a clean exit", func(t *testing.T) {
		t.Parallel()

		diagnosis := diagnose(0, string(clean.EncodeTerminationMessage()))
		assert.Contains(t, diagnosis, "exitCode=0")
		assert.NotContains(t, diagnosis, `"v":1`)
		assert.NotContains(t, diagnosis, "supervisor")
	})

	t.Run("ignores a table without a cause", func(t *testing.T) {
		t.Parallel()

		diagnosis := diagnose(137, string(clean.EncodeTerminationMessage()))
		assert.Contains(t, diagnosis, "exitCode=137")
		assert.NotContains(t, diagnosis, `"v":1`)
	})

	t.Run("keeps a message that is not a Module table", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, diagnose(1, "panic: runtime error"), "exitCode=1 signal=0 reason= finishedAt=")
		assert.Contains(t, diagnose(1, "panic: runtime error"), ": panic: runtime error")
	})
}
