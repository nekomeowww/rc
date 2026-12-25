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
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	reasonCurrent             = "Current"
	reasonEnvironmentAdvanced = "EnvironmentAdvanced"
	reasonNotResizing         = "NotResizing"
)

// OutdatedPhase owns Outdated: whether the runtime Pod runs an older plan.
type OutdatedPhase struct{}

// NewOutdatedPhaseParams are the dependencies of OutdatedPhase: it has none.
type NewOutdatedPhaseParams struct{}

// NewOutdatedPhase returns the constructor of OutdatedPhase.
func NewOutdatedPhase() func(NewOutdatedPhaseParams) (*OutdatedPhase, error) {
	return func(NewOutdatedPhaseParams) (*OutdatedPhase, error) {
		return &OutdatedPhase{}, nil
	}
}

// Observe reports whether the runtime Pod runs an older plan than
// the Workspace resolves to now. An Outdated Workspace keeps its Pod; the
// difference applies at its next start, or when the update policy replaces
// it.
func (p *OutdatedPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	if !state.planned {
		if recorded := state.recordedCondition(workspacesv1alpha1.WorkspaceConditionOutdated); recorded != nil {
			return observationOf(recorded, false, recorded.Reason, recorded.Message), nil
		}

		return reconcilex.Unknown(reconcilex.ReasonNotObserved, "Waiting for the Workspace plan"), nil
	}

	plan := state.ws.Plan
	decision := state.decision()

	switch {
	case decision != nil && decision.Outdated():
		policy := "is replaced when no process is active"
		if decision.Action == runtimedefinition.ActionPin {
			policy = "keeps running until it is recreated for another reason"
		}

		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced,
			"Workspace runtime Pod runs an older runtime plan than %s; the Pod %s", appliedName(decision.Runtime()), policy), nil

	case state.pendingReplacement != "":
		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonPlanChangePending,
			"Workspace %s changed; the runtime Pod is replaced when no process is active", state.pendingReplacement), nil

	case plan.Outdated:
		return reconcilex.Unhealthy(reasonEnvironmentAdvanced, "Workspace uses an older Environment revision or image"), nil

	case plan.ImageChangePending():
		return reconcilex.Unhealthy(workspacesv1alpha1.WorkspaceReasonImageChangePending, "Workspace moves to image %s at its next start", plan.DesiredImage), nil

	case plan.Environment == "":
		return reconcilex.Healthy(reasonCurrent, "Workspace uses its desired image"), nil

	default:
		return reconcilex.Healthy(reasonCurrent, "Workspace matches its source Environment revision"), nil
	}
}

// ResourcesResizingPhase owns ResourcesResizing: an in-place resize of the
// runtime Pod.
type ResourcesResizingPhase struct{}

// NewResourcesResizingPhaseParams are the dependencies of ResourcesResizingPhase: it has none.
type NewResourcesResizingPhaseParams struct{}

// NewResourcesResizingPhase returns the constructor of ResourcesResizingPhase.
func NewResourcesResizingPhase() func(NewResourcesResizingPhaseParams) (*ResourcesResizingPhase, error) {
	return func(NewResourcesResizingPhaseParams) (*ResourcesResizingPhase, error) {
		return &ResourcesResizingPhase{}, nil
	}
}

// Observe reports an in-place resize of the runtime Pod and
// records status.allocatedResources. Only a pass that synced the Pod
// resources knows them; another pass repeats the recorded condition.
func (p *ResourcesResizingPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	raw, plan := state.raw(), state.ws.Plan

	switch {
	case state.ws.Pod == nil:
		raw.Status.AllocatedResources = nil
		return reconcilex.Healthy(reasonNotResizing, "Workspace has no runtime Pod"), nil

	case plan != nil && plan.ResourcesResizingChecked:
		raw.Status.AllocatedResources = plan.AllocatedResources
		return observationOf(plan.ResourcesResizing, false, reasonNotResizing, "Workspace runtime Pod resources match the spec"), nil
	}

	return state.recordedOrHealthy(workspacesv1alpha1.WorkspaceConditionResourcesResizing, "Workspace runtime Pod resources match the spec"), nil
}

// StorageResizingPhase owns StorageResizing: an online expansion of the Home
// PVC.
type StorageResizingPhase struct{}

// NewStorageResizingPhaseParams are the dependencies of StorageResizingPhase: it has none.
type NewStorageResizingPhaseParams struct{}

// NewStorageResizingPhase returns the constructor of StorageResizingPhase.
func NewStorageResizingPhase() func(NewStorageResizingPhaseParams) (*StorageResizingPhase, error) {
	return func(NewStorageResizingPhaseParams) (*StorageResizingPhase, error) {
		return &StorageResizingPhase{}, nil
	}
}

// Observe reports an online expansion of the Home PVC.
func (p *StorageResizingPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	plan := state.ws.Plan
	if plan != nil && plan.StorageResizingEvaluated {
		return observationOf(plan.StorageResizing, false, reasonNotResizing, "Workspace home volume matches the requested size"), nil
	}

	return state.recordedOrHealthy(workspacesv1alpha1.WorkspaceConditionStorageResizing, "Workspace home volume matches the requested size"), nil
}

func (s *workspaceState) recordedOrHealthy(condType, healthyMessage string) reconcilex.Observation {
	if recorded := s.recordedCondition(condType); recorded != nil {
		return observationOf(recorded, false, recorded.Reason, recorded.Message)
	}

	return reconcilex.Healthy(reasonNotResizing, "%s", healthyMessage)
}
