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
	"k8s.io/apimachinery/pkg/types"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/executionretention"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// historyPruneTimeout bounds one call to the editor's supervisor.
//
// NOTICE: the supervisor runs in the editor Pod and can be slow or gone; a
// pass must not wait on it longer than a short request. History is
// diagnostic, so a call that times out is tried again on the next interval.
const historyPruneTimeout = 10 * time.Second

// pruneHistory sends spec.executionRetention to the running editor's
// supervisor at most once per HistoryPruneInterval. The supervisor owns its
// history; a stopped editor has nothing to prune.
func pruneHistory(pass *environmentPass) (reconcilex.Observation, error) {
	editor := pass.ownedEditor()
	if pass.r.History == nil || editor == nil || editor.Status.Phase != corev1.PodRunning || !editor.DeletionTimestamp.IsZero() {
		return reconcilex.Observation{}, nil
	}

	now := pass.Now()

	// NOTICE: the supervisor's history cannot be watched. Pruning runs once
	// per HistoryPruneInterval, so the next run is a deadline.
	if last, seen := pass.r.pruned.last(editor.UID); seen && now.Sub(last) < workspaceobj.HistoryPruneInterval {
		pass.RequeueAt(last.Add(workspaceobj.HistoryPruneInterval))
		return reconcilex.Observation{}, nil
	}

	platform, err := rcplatform.FromPod(editor)
	if err != nil {
		logf.FromContext(pass).Error(err, "Could not resolve runtime platform for history retention", "pod", editor.Name)
		return reconcilex.Observation{}, nil
	}

	ctx, cancel := context.WithTimeout(pass, historyPruneTimeout)
	defer cancel()

	env := pass.Object()

	err = pass.r.History.PruneHistory(ctx, platform.ProcessTarget(env.Namespace, editor.Name, workspaceobj.RuntimeContainerName), executionretention.Policy(env.Spec.ExecutionRetention))
	if err != nil {
		logf.FromContext(pass).Error(err, "Could not prune process history", "pod", editor.Name)
	}

	pass.r.pruned.record(editor.UID, now)
	pass.RequeueAt(now.Add(workspaceobj.HistoryPruneInterval))

	return reconcilex.Observation{}, nil
}

// last returns when the editor Pod uid was last pruned.
func (c *historyClock) last(uid types.UID) (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	at, ok := c.pruned[uid]

	return at, ok
}

// record remembers that the editor Pod uid was pruned at now, and forgets
// replaced editors, whose entries age out instead of accumulating.
//
// TODO: the clock lives in memory, so a manager restart prunes each running
// editor once more. Persist it in status if that extra prune ever matters
// (a later change persists the Workspace retention clocks,
// which, unlike this one, delete or suspend).
func (c *historyClock) record(uid types.UID, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.pruned == nil {
		c.pruned = make(map[types.UID]time.Time)
	}

	for other, at := range c.pruned {
		if now.Sub(at) > 2*workspaceobj.HistoryPruneInterval {
			delete(c.pruned, other)
		}
	}

	c.pruned[uid] = now
}
