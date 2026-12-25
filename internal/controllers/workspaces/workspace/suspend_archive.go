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
	"fmt"
	"slices"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	reasonRunning = "Running"

	suspendedMessage = "Workspace runtime is suspended"
)

// suspendTransitionReasons are the reasons of a Workspace that is still
// stopping. The others mean the runtime is gone and the Workspace is
// suspended, archived or not.
var suspendTransitionReasons = []string{
	workspaceobj.ReasonStopping,
	workspaceobj.ReasonUnmounting,
	workspaceobj.ReasonProvisioning,
	workspaceobj.ReasonRuntimePodConflict,
	string(workspacesv1alpha1.WorkspaceReasonActiveProcesses),
	string(workspacesv1alpha1.WorkspaceReasonSnapshotUnavailable),
	string(workspacesv1alpha1.WorkspaceReasonRestoreConflict),
}

// SuspendedPhase owns Suspended: it stops the runtime and archives the
// Home when desiredState is Suspended.
type SuspendedPhase struct {
	archiver   *workspace.Archiver
	hotMounter *workspace.HotMounter
}

// NewSuspendedPhaseParams are the dependencies of SuspendedPhase.
type NewSuspendedPhaseParams struct {
	// Archiver restores, archives, and cleans up the Home.
	Archiver *workspace.Archiver

	// HotMounter runs the Worktree hot-mount helper Pods.
	HotMounter *workspace.HotMounter
}

// NewSuspendedPhase returns the constructor of SuspendedPhase.
func NewSuspendedPhase() func(params NewSuspendedPhaseParams) (*SuspendedPhase, error) {
	return func(params NewSuspendedPhaseParams) (*SuspendedPhase, error) {
		if params.Archiver == nil {
			return nil, errors.New("the Suspended phase needs Archiver")
		}

		if params.HotMounter == nil {
			return nil, errors.New("the Suspended phase needs HotMounter")
		}

		return &SuspendedPhase{
			archiver:   params.Archiver,
			hotMounter: params.HotMounter,
		}, nil
	}
}

// Observe reports, from the cache, whether the Workspace runs or is
// stopping. Act reports the final state once the runtime is gone.
func (p *SuspendedPhase) Observe(state *workspaceState) (reconcilex.Observation, error) {
	if !state.ws.DesiredSuspended() {
		return reconcilex.Healthy(reasonRunning, "Workspace is not suspended"), nil
	}

	if state.active() {
		return reconcilex.Unknown(workspacesv1alpha1.WorkspaceReasonActiveProcesses, "Workspace cannot suspend while processes are active"), nil
	}

	return reconcilex.Unknown(workspaceobj.ReasonStopping, "Workspace runtime is stopping"), nil
}

// Act stops the runtime Pod and its mounts, releases the mount
// reservations, and advances the archive. It runs whatever the dependencies
// report: they are needed to start a runtime, not to stop one.
func (p *SuspendedPhase) Act(state *workspaceState) (reconcilex.Observation, error) {
	ws := state.ws
	if !ws.DesiredSuspended() || state.active() || ws.Plan == nil {
		return reconcilex.Observation{}, nil
	}

	if volumeclaim.IsTerminating(state.homeErr) {
		return p.releaseTerminatingHome(state)
	}

	hasHotMounts, err := workspace.HasHotMountPods(state, state.Kube().Client(), ws.Raw)
	if err != nil {
		return reconcilex.Observation{}, err
	}

	if hasHotMounts {
		removed, err := p.hotMounter.RemoveAll(state, childAccess{state.workspacePass}, state.Kube().LiveReader(), ws.Raw, ws.RunnerImage())
		if err != nil {
			return reconcilex.Observation{}, err
		}

		if !removed {
			return reconcilex.Unknown(workspaceobj.ReasonUnmounting, "Workspace Worktree mounts are stopping"), nil
		}
	}

	if ws.Pod != nil {
		return p.stopRuntimePod(state)
	}

	released, err := state.releaseClaims(p.hotMounter)
	if err != nil || !released {
		return reconcilex.Unknown(workspaceobj.ReasonUnmounting, "Workspace Worktree mounts are stopping"), err
	}

	err = p.archiver.SyncSuspended(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
	state.publishArchive()

	if err == nil {
		return reconcilex.Unhealthy(workspaceobj.ReasonSuspended, suspendedMessage), nil
	}

	blocker, ok := conditions.AsBlockedError(err)
	if !ok {
		return state.blocked(err)
	}

	if blocker.RetryAfter > 0 {
		// NOTICE: the blocker names its own deadline (for example a snapshot
		// or archive backoff) because what it waits on is not watched here.
		state.RequeueAt(state.Now().Add(blocker.RetryAfter))
	}

	if slices.Contains(suspendTransitionReasons, blocker.Reason) {
		return reconcilex.Unknown(blocker.Reason, "%s", blocker.Message), nil
	}

	// Suspended=True: the runtime is gone, and the reason says where the
	// archive is.
	return reconcilex.Unhealthy(blocker.Reason, "%s", blocker.Message), nil
}

func (p *SuspendedPhase) stopRuntimePod(state *workspaceState) (reconcilex.Observation, error) {
	ws := state.ws

	if !state.podOwned() {
		return reconcilex.Unknown(workspaceobj.ReasonRuntimePodConflict, "A Pod with the Workspace runtime name exists but is not owned by this Workspace"), nil
	}

	if !ws.Pod.DeletionTimestamp.IsZero() {
		// The Pod watch wakes the Workspace when the Pod finishes terminating.
		return reconcilex.Unknown(workspaceobj.ReasonStopping, "Workspace runtime Pod is stopping"), nil
	}

	holdReady, holdDeadline, err := p.archiver.EnsureHoldPodForSuspend(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("ensure warm-suspend hold Pod before stopping runtime: %w", err)
	}

	if !holdReady {
		// NOTICE: the hold Pod scheduling timeout is a deadline. A hold Pod
		// that stays Pending without a PodScheduled condition makes no event.
		if holdDeadline > 0 {
			state.RequeueAt(state.Now().Add(holdDeadline))
		}

		return reconcilex.Unknown(workspaceobj.ReasonStopping, "Waiting for warm-suspend hold Pod to schedule before stopping runtime"), nil
	}

	err = state.deletePod(ws.Pod)
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("delete suspended Workspace runtime Pod: %w", err)
	}

	logf.FromContext(state).Info("Deleted Workspace runtime Pod", "name", ws.Pod.Name)

	return reconcilex.Unknown(workspaceobj.ReasonStopping, "Workspace runtime Pod is stopping"), nil
}

// releaseClaims releases the Worktree and Repository mount reservations once
// the runtime Pod is gone, and clears status.podName. It does nothing, and
// makes no live read, when the Workspace has no Pod recorded and the cache
// shows no Worktree or Repository it holds. Holds are found through
// WorktreeHolderIndex and RepositoryHolderIndex, so a hold admitted for a
// Pod that was never created is released too, on the pass its Worktree or
// Lease event starts.
func (s *workspaceState) releaseClaims(mounter *workspace.HotMounter) (bool, error) {
	raw := s.raw()

	held, err := workspace.FindHeldWorktrees(s, s.Kube().Client(), raw)
	if err != nil {
		return false, err
	}

	leases, err := workspace.FindHeldRepositoryLeases(s, s.Kube().Client(), raw)
	if err != nil {
		return false, err
	}

	if raw.Status.PodName == "" && len(held) == 0 && len(leases) == 0 {
		return true, nil
	}

	released, err := workspace.ReleaseAllClaims(s, s.Kube().Client(), s.Kube().LiveReader(), raw, mounter, childAccess{s.workspacePass}, s.cfg.HotMountImage)
	if err != nil || !released {
		return false, err
	}

	raw.Status.PodName = ""
	raw.Status.AllocatedResources = nil

	return true, nil
}

// releaseTerminatingHome tears down the runtime and archive helper Pods of a
// suspended Workspace whose Home PVC is already Terminating, which breaks the
// pvc-protection deadlock between the claim and its consumers.
func (p *SuspendedPhase) releaseTerminatingHome(state *workspaceState) (reconcilex.Observation, error) {
	ws := state.ws

	if state.podOwned() && ws.Pod.DeletionTimestamp.IsZero() {
		err := state.deletePod(ws.Pod)
		if err != nil {
			return reconcilex.Observation{}, fmt.Errorf("delete Workspace runtime Pod holding terminating home PVC: %w", err)
		}

		logf.FromContext(state).Info("Deleted Workspace runtime Pod holding terminating home PVC", "name", ws.Pod.Name)
	}

	archived, err := p.archiver.CleanupForTerminatingHome(state, state.Kube().Client(), state.Kube().LiveReader(), ws)
	state.publishArchive()

	if err != nil {
		return state.blocked(err)
	}

	if archived {
		return reconcilex.Unhealthy(workspaceobj.ReasonSuspended, "%s", ws.ArchivedHomeStatusMessage()), nil
	}

	// The terminating Home is why the Workspace cannot settle, so Ready names
	// it rather than a plain Stopping.
	return reconcilex.Unknown(workspacesv1alpha1.ReasonVolumeClaimConflict, "%s", state.homeErr.Error()), nil
}

// publishArchive records the archive state the archiver planned.
func (s *workspaceState) publishArchive() {
	workspaceobj.ApplyStorageArchiveStatus(s.raw(), s.ws.Plan)
}
