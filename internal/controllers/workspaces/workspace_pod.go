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

package workspaces

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func (r *WorkspaceReconciler) reconcileRuntimePodCreate(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	log := logf.FromContext(ctx)
	key := client.ObjectKeyFromObject(workspace)

	// A runtime that was Ready vanished without the controller deleting it.
	// Publish the loss once; the next pass creates the replacement.
	if meta.IsStatusConditionTrue(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady) && workspace.Status.RuntimePodName != "" {
		message := fmt.Sprintf("Workspace runtime Pod %s is missing; creating a replacement", workspace.Status.RuntimePodName)
		return r.setNotReady(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonRuntimeMissing, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	removed, err := r.removeHotMounts(ctx, workspace, resolved.ManagerConfig.HotMountImage)
	if err != nil {
		return err
	}

	if !removed {
		return r.setNotReady(ctx, key, resolved, "Unmounting", "Previous Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	// The Pod can disappear after the initial cleanup check. Release its old
	// claims before acquiring the current mounts for a replacement Pod.
	err = r.releaseClaims(ctx, workspace, resolved.ManagerConfig.HotMountImage)
	if err != nil {
		return err
	}

	// The API server refused the last create for this generation. Wait out
	// the backoff before taking holders again; Ready already explains why.
	retryKey := admissionRetryKey(workspace, admissionObjectRuntimePod)
	if retryAfter, pending := r.admissionRetries.pending(retryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	// The environments' volumes and the activation are in place before
	// the runtime Pod that mounts them.
	err = r.createEnvironmentClaims(ctx, workspace, resolved)
	if err != nil {
		return err
	}
	reason, message, err := r.reconcileEnvironmentConfigMap(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	if reason != "" {
		return r.setNotReady(ctx, key, resolved, reason, message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	err = r.reconcileArchiveWakeAndRestore(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	err = r.admitWorkspaceMountClaims(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	pod, err := r.createRuntimePod(ctx, workspace, resolved)
	if err != nil {
		if !admissionRejected(err) {
			return err
		}

		message := admissionRejectionMessage("Workspace runtime Pod", err)
		// Nothing was created from the holders admitted above. Release them
		// so a rejected Workspace does not block other writers or Repository
		// updates while it waits for the cause to clear.
		releaseErr := r.releaseClaims(ctx, workspace, resolved.ManagerConfig.HotMountImage)
		if releaseErr != nil {
			return releaseErr
		}

		return r.setNotReady(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, reconcilex.RequeueAfter(r.admissionRetries.record(retryKey)))
	}

	r.admissionRetries.clear(retryKey)
	log.Info("Created Workspace runtime Pod", "name", pod.Name)

	return r.setNotReady(ctx, key, resolved, workspaceobj.ReasonStarting, "Workspace runtime Pod is starting", reconcilex.Stop())
}

func (r *WorkspaceReconciler) createRuntimePod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) (*corev1.Pod, error) {
	pod, err := workspaceobj.BuildRuntimePod(workspace, resolved)
	if err != nil {
		return nil, err
	}

	storagearchive.InjectRestoreInitContainer(pod, resolved.RestoreArchive)

	err = controllerutil.SetControllerReference(workspace, pod, r.Scheme)
	if err != nil {
		return nil, fmt.Errorf("set Workspace owner on runtime Pod: %w", err)
	}

	err = r.Create(ctx, pod)
	if err != nil {
		if admissionRejected(err) {
			logf.FromContext(ctx).Info("API server rejected Workspace runtime Pod", "name", pod.Name, "message", err.Error())
			return nil, err //nolint:wrapcheck // Preserve the API rejection message for Workspace status.
		}

		return nil, fmt.Errorf("create Workspace runtime Pod: %w", err)
	}

	return pod, nil
}
