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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/warmpods"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
)

// finalizeWorkspace stops the Workspace's executions, mounts, runtime Pod,
// and archive helpers, then releases its mount reservations. Each wait is
// reported in DeletionBlocked; the watch on the object it waits for starts
// the next pass.
func (r *WorkspaceReconciler) finalizeWorkspace(pass *workspacePass) (bool, error) {
	r.ensureCollaborators()

	ws := pass.Object()

	mgrCfg, err := r.resolveManagerConfig(pass, ws)
	if err != nil {
		return false, err
	}

	waiting, err := stopExecutionsForDeletion(pass, ws)
	if err != nil {
		return false, err
	}

	if len(waiting) > 0 {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForExecutions, "Waiting for WorkspaceExecs to stop and be removed: "+workspaceobj.NamedList(waiting))
	}

	// Hot-mount helpers the cache shows are stopped first. The live listing
	// that may release the mounts comes once the runtime Pod is gone.
	hasHotMounts, err := workspace.HasHotMountPods(pass, pass.Kube().Client(), ws)
	if err != nil {
		return false, err
	}

	if hasHotMounts {
		removed, err := r.hotMounter.RemoveAll(pass, childAccess{pass}, pass.Kube().LiveReader(), ws, mgrCfg.HotMountImage)
		if err != nil {
			return false, err
		}

		if !removed {
			return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount helper Pods to stop")
		}
	}

	pod, err := findRuntimePodForDeletion(pass, ws)
	if err != nil {
		return false, err
	}

	if pod != nil {
		// Each status update of a terminating Pod starts a pass; it is only
		// waited for, not deleted again.
		if pod.DeletionTimestamp.IsZero() {
			err = pass.Delete(pod)
			if err != nil {
				return false, fmt.Errorf("delete runtime Pod while finalizing Workspace: %w", err)
			}
		}

		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForPods, "Waiting for runtime Pod "+pod.Name+" to terminate")
	}

	// NOTICE: the runtime Pod is confirmed gone live in this pass, and
	// RemoveAll lists the helper and cleanup Pods live and reports true only
	// when none remain. Nothing creates either kind while the Workspace is
	// deleted, so these checks hold until the reservations are released.
	removed, err := r.hotMounter.RemoveAll(pass, childAccess{pass}, pass.Kube().LiveReader(), ws, mgrCfg.HotMountImage)
	if err != nil {
		return false, err
	}

	if !removed {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForHotMounts, "Waiting for Worktree hot-mount cleanup Pods to finish")
	}

	err = workspace.ReleaseWorktreeMounts(pass, pass.Kube().Client(), pass.Kube().LiveReader(), ws, nil)
	if err != nil {
		return false, err
	}

	err = workspace.ReleaseRepositoryMounts(pass, pass.Kube().Client(), pass.Kube().LiveReader(), ws)
	if err != nil {
		return false, err
	}

	archiveDone, err := r.archiver().CleanupForDeletion(pass, pass.Kube().Client(), pass.Kube().LiveReader(), ws, mgrCfg.StorageArchive)
	if err != nil {
		return false, err
	}

	if !archiveDone {
		return blockDeletion(ws, workspacesv1alpha1.WorkspaceReasonWaitingForPods, "Waiting for Workspace archive Pods and Jobs to finish")
	}

	// Another finalizer may keep the object after ours is gone, and removing
	// ours writes no status, so a recorded blocker is cleared in one pass and
	// the finalizer removed in the next, which the status write starts.
	if len(ws.Finalizers) > 1 && meta.RemoveStatusCondition(&ws.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDeletionBlocked) {
		return false, nil
	}

	r.metricsTracker.delete(pass.Key())

	return true, nil
}

// stopExecutionsForDeletion asks every WorkspaceExec to stop and deletes the
// terminal ones. It returns the names it still waits for.
func stopExecutionsForDeletion(pass *workspacePass, ws *workspacesv1alpha1.Workspace) ([]string, error) {
	kube := pass.Kube().Client()

	processes, err := workspaceexecs.FindManyInWorkspace(pass, kube, ws)
	if err != nil {
		return nil, fmt.Errorf("list processes while finalizing Workspace: %w", err)
	}

	waiting := make([]string, 0, len(processes))

	for index := range processes {
		process := &processes[index]
		waiting = append(waiting, process.Name)

		switch {
		case process.Status.Phase.Terminal():
			// NOTICE: raw delete of a WorkspaceExec read from the cache, guarded by
			// its observed UID so a same-name WorkspaceExec created after the cache
			// read is not deleted. A conflict or NotFound leaves the name waiting,
			// and the next pass reads it again.
			err = kube.Delete(pass, process, client.Preconditions{UID: &process.UID})
			if err != nil && !apierrors.IsNotFound(err) && !apierrors.IsConflict(err) {
				return nil, fmt.Errorf("delete terminal process while finalizing Workspace: %w", err)
			}

		case process.Spec.DesiredState != workspacesv1alpha1.WorkspaceExecDesiredStateStopped:
			process.Spec.DesiredState = workspacesv1alpha1.WorkspaceExecDesiredStateStopped

			// NOTICE: raw update of a WorkspaceExec, which Pass does not write. It is
			// locked on the cached resourceVersion, so a stale copy fails with 409 and
			// the next pass reads again.
			err = kube.Update(pass, process)
			if err != nil && !apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("stop process while finalizing Workspace: %w", err)
			}
		}
	}

	return waiting, nil
}

// findRuntimePodForDeletion returns the runtime Pod the Workspace controls,
// or nil once it is gone.
//
// A Pod the cache shows, including one this controller just deleted, is
// waited for without a live read: the cache can only lag, so a Pod it shows
// either still exists or is about to be gone, and waiting is safe.
//
// NOTICE: absence is confirmed live because releasing the mount reservations
// after a Pod that still runs would let another writer mount its Worktrees.
// A Pod created or adopted just before the Workspace was deleted may be
// missing from the cache and from status.podName, so the adopted warm
// Pod is found by its claimed label as well.
func findRuntimePodForDeletion(pass *workspacePass, ws *workspacesv1alpha1.Workspace) (*corev1.Pod, error) {
	cached, err := pass.Get[corev1.Pod](runtimepods.KeyOf(ws))
	if err != nil {
		return nil, err
	}

	if cached != nil && metav1.IsControlledBy(cached, ws) {
		return cached, nil
	}

	pod, err := pass.GetLive[corev1.Pod](runtimepods.KeyOf(ws))
	if err != nil {
		return nil, err
	}

	if pod != nil && metav1.IsControlledBy(pod, ws) {
		return pod, nil
	}

	// A terminating adopted Pod still holds the Home PVC and the mounts, so
	// the finalizer waits for it too.
	claimed, err := warmpods.FindManyClaimedLiveOf(pass, pass.Kube().LiveReader(), ws)
	if err != nil || len(claimed) == 0 {
		return nil, err
	}

	return &claimed[0], nil
}

func blockDeletion(ws *workspacesv1alpha1.Workspace, reason, message string) (bool, error) {
	meta.SetStatusCondition(&ws.Status.Conditions, metav1.Condition{
		Type:               workspacesv1alpha1.WorkspaceConditionDeletionBlocked,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: ws.Generation,
		Reason:             reason,
		Message:            message,
	})

	return false, nil
}
