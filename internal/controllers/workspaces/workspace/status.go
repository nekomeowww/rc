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
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

func setWorkspaceCondition(
	ws *workspacesv1alpha1.Workspace,
	condType string,
	status metav1.ConditionStatus,
	generation int64,
	reason string,
	message string,
) {
	meta.SetStatusCondition(&ws.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: generation,
		Reason:             reason,
		Message:            message,
	})
}

func clearRunningAllocation(ws *workspacesv1alpha1.Workspace) {
	ws.Status.AllocatedResources = nil
	meta.RemoveStatusCondition(&ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionResourcesResizing)
}

// applyWorkspaceStatus mutates current.Status in memory so reconcilex.Scope
// commits the entire pass in one optimistic-locked status patch (or explicit
// Checkpoint before an irreversible side effect).
func applyWorkspaceStatus(
	current *workspacesv1alpha1.Workspace,
	observedGeneration int64,
	resolved *workspaceobj.ResolvedWorkspace,
	readyStatus metav1.ConditionStatus,
	reason string,
	message string,
	runtimePodName *string,
) {
	generation := observedGeneration
	if generation <= 0 {
		generation = current.Generation
	}

	current.Status.ObservedGeneration = generation
	if resolved != nil {
		current.Status.DataPlane = resolved.DataPlaneStatus
		workspaceobj.ApplyDockerStatus(current, resolved)
		workspaceobj.ApplyStorageArchiveStatus(current, resolved)
	}

	if current.Spec.OS == rcplatform.Darwin || rcplatform.IsHyperVVMPlacement(current.Spec.OS, current.Spec.NodeSelector, current.Spec.Tolerations) {
		current.Status.HomeVolumeClaimName = ""
		current.Status.HomeStorageCapacity = nil
	} else if resolved != nil && resolved.HomeClaimName != "" {
		current.Status.HomeVolumeClaimName = resolved.HomeClaimName
		if resolved.HomeStorageCapacity != nil {
			current.Status.HomeStorageCapacity = resolved.HomeStorageCapacity
		}
	}

	if resolved != nil {
		if current.Status.RuntimeImage == "" {
			current.Status.RuntimeImage = resolved.Image
		}

		current.Status.Environments = resolved.PinEnvironments(current)

		switch {
		case runtimePodName != nil:
			current.Status.RuntimePodName = *runtimePodName
			if *runtimePodName == "" {
				clearRunningAllocation(current)
			}
		case reason == workspaceobj.ReasonSuspended || reason == workspacesv1alpha1.WorkspaceReasonRuntimeMissing:
			current.Status.RuntimePodName = ""
			clearRunningAllocation(current)
		case reason == workspaceobj.ReasonReplacing:
			clearRunningAllocation(current)
		case readyStatus == metav1.ConditionTrue || slices.Contains([]string{workspaceobj.ReasonStarting, workspaceobj.ReasonNotReady, workspacesv1alpha1.WorkspaceReasonUnschedulable}, reason):
			if current.Status.RuntimePodName == "" {
				current.Status.RuntimePodName = current.Name
			}
		}

		workspaceobj.ApplyWorkspaceResizeStatus(current, resolved, generation)

		outdatedStatus, outdatedReason, outdatedMessage := metav1.ConditionFalse, "Current", "Workspace matches its source Environment revision"
		if resolved.Environment == "" {
			outdatedMessage = "Workspace uses its desired image"
		}

		switch {
		case resolved.Outdated:
			outdatedStatus, outdatedReason, outdatedMessage = metav1.ConditionTrue, "EnvironmentAdvanced", "Workspace uses an older Environment revision or image"
		case resolved.ImageChangePending():
			outdatedStatus, outdatedReason = metav1.ConditionTrue, workspacesv1alpha1.WorkspaceReasonImageChangePending
			outdatedMessage = fmt.Sprintf("Workspace moves to image %s at its next start", resolved.DesiredImage)
		case resolved.ManagerConfigOutdated:
			outdatedStatus, outdatedReason, outdatedMessage = metav1.ConditionTrue, workspaceobj.ReasonManagerConfigChanged, "Manager runtime defaults changed; updated settings apply at the next start"
		}

		setWorkspaceCondition(current, workspacesv1alpha1.WorkspaceConditionOutdated, outdatedStatus, generation, outdatedReason, outdatedMessage)
	}

	if readyStatus == metav1.ConditionTrue || reason == workspaceobj.ReasonSuspended {
		setWorkspaceCondition(current, workspacesv1alpha1.WorkspaceConditionDegraded, metav1.ConditionFalse, generation, reason, message)
	}

	if resolved != nil && resolved.StorageReady != nil {
		storage := *resolved.StorageReady
		storage.ObservedGeneration = generation
		meta.SetStatusCondition(&current.Status.Conditions, storage)
	}

	setWorkspaceCondition(current, workspacesv1alpha1.WorkspaceConditionReady, readyStatus, generation, reason, message)
}

// setDeletionBlockedCondition updates the DeletionBlocked condition on ws in
// place so Runner's deferred Scope.Flush patches it only on change.
func setDeletionBlockedCondition(ws *workspacesv1alpha1.Workspace, reason, message string) {
	if reason == "" {
		meta.RemoveStatusCondition(&ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked)
		return
	}

	setWorkspaceCondition(ws, workspacesv1alpha1.WorkspaceConditionDeletionBlocked, metav1.ConditionTrue, ws.Generation, reason, message)
}

// applyTerminalRuntimePlan records the real exit diagnosis on ws.Status in memory.
func applyTerminalRuntimePlan(ws *workspacesv1alpha1.Workspace, observedGeneration int64, plan *workspaceobj.TerminalRuntimePlan) {
	generation := observedGeneration
	if generation <= 0 {
		generation = ws.Generation
	}

	ws.Status.ObservedGeneration = generation
	// Ready carries the stable RuntimeTerminal reason; Degraded tells whether
	// the runtime completed or failed.
	setWorkspaceCondition(ws, workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionFalse, generation, workspacesv1alpha1.WorkspaceReasonRuntimeTerminal, plan.Message)
	setWorkspaceCondition(ws, workspacesv1alpha1.WorkspaceConditionDegraded, metav1.ConditionTrue, generation, plan.Reason, plan.Message)
}

func commitWarmPoolClaimStatus(
	ctx *workspaceContext,
	ws *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) func(podName, homeClaimName string, observedGeneration int64) error {
	return func(podName, homeClaimName string, observedGeneration int64) error {
		ws.Status.RuntimePodName = podName
		ws.Status.HomeVolumeClaimName = homeClaimName
		if ws.Status.RuntimeImage == "" && resolved != nil {
			ws.Status.RuntimeImage = resolved.Image
		}
		if observedGeneration > 0 {
			ws.Status.ObservedGeneration = observedGeneration
		}

		return ctx.Checkpoint()
	}
}
