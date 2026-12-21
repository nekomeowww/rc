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

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// suspendWorkspace tears down consumers even when storage admission has closed.
// Dependency availability is required to start a runtime, not to stop it.
func (r *WorkspaceReconciler) suspendWorkspace(ctx *workspaceContext, ws *workspace.Workspace, active bool) error {
	if active {
		return reconcilex.PermanentRejection("ActiveProcesses", "Workspace cannot suspend while processes are active")
	}

	removed, err := r.hotMounter.RemoveAll(ctx, ws.Raw, ws.RunnerImage())
	if err != nil {
		return err
	}
	if !removed {
		return reconcilex.RetryableRejection(workspaceobj.ReasonUnmounting, "Workspace Worktree mounts are stopping", workspaceobj.DefaultDependencyRequeue)
	}

	err = ws.LoadPodLive(ctx)
	if err != nil {
		return fmt.Errorf("get suspended Workspace runtime Pod: %w", err)
	}

	if ws.Pod != nil {
		return r.stopRuntimePodForSuspend(ctx, ws)
	}

	released, err := workspace.ReleaseAllClaims(ctx, ws.Raw, r.hotMounter, ws.RunnerImage())
	if err != nil {
		return err
	}
	if !released {
		return reconcilex.RetryableRejection(workspaceobj.ReasonUnmounting, "Workspace Worktree mounts are stopping", workspaceobj.DefaultDependencyRequeue)
	}

	return r.archiver().SyncSuspended(ctx, ws, statusCheckpoint(ctx, ws))
}

func (r *WorkspaceReconciler) stopRuntimePodForSuspend(ctx *workspaceContext, ws *workspace.Workspace) error {
	if !ws.PodOwned() {
		return reconcilex.PermanentRejection(workspaceobj.ReasonRuntimePodConflict, "A Pod with the Workspace runtime name exists but is not owned by this Workspace")
	}
	if !ws.Pod.DeletionTimestamp.IsZero() {
		// Owns(&corev1.Pod{}) wakes the Workspace when the Pod finishes terminating.
		return reconcilex.PermanentRejection(workspaceobj.ReasonStopping, "Workspace runtime Pod is stopping")
	}

	holdReady, err := r.archiver().EnsureHoldPodForSuspend(ctx, ws)
	if err != nil {
		return fmt.Errorf("ensure warm-suspend hold Pod before stopping runtime: %w", err)
	}
	if !holdReady {
		return reconcilex.RetryableRejection(
			workspaceobj.ReasonStopping,
			"Waiting for warm-suspend hold Pod to schedule before stopping runtime",
			workspaceobj.DefaultDependencyRequeue,
		)
	}

	err = ws.DeletePod(ctx)
	if err != nil {
		return fmt.Errorf("delete suspended Workspace runtime Pod: %w", err)
	}

	logf.FromContext(ctx).Info("Deleted Workspace runtime Pod", "name", ws.Pod.Name)

	// Owns(&corev1.Pod{}) wakes the Workspace when the Pod finishes terminating.
	return reconcilex.PermanentRejection(workspaceobj.ReasonStopping, "Workspace runtime Pod is stopping")
}
