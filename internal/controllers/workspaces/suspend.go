package workspaces

import (
	"fmt"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// suspendWorkspace tears down consumers even when storage admission has closed.
// Dependency availability is required to start a runtime, not to stop it.
func (r *WorkspaceReconciler) suspendWorkspace(ctx *workspaceContext, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, active bool) error {
	if active {
		return setNotReady(ctx, resolved, "ActiveProcesses", "Workspace cannot suspend while processes are active", reconcilex.Stop())
	}

	runnerImage := resolved.ManagerConfig.HotMountImage

	removed, err := r.removeHotMounts(ctx, workspace, runnerImage)
	if err != nil {
		return err
	} else if !removed {
		return setNotReady(ctx, resolved, "Unmounting", "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	pod, err := runtimepods.FindOneLiveOf(ctx, workspace)
	if err != nil {
		return fmt.Errorf("get suspended Workspace runtime Pod: %w", err)
	}

	if pod != nil {
		if !runtimepods.IsOwnedBy(pod, workspace) {
			return setNotReady(ctx, resolved, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace", reconcilex.Stop())
		}

		if pod.DeletionTimestamp.IsZero() {
			err := runtimepods.Delete(ctx, pod)
			if err != nil {
				return fmt.Errorf("delete suspended Workspace runtime Pod: %w", err)
			}

			logf.FromContext(ctx).Info("Deleted Workspace runtime Pod", "name", pod.Name)
		}

		// Owns(&corev1.Pod{}) wakes the Workspace when the Pod finishes terminating.
		return setNotReady(ctx, resolved, "Stopping", "Workspace runtime Pod is stopping", reconcilex.Stop())
	}

	_, err = r.releaseClaims(ctx, workspace, runnerImage)
	if err != nil {
		return err
	}

	return r.reconcileSuspendedArchive(ctx, workspace, resolved)
}
