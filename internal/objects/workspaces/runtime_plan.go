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
	"fmt"
	"strings"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
)

// TerminalRuntimePlan describes only terminal runtime diagnosis and replacement.
// The controller persists the diagnosis before cleaning mounts or deleting a Pod.
type TerminalRuntimePlan struct {
	Reason  string
	Message string
	Replace bool
}

// PlanTerminalRuntime returns nil for nonterminal Pods. A terminal runtime can
// be removed once executions bound to its UID have reached a terminal status;
// Pending, readiness, topology changes, and suspension stay in Reconcile.
func PlanTerminalRuntime(pod *corev1.Pod, boundActiveExec bool) *TerminalRuntimePlan {
	if !conditions.IsPodTerminal(pod) {
		return nil
	}

	plan := &TerminalRuntimePlan{Reason: "RuntimeFailed", Message: RuntimePodDiagnosis(pod), Replace: !boundActiveExec}
	if pod.Status.Phase == corev1.PodSucceeded {
		plan.Reason = "RuntimeCompleted"
	}

	if boundActiveExec {
		plan.Message += "; waiting for executions bound to this Pod UID to become Lost"
	}

	return plan
}

// moduleDiagnosisMessageLimit bounds the Module message in one diagnosis
// line.
const moduleDiagnosisMessageLimit = 256

// terminationDiagnosis renders a container's termination message for the
// diagnosis. rc-kube writes its Module table there: a non-zero exit with a
// cause becomes one line naming the required Module that ended the run, and
// any other table says nothing worth keeping. Other messages pass unchanged.
func terminationDiagnosis(terminated *corev1.ContainerStateTerminated) string {
	report, err := podmanifest.DecodeTerminationMessage(terminated.Message)
	if err != nil {
		return terminated.Message
	}

	if terminated.ExitCode == 0 || report.Cause == "" {
		return ""
	}

	cause, found := lo.Find(report.Modules, func(status podmanifest.ModuleStatus) bool { return status.Name == report.Cause })
	if !found {
		return "Module " + report.Cause + " ended the run"
	}

	line := fmt.Sprintf("Module %s is %s (%s)", cause.Name, cause.State, cause.Reason)
	if cause.Message == "" {
		return line
	}

	message := []rune(cause.Message)
	if len(message) > moduleDiagnosisMessageLimit {
		message = append(message[:moduleDiagnosisMessageLimit-3], []rune("...")...)
	}

	return line + ": " + string(message)
}

// RuntimePodDiagnosis retains node disruptions even when a graceful supervisor
// exit produces Succeeded with no Pod-level reason. No workload logs are copied
// into status; transcripts remain on home storage and Pod logs need a log sink.
func RuntimePodDiagnosis(pod *corev1.Pod) string {
	parts := []string{fmt.Sprintf("Pod %s (UID %s, node %s) phase=%s", pod.Name, pod.UID, pod.Spec.NodeName, pod.Status.Phase)}
	if pod.Status.Reason != "" || pod.Status.Message != "" {
		parts = append(parts, pod.Status.Reason+": "+pod.Status.Message)
	}

	for _, condition := range pod.Status.Conditions {
		if (condition.Type == corev1.DisruptionTarget && condition.Status == corev1.ConditionTrue) || (condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse) {
			parts = append(parts, condition.Reason+": "+condition.Message)
		}
	}

	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, status := range statuses {
			terminated := status.State.Terminated
			if terminated == nil {
				terminated = status.LastTerminationState.Terminated
			}

			if terminated != nil {
				parts = append(parts, fmt.Sprintf("container %s exitCode=%d signal=%d reason=%s finishedAt=%s: %s", status.Name, terminated.ExitCode, terminated.Signal, terminated.Reason, terminated.FinishedAt.UTC().Format(time.RFC3339), terminationDiagnosis(terminated)))
			}

			if waiting := status.State.Waiting; waiting != nil {
				parts = append(parts, status.Name+" "+waiting.Reason+": "+waiting.Message)
			}
		}
	}

	message := []rune(strings.Join(parts, "; "))
	// Leave room in the Condition message for cleanup progress appended by recovery.
	if len(message) > 8192 {
		return string(message[:8189]) + "..."
	}

	return string(message)
}
