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
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

func (r *WorkspaceReconciler) reconcileHome(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace, claim *corev1.PersistentVolumeClaim) error {
	key := client.ObjectKeyFromObject(workspace)

	switch {
	case claim == nil && workspaceobj.NeedsHomeProvisioning(workspace):
		err := r.provisionHome(ctx, workspace, resolved)
		if err != nil {
			return err
		}
	case claim == nil:
		if workspaceobj.HomeRecoverableFromArchive(workspace) {
			// Home PVC was intentionally deleted after verified S3 archiving,
			// or an incomplete restore PVC disappeared while a durable S3
			// snapshot is still available to revert to Archived.
			resolved.HomeClaimMissing = true
			resolved.SetStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

			return nil
		}

		// A recorded home is durable creation evidence. Recreating it would
		// silently replace home state and transcripts with an empty or newer clone.
		message := fmt.Sprintf("Workspace home PVC %s is missing; restore it or recreate the Workspace", resolved.HomeClaimName)
		resolved.SetStorage(metav1.ConditionFalse, workspacesv1alpha1.ReasonVolumeClaimLost, message)

		return r.setNotReady(ctx, key, resolved, workspacesv1alpha1.ReasonVolumeClaimLost, message, reconcilex.Stop())
	default:
		resolved.HomeClaimUID = claim.UID
		resolved.HomeClaimUnbound = claim.Status.Phase != corev1.ClaimBound
		resolved.HomeBlockVolume = resolved.RuntimeDef.HomeVolume.Effective == corev1.PersistentVolumeBlock
		resolved.HomeReadWriteOncePod = slices.Contains(claim.Spec.AccessModes, corev1.ReadWriteOncePod)

		// A home holds the Home environment it was created from, so another
		// Home environment cannot take it over.
		if rej, ok := workspaceobj.AsPlanRejection(workspaceobj.PlanHomeEnvironmentMatch(claim, resolved)); ok {
			return r.publishPlanRejection(ctx, key, resolved.ObservedGeneration, nil, rej)
		}

		resolved.RestoreImageFromHome(workspace, claim)

		if claim.Status.Phase == corev1.ClaimBound {
			resolved.SetStorage(metav1.ConditionTrue, workspacesv1alpha1.ReasonVolumeClaimBound, fmt.Sprintf("Workspace home PVC %s is bound", claim.Name))

			capacity, resizeCond, resizeErr := reconcilePersistentVolumeClaimSize(ctx, r.Client, claim, resolved.Storage.Size)
			if resizeErr != nil {
				return resizeErr
			}

			resolved.HomeStorageCapacity = capacity
			resolved.StorageResizing = resizeCond
			resolved.StorageResizingEvaluated = true

			return nil
		}

		failureReason, failureMessage, failureErr := persistentVolumeClaimFailure(ctx, r.Client, claim)
		if failureErr != nil {
			return failureErr
		}

		if failureReason != "" {
			resolved.SetStorage(metav1.ConditionFalse, failureReason, failureMessage)
			return r.setNotReady(ctx, key, resolved, failureReason, failureMessage, reconcilex.Stop())
		}

		waitForConsumer, err := bindsOnFirstConsumer(ctx, r.Client, claim)
		if err != nil {
			return err
		}

		if waitForConsumer {
			// WaitForFirstConsumer StorageClasses (such as TopoLVM or local-path)
			// bind only once a Pod mounts the claim; proceed so the runtime Pod
			// can be created and trigger binding.
			resolved.SetStorage(metav1.ConditionFalse, "WaitingForFirstConsumer", fmt.Sprintf("Workspace home PVC %s is waiting for a consumer Pod to bind", claim.Name))
			return nil
		}

		resolved.SetStorage(metav1.ConditionFalse, reasonProvisioning, "Workspace home volume is provisioning")
	}

	// Record the pins before creating their volumes, so they can provision
	// in parallel with Home and retries follow the same revisions.
	err := r.setWorkspaceStatus(ctx, key, resolved, metav1.ConditionFalse, reasonProvisioning, "Workspace home volume is provisioning")
	if err != nil {
		return err
	}

	err = r.createEnvironmentClaims(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	return reconcilex.Stop()
}

func (r *WorkspaceReconciler) provisionHome(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	log := logf.FromContext(ctx)
	key := client.ObjectKeyFromObject(workspace)

	retryKey := admissionRetryKey(workspace, admissionObjectHome)
	if retryAfter, pending := r.admissionRetries.pending(retryKey); pending {
		return reconcilex.RequeueAfter(retryAfter)
	}

	resolved.SetStorage(metav1.ConditionFalse, reasonProvisioning, "Workspace home volume is provisioning")

	home := workspaceobj.BuildHomeVolumeClaim(workspace, resolved)
	err := controllerutil.SetControllerReference(workspace, home, r.Scheme)
	if err != nil {
		return fmt.Errorf("create Workspace home PersistentVolumeClaim: set Workspace owner on home PersistentVolumeClaim: %w", err)
	}

	err = r.Create(ctx, home)
	if err != nil {
		if !admissionRejected(err) {
			return fmt.Errorf("create Workspace home PersistentVolumeClaim: %w", err)
		}

		message := admissionRejectionMessage("Workspace home PersistentVolumeClaim", err)
		log.Info("API server rejected Workspace home PersistentVolumeClaim", "name", resolved.HomeClaimName, "message", err.Error())
		resolved.SetStorage(metav1.ConditionFalse, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message)
		// A recorded home name is creation evidence; a missing recorded
		// home is reported as lost. Record it only once the PVC exists.
		resolved.HomeClaimName = ""

		return r.setNotReady(ctx, key, resolved, workspacesv1alpha1.WorkspaceReasonAdmissionRejected, message, reconcilex.RequeueAfter(r.admissionRetries.record(retryKey)))
	}

	r.admissionRetries.clear(retryKey)
	log.Info("Created Workspace home PersistentVolumeClaim", "name", home.Name)

	return nil
}
