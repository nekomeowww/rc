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

package needypod

import (
	"time"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// DaemonGrace keeps the daemon running after the last Actor ended, so its
// run's logs and report can be read. They are lost when the daemon stops
// unless its state is on a volume.
const DaemonGrace = 10 * time.Minute

// DaemonDemand is what a namespace needs from its needy daemon.
type DaemonDemand struct {
	// Executors are the namespace's executor Workspaces, in input order.
	Executors []workspacesv1alpha1.Workspace
	// Live is true while an Actor needs the daemon.
	Live bool
	// ScaleDownAt is when the daemon may scale to zero, if nothing else keeps
	// it. It is zero when no grace is running.
	ScaleDownAt time.Time
}

// NewDaemonDemand decides what a namespace needs from needy, from its
// Workspaces and Actors at now.
func NewDaemonDemand(workspaces []workspacesv1alpha1.Workspace, actors []workspacesv1alpha1.Actor, now time.Time) DaemonDemand {
	var demand DaemonDemand

	for _, workspace := range workspaces {
		if workspace.DeletionTimestamp == nil && workspace.Spec.Needy != nil && workspace.Spec.Needy.Executor != nil {
			demand.Executors = append(demand.Executors, workspace)
		}
	}

	for i := range actors {
		actor := &actors[i]
		if ActorNeedsDaemon(actor) {
			demand.Live = true
			continue
		}

		if actor.Status.CompletedAt == nil {
			continue
		}

		until := actor.Status.CompletedAt.Add(DaemonGrace)
		if !until.After(now) {
			continue
		}

		demand.Live = true
		if until.After(demand.ScaleDownAt) {
			demand.ScaleDownAt = until
		}
	}

	return demand
}

// ShouldExist reports whether the namespace needs a daemon at all.
func (d DaemonDemand) ShouldExist() bool {
	return len(d.Executors) > 0 || d.Live
}

// DesiredReplicas is the daemon Deployment's replica count.
func (d DaemonDemand) DesiredReplicas() int32 {
	if d.ShouldExist() {
		return 1
	}

	return 0
}
