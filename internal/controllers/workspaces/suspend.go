package workspaces

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// suspendWorkspace tears down consumers even when storage admission has closed.
// Dependency availability is required to start a runtime, not to stop it.
func (r *WorkspaceReconciler) suspendWorkspace(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, active bool) error {
	if active {
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "ActiveProcesses", "Workspace cannot suspend while processes are active", reconcilex.Stop())
	}

	runnerImage := resolved.ManagerConfig.HotMountImage

	removed, err := r.removeHotMounts(ctx, workspace, runnerImage)
	if err != nil {
		return err
	} else if !removed {
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "Unmounting", "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	session := reconcilex.NewSession(ctx, r.kube())

	pod, err := runtimepods.FindOneLiveOf(session, workspace)
	if err != nil {
		return fmt.Errorf("get suspended Workspace runtime Pod: %w", err)
	}

	if pod != nil {
		if !runtimepods.IsOwnedBy(pod, workspace) {
			return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace", reconcilex.Stop())
		}

		if pod.DeletionTimestamp.IsZero() {
			err := runtimepods.Delete(session, pod)
			if err != nil {
				return fmt.Errorf("delete suspended Workspace runtime Pod: %w", err)
			}

			logf.FromContext(ctx).Info("Deleted Workspace runtime Pod", "name", pod.Name)
		}

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "Stopping", "Workspace runtime Pod is stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	_, err = r.releaseClaims(ctx, workspace, runnerImage)
	if err != nil {
		return err
	}

	return r.reconcileSuspendedArchive(ctx, workspace, resolved)
}
