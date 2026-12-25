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
	"errors"

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// HistoryPruningPhase is the HistoryPruning housekeeping phase: it applies
// the execution retention policy to each running supervisor's history.
type HistoryPruningPhase struct {
	history *workspaceobj.HistoryRetention
}

// NewHistoryPruningPhaseParams are the dependencies of HistoryPruningPhase.
type NewHistoryPruningPhaseParams struct {
	// History prunes the finished process records of a supervisor.
	History *workspaceobj.HistoryRetention
}

// NewHistoryPruningPhase returns the constructor of HistoryPruningPhase.
func NewHistoryPruningPhase() func(params NewHistoryPruningPhaseParams) (*HistoryPruningPhase, error) {
	return func(params NewHistoryPruningPhaseParams) (*HistoryPruningPhase, error) {
		if params.History == nil {
			return nil, errors.New("the HistoryPruning phase needs History")
		}

		return &HistoryPruningPhase{
			history: params.History,
		}, nil
	}
}

// Act applies the execution retention policy to the history the
// running supervisor keeps.
func (p *HistoryPruningPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	raw := state.raw()

	if wait := p.history.Sync(state, raw, raw.Status.PodName, raw.Spec.ExecutionRetention); wait > 0 {
		// NOTICE: history is pruned on a schedule; the supervisor reports no
		// event when a record ages out.
		state.RequeueAt(state.Now().Add(wait))
	}

	return reconcilex.Observation{}, nil
}
