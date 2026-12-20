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

package workspace

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	wsdomain "github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func (r *WorkspaceReconciler) finalizeWorkspace(
	ctx context.Context,
	scope *reconcilex.Scope[*workspacesv1alpha1.Workspace],
) error {
	r.ensureCollaborators()

	ws := scope.Object()

	mgrCfg, err := r.resolveManagerConfig(ctx, ws)
	if err != nil {
		return err
	}

	session := reconcilex.NewSession(ctx, scope.Kube())

	processes, err := workspaceexecs.FindManyInWorkspace(session, ws)
	if err != nil {
		return fmt.Errorf("list processes while finalizing Workspace: %w", err)
	}

	var waiting []string

	for index := range processes {
		process := &processes[index]
		waiting = append(waiting, process.Name)

		if process.Status.Phase.Terminal() {
			err = r.Delete(ctx, process)
			if err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("delete terminal process while finalizing Workspace: %w", err)
			}
		} else if process.Spec.DesiredState != workspacesv1alpha1.WorkspaceExecDesiredStateStopped {
			process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

			err = r.Update(ctx, process)
			if err != nil {
				return fmt.Errorf("stop process while finalizing Workspace: %w", err)
			}
		}
	}

	if len(waiting) > 0 {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, "Waiting for WorkspaceExecs to stop and be removed: "+workspaceobj.NamedList(waiting))
	}

	removed, err := r.hotMounter.RemoveAll(session, ws, mgrCfg.HotMountImage)
	if err != nil {
		return err
	}
	if !removed {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount helper Pods to stop")
	}

	pod, err := runtimepods.FindOneLiveOf(session, ws)
	if err != nil {
		return fmt.Errorf("get runtime Pod while finalizing Workspace: %w", err)
	}
	if runtimepods.IsOwnedBy(pod, ws) {
		err = runtimepods.Delete(session, pod)
		if err != nil {
			return fmt.Errorf("delete runtime Pod while finalizing Workspace: %w", err)
		}

		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForPods, fmt.Sprintf("Waiting for runtime Pod %s to terminate", pod.Name))
	}

	gone, err := wsdomain.CheckHotMountsGone(session, ws)
	if err != nil {
		return err
	}
	if !gone {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount cleanup Pods to finish")
	}

	released, err := wsdomain.ReleaseAllClaims(session, ws, r.hotMounter, mgrCfg.HotMountImage)
	if err != nil {
		return err
	}
	if !released {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount cleanup Pods to finish")
	}

	archiveDone, err := r.archiver().CleanupForDeletion(session, ws, mgrCfg.StorageArchive)
	if err != nil {
		return err
	}
	if !archiveDone {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForPods, "Waiting for Workspace archive Pods and Jobs to finish")
	}

	// Another finalizer may keep the object after ours is gone; do not leave a
	// stale blocker behind. Runner flushes this change before removing the finalizer.
	setDeletionBlockedCondition(ws, "", "")
	r.metricsTracker.delete(scope.Key())

	return nil
}

func blockDeletion(ws *workspacesv1alpha1.Workspace, reason, message string) error {
	setDeletionBlockedCondition(ws, reason, message)
	return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
}
