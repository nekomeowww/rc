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

package environmentctrl

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// historyPruneTimeout bounds one call to the editor's supervisor.
//
// NOTICE: the supervisor runs in the editor Pod and can be slow or gone; a
// pass must not wait on it longer than a short request. History is
// diagnostic, so a call that times out is tried again on the next interval.
const historyPruneTimeout = 10 * time.Second

// PruneHistoryPhase applies spec.executionRetention to the editor's supervisor.
type PruneHistoryPhase struct {
	history workspaceobj.HistoryPruner
}

// NewPruneHistoryPhaseParams are the dependencies of PruneHistoryPhase.
type NewPruneHistoryPhaseParams struct {
	// History prunes the editor supervisor's finished process records. Nil
	// disables history retention.
	History workspaceobj.HistoryPruner
}

// NewPruneHistoryPhase returns the constructor of PruneHistoryPhase.
func NewPruneHistoryPhase() func(params NewPruneHistoryPhaseParams) (*PruneHistoryPhase, error) {
	return func(params NewPruneHistoryPhaseParams) (*PruneHistoryPhase, error) {
		return &PruneHistoryPhase{
			history: params.History,
		}, nil
	}
}

// Act sends spec.executionRetention to the running editor's
// supervisor at most once per HistoryPruneInterval. The supervisor owns its
// history; a stopped editor has nothing to prune.
func (p *PruneHistoryPhase) Act(pass *environmentPass) (reconcilex.Observation, error) {
	editor := pass.ownedEditor()
	if p.history == nil || editor == nil || editor.Status.Phase != corev1.PodRunning || !editor.DeletionTimestamp.IsZero() {
		return reconcilex.Observation{}, nil
	}

	now := pass.Now()
	env := pass.Object()

	// NOTICE: the supervisor's history cannot be watched. Pruning runs once
	// per HistoryPruneInterval, so the next run is a deadline. The clock is in
	// status so a manager restart does not prune again; an editor created
	// after the last prune has not been pruned yet.
	if last := env.Status.LastHistoryPruneTime; last != nil && !last.Before(&editor.CreationTimestamp) && now.Sub(last.Time) < workspaceobj.HistoryPruneInterval {
		pass.RequeueAt(last.Add(workspaceobj.HistoryPruneInterval))
		return reconcilex.Observation{}, nil
	}

	ctx, cancel := context.WithTimeout(pass, historyPruneTimeout)
	defer cancel()

	// A failed or skipped call is retried on the next interval rather than in
	// a tight loop: history is diagnostic.
	workspaceobj.PruneSupervisorHistory(ctx, p.history, env, editor, env.Spec.ExecutionRetention)

	env.Status.LastHistoryPruneTime = &metav1.Time{Time: now}
	pass.RequeueAt(now.Add(workspaceobj.HistoryPruneInterval))

	return reconcilex.Observation{}, nil
}
