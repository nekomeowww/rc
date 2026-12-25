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
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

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

func (s *workspaceState) recordedOrHealthy(condType, healthyMessage string) reconcilex.Observation {
	if recorded := s.recordedCondition(condType); recorded != nil {
		return observationOf(recorded, false, recorded.Reason, recorded.Message)
	}

	return reconcilex.Healthy(reasonNotResizing, "%s", healthyMessage)
}
