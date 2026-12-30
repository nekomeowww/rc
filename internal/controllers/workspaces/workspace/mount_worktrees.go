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

	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/samber/lo"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	reasonMounted = "Mounted"
	// messageStaticWorktreeMounts explains MountsReady of a Linux Workspace
	// without the hot-mount bus, so an operator sees why a mount change
	// replaces the Pod.
	messageStaticWorktreeMounts = "Hot mounts are off for this runtime or in the manager config (runtime.hotMounts), so Worktree mounts are static Pod volumes"
)

// MountsPhase owns MountsReady: the Worktree hot mounts of a running
// Linux runtime.
type MountsPhase struct {
	hotMounter *workspace.HotMounter
}

// NewMountsPhaseParams are the dependencies of MountsPhase.
type NewMountsPhaseParams struct {
	// HotMounter converges the Worktree hot mounts and their carrier Pods.
	HotMounter *workspace.HotMounter
}

// NewMountsPhase returns the constructor of MountsPhase.
func NewMountsPhase() func(params NewMountsPhaseParams) (*MountsPhase, error) {
	return func(params NewMountsPhaseParams) (*MountsPhase, error) {
		if params.HotMounter == nil {
			return nil, errors.New("the MountsReady phase needs HotMounter")
		}

		return &MountsPhase{
			hotMounter: params.HotMounter,
		}, nil
	}
}

// Observe reports the Worktree hot mounts from the cached runtime Pod: the
// desired-mount annotation and the mount conditions rc-node writes on it.
// Only a running Linux runtime has them.
func (p *MountsPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	if !state.planned {
		// ADR 0016 Hold: without a plan, the cached runtime Pod still shows
		// whether the Worktree mounts of the spec are attached. A Pod that
		// shows anything else needs the plan, which Act has, to say why.
		if state.homeObserved && !hasLinuxWorktreeMounts(state) {
			return reconcilex.Healthy(reasonMounted, "Workspace has no hot Worktree mounts"), nil
		}

		if state.homeObserved && workspaceobj.ObserveHotMountsByName(state.ws.Pod, linuxWorktreeMountNames(state)) {
			return reconcilex.Healthy(reasonMounted, "Worktree mounts are ready"), nil
		}

		return reconcilex.Unknown(reconcilex.ReasonBlocked, "Waiting for the Workspace plan"), nil
	}

	if !state.ws.Plan.HotMountsEnabled() {
		// Without the bus, the Worktree mounts are static Pod volumes that
		// kubelet sets up with the Pod, and a mount change replaces the Pod.
		if hasLinuxWorktreeMounts(state) {
			return reconcilex.Healthy(reasonMounted, messageStaticWorktreeMounts), nil
		}

		return reconcilex.Healthy(reasonMounted, "Workspace has no hot Worktree mounts"), nil
	}

	blocked := workspaceobj.ObserveHotMounts(state.ws.Pod, state.ws.Plan.HotMounts, state.active())
	if blocked == nil {
		if len(state.ws.Plan.HotMounts) == 0 {
			return reconcilex.Healthy(reasonMounted, "Workspace has no hot Worktree mounts"), nil
		}

		return reconcilex.Healthy(reasonMounted, "Worktree mounts are ready"), nil
	}

	return reconcilex.Unknown(blocked.Reason, "%s", blocked.Message), nil
}

// Act admits the Worktree mounts, writes the desired hot mounts on the
// runtime Pod, converges the hot-mount carrier Pods, and releases Worktrees
// the Workspace no longer mounts.
func (p *MountsPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	if !state.ws.IsLinux() {
		return reconcilex.Observation{}, nil
	}

	err := state.ws.SyncLinuxHotMounts(state, state.Kube().Client(), state.Kube().LiveReader(), p.hotMounter, childAccess{state.workspacePass}, state.active())
	if err != nil {
		return state.blocked(err)
	}

	if !state.ws.Plan.HotMountsEnabled() && hasLinuxWorktreeMounts(state) {
		return reconcilex.Healthy(reasonMounted, messageStaticWorktreeMounts), nil
	}

	return reconcilex.Healthy(reasonMounted, "Worktree mounts are ready"), nil
}

// hasLinuxWorktreeMounts reports whether the spec mounts a Worktree on a
// Linux runtime, where Worktree mounts may be hot.
func hasLinuxWorktreeMounts(state *workspaceState) bool {
	return state.ws.IsLinux() && lo.ContainsBy(state.raw().Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount) bool {
		return mount.WorktreeRef != nil
	})
}

// linuxWorktreeMountNames returns the names of the Worktree mounts of the
// spec.
func linuxWorktreeMountNames(state *workspaceState) []string {
	return lo.FilterMap(state.raw().Spec.Mounts, func(mount workspacesv1alpha1.WorkspaceMount, _ int) (string, bool) {
		return mount.Name, mount.WorktreeRef != nil
	})
}
