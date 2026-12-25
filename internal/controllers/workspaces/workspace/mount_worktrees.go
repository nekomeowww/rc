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

const reasonMounted = "Mounted"

// MountsPhase owns MountsReady: the Worktree hot mounts of a running
// Linux runtime.
type MountsPhase struct {
	hotMounter *workspace.HotMounter
}

// NewMountsPhaseParams are the dependencies of MountsPhase.
type NewMountsPhaseParams struct {
	// HotMounter runs the Worktree hot-mount helper Pods.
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

// Observe reports the Worktree hot mounts. Only a running Linux
// runtime has them; Act reports their state once the runtime is
// ready.
func (p *MountsPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	if !state.planned {
		// ADR 0016 Hold: without a plan, a Workspace whose spec mounts no
		// Worktree on Linux still has no hot mounts to report.
		//
		// TODO: a held Workspace with hot Worktree mounts reports Blocked,
		// because only Act, which needs RuntimeResolved, checks the
		// helper Pods. Unlock with an observe-only hot-mount check from the
		// cache.
		if state.homeObserved && !hasLinuxWorktreeMounts(state) {
			return reconcilex.Healthy(reasonMounted, "Workspace has no hot Worktree mounts"), nil
		}

		return reconcilex.Unknown(reconcilex.ReasonBlocked, "Waiting for the Workspace plan"), nil
	}

	if !state.ws.IsLinux() || len(state.ws.Plan.HotMounts) == 0 {
		return reconcilex.Healthy(reasonMounted, "Workspace has no hot Worktree mounts"), nil
	}

	return reconcilex.Unknown(workspaceobj.ReasonMounting, "Hot Worktree mounts are starting"), nil
}

// Act admits the Worktree mounts, converges the hot-mount helper Pods,
// and releases Worktrees the Workspace no longer mounts.
func (p *MountsPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	if !state.ws.IsLinux() {
		return reconcilex.Observation{}, nil
	}

	err := state.ws.SyncLinuxHotMounts(state, state.Kube().Client(), state.Kube().LiveReader(), p.hotMounter, childAccess{state.workspacePass}, state.active())
	if err != nil {
		return state.blocked(err)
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
