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

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacesmodel "github.com/nekomeowww/rc/internal/models/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// ExecutorUseLeasesPhase is the ExecutorUseLeases housekeeping phase: it sweeps
// executor leases and wakes an idle-suspended Workspace a lease needs.
type ExecutorUseLeasesPhase struct{}

// NewExecutorUseLeasesPhaseParams are the dependencies of ExecutorUseLeasesPhase: it has none.
type NewExecutorUseLeasesPhaseParams struct{}

// NewExecutorUseLeasesPhase returns the constructor of ExecutorUseLeasesPhase.
func NewExecutorUseLeasesPhase() func(NewExecutorUseLeasesPhaseParams) (*ExecutorUseLeasesPhase, error) {
	return func(NewExecutorUseLeasesPhaseParams) (*ExecutorUseLeasesPhase, error) {
		return &ExecutorUseLeasesPhase{}, nil
	}
}

// Act sweeps expired executor leases and wakes a Workspace
// that an idle suspension stopped and an executor lease now needs. It runs
// before the Suspended phase, so a pass that wakes the Workspace does not
// first stop its runtime.
func (p *ExecutorUseLeasesPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw, now := state.raw(), state.Now()

	expired, leaseExpiry, err := workspacesmodel.FindExpiredExecutorLeases(state, state.Kube().Client(), raw, now)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	state.leaseExpiry = leaseExpiry

	if len(expired) > 0 {
		err = state.PatchObject(func(ws *workspacesv1alpha1.Workspace) { workspacesmodel.RemoveExecutorLeases(ws, expired) })
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("sweep executor leases: %w", err)
		}
	}

	if !leaseExpiry.IsZero() && workspacesmodel.CanWakeExecutor(raw) {
		// The lifecycle owner alone changes desiredState; the optimistic lock
		// serializes the wake against a concurrent suspension.
		err = state.PatchObject(func(ws *workspacesv1alpha1.Workspace) {
			ws.Spec.DesiredState = workspacesv1alpha1.WorkspaceDesiredStateRunning
			delete(ws.Annotations, workspacesmodel.IdleGenerationAnnotation)
		})
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("wake executor Workspace: %w", err)
		}

		state.woken = true
	}

	return reconcilex.Observation{}, nil
}
