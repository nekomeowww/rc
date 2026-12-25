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
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// IdleClockPhase is the IdleClock housekeeping phase: it keeps
// status.lastExecutionCompletedAt, the idle clock.
type IdleClockPhase struct{}

// NewIdleClockPhaseParams are the dependencies of IdleClockPhase: it has none.
type NewIdleClockPhaseParams struct{}

// NewIdleClockPhase returns the constructor of IdleClockPhase.
func NewIdleClockPhase() func(NewIdleClockPhaseParams) (*IdleClockPhase, error) {
	return func(NewIdleClockPhaseParams) (*IdleClockPhase, error) {
		return &IdleClockPhase{}, nil
	}
}

// Act records the latest completion of the Workspace's
// executions as its idle clock, status.lastExecutionCompletedAt. The cache
// keeps a deleting WorkspaceExec until its finalizer sees this record, so
// the clock survives the deletion of the execution history it came from.
// This controller is the only writer of the field (ADR 0017).
func (p *IdleClockPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw := state.raw()

	latest := state.processes.LastCompletion
	if latest != nil && !latest.Equal(raw.Status.LastExecutionCompletedAt) {
		raw.Status.LastExecutionCompletedAt = latest.DeepCopy()
	}

	return reconcilex.Observation{}, nil
}
