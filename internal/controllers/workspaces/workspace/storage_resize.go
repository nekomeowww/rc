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
		return resizingObservation(plan.StorageResizing, "Workspace home volume matches the requested size"), nil
	}

	return resizingObservation(state.recordedCondition(workspacesv1alpha1.WorkspaceConditionStorageResizing), "Workspace home volume matches the requested size"), nil
}
