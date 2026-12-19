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
	"errors"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// reconcileSuspendedArchive manages the warm-suspend hold Pod and delayed S3
// kopia archive Job once the runtime Pod has stopped.
func (r *WorkspaceReconciler) reconcileSuspendedArchive(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	if !storagearchive.Enabled(workspace) || resolved.Runtime.OS() != corev1.Linux {
		err := r.deleteEphemeralDockerPVC(ctx, workspace)
		if err != nil {
			return err
		}

		err = r.cleanupDisabledArchiveArtifacts(ctx, workspace)
		if err != nil {
			return err
		}

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, workspaceobj.ReasonSuspended, "Workspace runtime is suspended", reconcilex.Stop())
	}

	// Already marked Archived: finish cleaning up any leftover local PVC, Job,
	// or creds Secret (crash-safe when status write succeeded before cleanup).
	if storagearchive.IsArchived(workspace) {
		return r.reconcileArchivedCleanup(ctx, workspace, resolved)
	}

	// Never create read-only archive-hold or archive-push Pods against an
	// unbound (e.g. WaitForFirstConsumer Pending) PVC or an incompletely
	// restored PVC (State == Restoring): an unbound PVC binds a brand-new
	// unformatted volume that fails read-only mount, and an unrestored PVC
	// (even if already Bound) risks overwriting a prior S3 snapshot with an
	// empty disk.
	if resolved.HomeClaimUnbound || storagearchive.IsRestoring(workspace) {
		return r.reconcileUnboundSuspendedArchive(ctx, workspace, resolved)
	}

	now := r.clock().Now()

	suspendedAt := now
	if workspace.Status.SuspendedAt != nil {
		suspendedAt = workspace.Status.SuspendedAt.Time
	}

	after := r.effectiveManagerConfig(ctx, workspace, resolved).StorageArchive.AfterSuspended(workspace.Spec.Storage.Archive)
	elapsed := now.Sub(suspendedAt)
	archivingInProgress := workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving

	if !archivingInProgress && elapsed < after {
		return r.reconcileWarmSuspend(ctx, workspace, resolved, after-elapsed)
	}

	return r.reconcileArchiveJob(ctx, workspace, resolved, now)
}

func (r *WorkspaceReconciler) cleanupDisabledArchiveArtifacts(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	if workspace.Status.StorageArchive == nil {
		return nil
	}

	_, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}

	_, err = r.deleteArchivePushJob(ctx, workspace)
	if err != nil {
		return err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return err
	}

	return r.deleteArchiveCredsSecret(ctx, workspace)
}

// Delete only the PVC observed before archiving or cancelling a restore.
// A new claim may already occupy the same name when cleanup reaches the API.
func (r *WorkspaceReconciler) deleteArchivedHome(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	if resolved.HomeClaimMissing || resolved.HomeClaimName == "" {
		return nil
	}
	if resolved.HomeClaimUID == "" {
		return fmt.Errorf("delete archived home PVC %s: missing observed UID", resolved.HomeClaimName)
	}

	claim := &corev1.PersistentVolumeClaim{
		Namespace: workspace.Namespace,
		Name:      resolved.HomeClaimName,
	}
	deleted, err := r.kube().DeleteOne(ctx, claim, client.Preconditions{UID: &resolved.HomeClaimUID})
	if err != nil {
		return fmt.Errorf("delete archived home PVC: %w", err)
	}
	if deleted {
		logf.FromContext(ctx).Info("Deleted archived Workspace home PVC", "pvc", claim.Name)
	}

	return nil
}

func (r *WorkspaceReconciler) reconcileArchivedCleanup(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	err := r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return err
	}

	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.PushJobName(workspace)}
	_, err = r.deleteArchiveObject(ctx, workspace, key, new(batchv1.Job), "archive push Job")
	if err != nil {
		return err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return err
	}

	err = r.deleteArchivedHome(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	err = r.deleteEphemeralDockerPVC(ctx, workspace)
	if err != nil {
		return err
	}

	resolved.StorageArchiveStatus = workspace.Status.StorageArchive.DeepCopy()
	resolved.SetStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3", reconcilex.Stop())
}

func (r *WorkspaceReconciler) reconcileUnboundSuspendedArchive(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	_, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}

	_, err = r.deleteArchivePushJob(ctx, workspace)
	if err != nil {
		return err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return err
	}

	err = r.deleteEphemeralDockerPVC(ctx, workspace)
	if err != nil {
		return err
	}

	// If a prior S3 snapshot exists (e.g. a wake attempt created a fresh PVC
	// and then suspended before the runtime Pod scheduled or before
	// restore-home completed), restore Archived state and remove the unused or
	// incomplete local PVC.
	if workspace.Status.StorageArchive != nil && workspace.Status.StorageArchive.SnapshotID != "" {
		err = r.deleteArchivedHome(ctx, workspace, resolved)
		if err != nil {
			return err
		}

		resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
			SnapshotID: workspace.Status.StorageArchive.SnapshotID,
			ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
		}
		resolved.SetStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3", reconcilex.Stop())
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, workspaceobj.ReasonSuspended, "Workspace runtime is suspended", reconcilex.Stop())
}

func (r *WorkspaceReconciler) reconcileWarmSuspend(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	remaining time.Duration,
) error {
	err := r.ensureArchiveHoldPod(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.StorageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.StorageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, workspaceobj.ReasonSuspended, "Workspace runtime is warm-suspended before S3 archive", reconcilex.RequeueAfter(remaining))
}

func (r *WorkspaceReconciler) setArchiveConfigInvalid(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	errMsg string,
) error {
	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
		LastError: errMsg,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.StorageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.StorageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "ArchiveConfigInvalid", errMsg, reconcilex.Stop())
}

func (r *WorkspaceReconciler) setArchivingRequeue(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	message string,
) error {
	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.StorageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.StorageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "Archiving", message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
}

func (r *WorkspaceReconciler) reconcileArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	now time.Time,
) error {
	archiveCfg := r.effectiveManagerConfig(ctx, workspace, resolved).StorageArchive

	target := archiveCfg.ResolveTarget(workspace)

	err := storagearchive.ValidateTarget(target)
	if err != nil {
		return r.setArchiveConfigInvalid(ctx, workspace, resolved, err.Error())
	}

	var repoPass string

	if !archiveCfg.UseExt4BlockPush(resolved.HomeBlockVolume) || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		var passErr error

		repoPass, passErr = archiveCfg.DeriveRepoPassword(workspace)
		if passErr != nil {
			return r.setArchiveConfigInvalid(ctx, workspace, resolved, passErr.Error())
		}
	}

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}

	if !removedHold {
		return r.setArchivingRequeue(ctx, workspace, resolved, "Stopping warm-suspend hold Pod before S3 archive")
	}

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.PushJobName(workspace)}

	err = r.APIReader.Get(ctx, jobKey, job)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return r.startArchivePushJob(ctx, workspace, resolved, target, repoPass)
		}

		return fmt.Errorf("get Workspace archive Job: %w", err)
	}

	err = checkArchiveOwner(workspace, job)
	if err != nil {
		return err
	}

	if storagearchive.JobSucceeded(job) {
		return r.completeArchiveJob(ctx, workspace, resolved, job, now)
	}

	if storagearchive.JobFailed(job) {
		return r.failArchiveJob(ctx, workspace, resolved, job)
	}

	return r.setArchivingRequeue(ctx, workspace, resolved, "Archiving Workspace home volume to S3")
}

func (r *WorkspaceReconciler) startArchivePushJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	target storagearchive.Target,
	repoPass string,
) error {
	mgrCfg := r.effectiveManagerConfig(ctx, workspace, resolved)
	_, err := r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass, mgrCfg.StorageArchive)
	if err != nil {
		return err
	}

	job := storagearchive.BuildPushJob(workspace, resolved.HomeClaimName, resolved.HomeBlockVolume, resolved.RCKubeImage, mgrCfg.StorageArchive, target, mgrCfg.ArchivePlacement(workspace, resolved))

	err = controllerutil.SetControllerReference(workspace, job, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on archive Job: %w", err)
	}

	err = r.Create(ctx, job)
	if err != nil {
		return fmt.Errorf("create Workspace archive Job: %w", err)
	}

	logf.FromContext(ctx).Info("Created Workspace S3 archive Job", "job", job.Name)

	return r.setArchivingRequeue(ctx, workspace, resolved, "Archiving Workspace home volume to S3")
}

func (r *WorkspaceReconciler) completeArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	job *batchv1.Job,
	now time.Time,
) error {
	snapshotID := r.readArchiveJobSnapshotID(ctx, job)

	// Persist Archived status BEFORE deleting the local PVC so a crash or
	// status-update conflict can never leave the Workspace stuck in
	// VolumeClaimLost with a missing PVC and State==Archiving.
	archivedAt := metav1.NewTime(now)
	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
		SnapshotID: snapshotID,
		ArchivedAt: &archivedAt,
	}
	resolved.SetStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

	err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3")
	if err != nil {
		return err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return err
	}

	_, err = r.deleteObservedArchiveObject(ctx, workspace, job, "archive push Job")
	if err != nil {
		return err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return err
	}

	err = r.deleteArchivedHome(ctx, workspace, resolved)
	if err != nil {
		return err
	}

	err = r.deleteEphemeralDockerPVC(ctx, workspace)
	if err != nil {
		return err
	}

	return reconcilex.Stop()
}

func (r *WorkspaceReconciler) failArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	job *batchv1.Job,
) error {
	failureDetail := r.readArchiveJobFailureReason(ctx, job)

	err := r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to clean up archive creds Secret after failed archive Job")
	}

	_, err = r.deleteObservedArchiveObject(ctx, workspace, job, "archive push Job")
	if err != nil {
		return err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return err
	}

	err = r.ensureArchiveHoldPod(ctx, workspace, resolved)
	if err != nil {
		return fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
	}

	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
		LastError: failureDetail,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.StorageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.StorageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "ArchiveFailed", resolved.StorageArchiveStatus.LastError, reconcilex.RequeueAfter(30*time.Second))
}

func (r *WorkspaceReconciler) ensureArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *workspaceobj.ResolvedWorkspace) error {
	if resolved == nil || resolved.HomeClaimName == "" {
		return nil
	}

	pod := new(corev1.Pod)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.HoldPodName(workspace)}

	err := r.APIReader.Get(ctx, key, pod)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get archive hold Pod: %w", err)
		}
	} else {
		return checkArchiveOwner(workspace, pod)
	}

	mgrCfg := r.effectiveManagerConfig(ctx, workspace, resolved)
	hold := storagearchive.BuildHoldPod(workspace, resolved.HomeClaimName, resolved.HomeBlockVolume, mgrCfg.StorageArchive, mgrCfg.ArchivePlacement(workspace, resolved))

	err = controllerutil.SetControllerReference(workspace, hold, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on archive hold Pod: %w", err)
	}

	err = r.Create(ctx, hold)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create archive hold Pod: %w", err)
	}

	return nil
}

// Archive names can be reused across Workspace incarnations. A successful
// push only authorizes removing Home if the Job belongs to this Workspace.
func checkArchiveOwner(workspace *workspacesv1alpha1.Workspace, obj client.Object) error {
	if !metav1.IsControlledBy(obj, workspace) {
		return fmt.Errorf("archive object %s is not controlled by Workspace %s", obj.GetName(), workspace.Name)
	}

	return nil
}

func (r *WorkspaceReconciler) deleteArchiveObject(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	key client.ObjectKey,
	obj client.Object,
	kind string,
) (bool, error) {
	err := r.APIReader.Get(ctx, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("get %s: %w", kind, err)
	}

	return r.deleteObservedArchiveObject(ctx, workspace, obj, kind)
}

// Use the UID read with the Job result, even across a Workspace status write.
func (r *WorkspaceReconciler) deleteObservedArchiveObject(ctx context.Context, workspace *workspacesv1alpha1.Workspace, obj client.Object, kind string) (bool, error) {
	err := checkArchiveOwner(workspace, obj)
	if err != nil {
		if !workspace.DeletionTimestamp.IsZero() {
			// An unrelated object must not block removal of the Workspace finalizer.
			return true, nil
		}

		return false, err
	}

	if !obj.GetDeletionTimestamp().IsZero() {
		return false, nil
	}

	uid := obj.GetUID()
	opts := []client.DeleteOption{client.Preconditions{UID: &uid}}
	if _, isJob := obj.(*batchv1.Job); isJob {
		opts = append(opts, client.PropagationPolicy(metav1.DeletePropagationBackground))
	}

	err = r.Delete(ctx, obj, opts...)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("delete %s: %w", kind, err)
	}

	return false, nil
}

func (r *WorkspaceReconciler) deleteArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.HoldPodName(workspace)}

	return r.deleteArchiveObject(ctx, workspace, key, new(corev1.Pod), "archive hold Pod")
}

// deleteArchivePushJob cancels and removes any in-flight or leftover archive
// Job so waking during Archiving cannot orphan the Job or cause a subsequent
// suspend to treat a stale Complete Job as a fresh archive.
func (r *WorkspaceReconciler) deleteArchivePushJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.PushJobName(workspace)}

	removed, err := r.deleteArchiveObject(ctx, workspace, key, new(batchv1.Job), "archive push Job")
	if err != nil || removed {
		return removed, err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return false, err
	}

	return false, nil
}

func (r *WorkspaceReconciler) deleteArchiveRestoreJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.RestoreJobName(workspace)}

	return r.deleteArchiveObject(ctx, workspace, key, new(batchv1.Job), "archive restore Job")
}

func (r *WorkspaceReconciler) ensureArchiveCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	target storagearchive.Target,
	repoPass string,
	archiveCfg storagearchive.Config,
) (time.Time, error) {
	if r.StorageArchiveClient == nil {
		return time.Time{}, errors.New("storage archive client is not configured")
	}

	sessionDuration := archiveCfg.SessionDurationOrDefault()

	creds, err := r.StorageArchiveClient.MintScopedCredentials(ctx, target.Bucket, target.Region, target.Prefix, sessionDuration)
	if err != nil {
		return time.Time{}, fmt.Errorf("mint scoped archive STS credentials: %w", err)
	}

	data := map[string][]byte{
		storagearchive.SecretKeyAccessKey: []byte(creds.AccessKeyID),
		storagearchive.SecretKeySecretKey: []byte(creds.SecretAccessKey),
	}
	if repoPass != "" {
		data[storagearchive.SecretKeyRepoPassword] = []byte(repoPass)
	}

	var (
		annotations map[string]string
		expiresAt   time.Time
	)

	if creds.SessionToken != "" {
		data[storagearchive.SecretKeySessionToken] = []byte(creds.SessionToken)

		expiresAt = creds.Expiration.UTC()
		if expiresAt.IsZero() {
			expiresAt = r.clock().Now().UTC().Add(sessionDuration)
		}

		annotations = map[string]string{
			storagearchive.CredsExpiresAtAnnotation: expiresAt.Format(time.RFC3339),
		}
	}

	secret := &corev1.Secret{
		Name:        storagearchive.CredsSecretName(workspace),
		Namespace:   workspace.Namespace,
		Annotations: annotations,
		Labels: map[string]string{
			workspaceobj.WorkspaceManagedByLabel: workspace.Name,
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}

	err = controllerutil.SetControllerReference(workspace, secret, r.Scheme)
	if err != nil {
		return time.Time{}, fmt.Errorf("set Workspace owner on archive creds Secret: %w", err)
	}

	existing := new(corev1.Secret)

	err = r.APIReader.Get(ctx, client.ObjectKeyFromObject(secret), existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			err = r.Create(ctx, secret)
			if err != nil {
				return time.Time{}, fmt.Errorf("create archive creds Secret: %w", err)
			}

			return expiresAt, nil
		}

		return time.Time{}, fmt.Errorf("get archive creds Secret: %w", err)
	}

	existing.Data = secret.Data
	existing.StringData = nil

	if expiresAt.IsZero() {
		delete(existing.Annotations, storagearchive.CredsExpiresAtAnnotation)
	} else {
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}

		existing.Annotations[storagearchive.CredsExpiresAtAnnotation] = expiresAt.Format(time.RFC3339)
	}

	err = r.Update(ctx, existing)
	if err != nil {
		return time.Time{}, fmt.Errorf("update archive creds Secret: %w", err)
	}

	return expiresAt, nil
}

// ensureArchiveRestoreCredsFresh refreshes the scoped STS credentials Secret
// while a Workspace is restoring and its restore-home initContainer has not yet
// exited 0. This recovers restores delayed by node provisioning, image pulls,
// or large snapshots that outlive the initial STS token.
func (r *WorkspaceReconciler) ensureArchiveRestoreCredsFresh(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	pod *corev1.Pod,
) (time.Duration, error) {
	if !storagearchive.Enabled(workspace) || !storagearchive.IsRestoring(workspace) || resolved.Runtime.OS() != corev1.Linux {
		return 0, nil
	}

	if !storagearchive.PodHasRestoreInitContainer(pod) || storagearchive.RestoreInitSucceeded(pod) {
		return 0, nil
	}

	return r.refreshArchiveRestoreCredsSecret(ctx, workspace, r.effectiveManagerConfig(ctx, workspace, resolved).StorageArchive)
}

func (r *WorkspaceReconciler) refreshArchiveRestoreCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	archiveCfg storagearchive.Config,
) (time.Duration, error) {
	secret := new(corev1.Secret)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.CredsSecretName(workspace)}

	err := r.APIReader.Get(ctx, key, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get archive creds Secret: %w", err)
	}

	now := r.clock().Now().UTC()

	if err == nil {
		expiresAt, hasExpiry := storagearchive.CredsExpiresAt(secret)
		if !hasExpiry && !storagearchive.SecretHasSessionToken(secret) {
			return 0, nil
		}

		if hasExpiry {
			refreshAt := expiresAt.Add(-storagearchive.CredsRefreshMargin)
			if now.Before(refreshAt) {
				return refreshAt.Sub(now), nil
			}
		}
	}

	target := archiveCfg.ResolveTarget(workspace)

	err = storagearchive.ValidateTarget(target)
	if err != nil {
		return 0, err
	}

	var repoPass string

	isBlockRestore := workspace.Status.StorageArchive != nil && storagearchive.IsExt4BlockSnapshot(workspace.Status.StorageArchive.SnapshotID)
	if !isBlockRestore || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		repoPass, err = archiveCfg.DeriveRepoPassword(workspace)
		if err != nil {
			return 0, err
		}
	}

	expiresAt, err := r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass, archiveCfg)
	if err != nil {
		return 0, err
	}

	logf.FromContext(ctx).Info("Refreshed archive restore STS credentials Secret", "secret", key.Name)

	if expiresAt.IsZero() {
		return 0, nil
	}

	if delay := expiresAt.Add(-storagearchive.CredsRefreshMargin).Sub(now); delay > 0 {
		return delay, nil
	}

	return workspaceDependencyRequeue, nil
}

func (r *WorkspaceReconciler) deleteArchiveCredsSecret(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	secret := new(corev1.Secret)
	secret.Name = storagearchive.CredsSecretName(workspace)
	secret.Namespace = workspace.Namespace

	err := r.Delete(ctx, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete archive creds Secret: %w", err)
	}

	return nil
}

// reconcileArchiveRestoreJob manages a standalone native runc restore Job
// (<workspace>-archive-restore) when storageArchive.restoreMode is "job" (or
// when a previously started restore Job is still in flight). Returning
// A nil error lets Reconcile proceed immediately to runtime Pod creation.
func (r *WorkspaceReconciler) reconcileArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	if resolved.Runtime.OS() != corev1.Linux {
		return nil
	}

	if !storagearchive.Enabled(workspace) {
		if workspace.Status.StorageArchive == nil {
			return nil
		}

		removed, err := r.deleteArchiveRestoreJob(ctx, workspace)
		if err != nil {
			return err
		}

		if !removed {
			err = r.deleteArchiveCredsSecret(ctx, workspace)
			if err != nil {
				return err
			}

			return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, reasonProvisioning, "Cancelling in-flight archive restore Job before wake", reconcilex.RequeueAfter(workspaceDependencyRequeue))
		}

		return nil
	}

	if workspace.Status.StorageArchive == nil ||
		(workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateArchived &&
			workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring) {
		if workspace.Status.StorageArchive != nil {
			removed, err := r.deleteArchiveRestoreJob(ctx, workspace)
			if err != nil {
				return err
			}

			if !removed {
				return reconcilex.RequeueAfter(workspaceDependencyRequeue)
			}
		}

		return nil
	}

	archiveCfg := r.effectiveManagerConfig(ctx, workspace, resolved).StorageArchive

	useBlockRestore := storagearchive.UseExt4BlockRestore(workspace.Status.StorageArchive.SnapshotID, resolved.HomeBlockVolume)

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.RestoreJobName(workspace)}

	err := r.APIReader.Get(ctx, jobKey, job)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if !archiveCfg.UseRestoreJob() && !useBlockRestore {
				return nil
			}

			return r.startArchiveRestoreJob(ctx, workspace, resolved)
		}

		return fmt.Errorf("get Workspace archive restore Job: %w", err)
	}

	err = checkArchiveOwner(workspace, job)
	if err != nil {
		return err
	}

	if storagearchive.JobSucceeded(job) {
		return r.completeArchiveRestoreJob(ctx, workspace, resolved, job)
	}

	if storagearchive.JobFailed(job) {
		return r.failArchiveRestoreJob(ctx, workspace, resolved, job)
	}

	requeue := workspaceDependencyRequeue

	credsRequeue, err := r.refreshArchiveRestoreCredsSecret(ctx, workspace, archiveCfg)
	if err != nil {
		return err
	}

	if credsRequeue > 0 && credsRequeue < requeue {
		requeue = credsRequeue
	}

	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "Restoring", "Restoring Workspace home volume from S3", reconcilex.RequeueAfter(requeue))
}

func (r *WorkspaceReconciler) startArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	mgrCfg := r.effectiveManagerConfig(ctx, workspace, resolved)
	archiveCfg := mgrCfg.StorageArchive

	target := archiveCfg.ResolveTarget(workspace)

	err := storagearchive.ValidateTarget(target)
	if err != nil {
		return err
	}

	var repoPass string

	if !storagearchive.UseExt4BlockRestore(target.SnapshotID, resolved.HomeBlockVolume) || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		repoPass, err = archiveCfg.DeriveRepoPassword(workspace)
		if err != nil {
			return err
		}
	}

	_, err = r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass, archiveCfg)
	if err != nil {
		return err
	}

	job := storagearchive.BuildRestoreJob(workspace, resolved.HomeClaimName, resolved.HomeBlockVolume, resolved.RCKubeImage, archiveCfg, target, mgrCfg.ArchivePlacement(workspace, resolved))

	err = controllerutil.SetControllerReference(workspace, job, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on archive restore Job: %w", err)
	}

	err = r.Create(ctx, job)
	if err != nil {
		return fmt.Errorf("create Workspace archive restore Job: %w", err)
	}

	logf.FromContext(ctx).Info("Created Workspace S3 archive restore Job", "job", job.Name)

	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "Restoring", "Restoring Workspace home volume from S3", reconcilex.RequeueAfter(workspaceDependencyRequeue))
}

func (r *WorkspaceReconciler) completeArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	job *batchv1.Job,
) error {
	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonProvisioning, "Workspace home volume restored; cleaning up restore Job")
	if err != nil {
		return err
	}

	removed, err := r.deleteObservedArchiveObject(ctx, workspace, job, "archive restore Job")
	if err != nil {
		return err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return err
	}

	logf.FromContext(ctx).Info("Completed Workspace S3 archive restore Job", "job", storagearchive.RestoreJobName(workspace))

	if !removed {
		return reconcilex.RequeueAfter(workspaceDependencyRequeue)
	}

	return nil
}

func (r *WorkspaceReconciler) failArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
	job *batchv1.Job,
) error {
	failureDetail := r.readArchiveRestoreJobFailureReason(ctx, job)

	_, err := r.deleteObservedArchiveObject(ctx, workspace, job, "archive restore Job")
	if err != nil {
		return err
	}

	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
		LastError:  failureDetail,
	}

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), resolved, "RestoreFailed", failureDetail, reconcilex.RequeueAfter(30*time.Second))
}

func (r *WorkspaceReconciler) prepareArchiveRestore(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *workspaceobj.ResolvedWorkspace,
) error {
	if !storagearchive.Enabled(workspace) || resolved.Runtime.OS() != corev1.Linux {
		return nil
	}

	if resolved.StorageArchiveStatus != nil &&
		resolved.StorageArchiveStatus.State == workspacesv1alpha1.WorkspaceStorageArchiveStateActive {
		return nil
	}

	if workspace.Status.StorageArchive == nil ||
		(workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateArchived &&
			workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring) {
		return nil
	}

	archiveCfg := r.effectiveManagerConfig(ctx, workspace, resolved).StorageArchive

	target := archiveCfg.ResolveTarget(workspace)

	err := storagearchive.ValidateTarget(target)
	if err != nil {
		return err
	}

	if storagearchive.IsExt4BlockSnapshot(target.SnapshotID) && !resolved.HomeBlockVolume {
		return errors.New("cannot restore ext4-block archive snapshot onto a Filesystem home PVC")
	}

	repoPass, err := archiveCfg.DeriveRepoPassword(workspace)
	if err != nil {
		return err
	}

	_, err = r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass, archiveCfg)
	if err != nil {
		return err
	}

	resolved.RestoreArchive = &storagearchive.RestorePlan{
		Target:          target,
		SecretName:      storagearchive.CredsSecretName(workspace),
		KopiaImage:      archiveCfg.KopiaImageOrDefault(),
		HomeBlockVolume: resolved.HomeBlockVolume,
		Config:          archiveCfg,
		Override:        workspace.Spec.Storage.Archive,
	}
	resolved.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt,
	}

	return nil
}

func (r *WorkspaceReconciler) cleanupWorkspaceArchive(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	archiveCfg storagearchive.Config,
) (bool, error) {
	if !storagearchive.Enabled(workspace) && workspace.Status.StorageArchive == nil {
		return true, nil
	}

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return false, err
	}

	removedPush, err := r.deleteArchivePushJob(ctx, workspace)
	if err != nil {
		return false, err
	}

	removedRestore, err := r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return false, err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return false, err
	}

	if !removedHold || !removedPush || !removedRestore {
		return false, nil
	}

	if storagearchive.Enabled(workspace) && r.StorageArchiveClient != nil {
		target := archiveCfg.ResolveTarget(workspace)
		if target.Bucket != "" {
			err = r.StorageArchiveClient.DeletePrefix(ctx, target.Bucket, target.Region, target.Prefix)
			if err != nil {
				return false, fmt.Errorf("delete Workspace S3 archive prefix: %w", err)
			}
		}
	}

	return true, nil
}

func (r *WorkspaceReconciler) findArchiveJobTerminatedStatus(
	ctx context.Context,
	job *batchv1.Job,
	match func(*corev1.ContainerStateTerminated) bool,
) *corev1.ContainerStateTerminated {
	pods := new(corev1.PodList)

	err := r.APIReader.List(ctx, pods,
		client.InNamespace(job.Namespace),
		client.MatchingLabels{"job-name": job.Name},
	)
	if err != nil {
		return nil
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Terminated != nil && match(cs.State.Terminated) {
				return cs.State.Terminated
			}
		}
	}

	return nil
}

func (r *WorkspaceReconciler) readArchiveJobSnapshotID(ctx context.Context, job *batchv1.Job) string {
	term := r.findArchiveJobTerminatedStatus(ctx, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode == 0 && strings.TrimSpace(t.Message) != ""
	})
	if term == nil {
		return "latest"
	}

	candidate := strings.TrimSpace(term.Message)
	if !storagearchive.IsValidSnapshotID(candidate) {
		return "latest"
	}

	return candidate
}

// readArchiveJobFailureReason reports only the exit code and container Reason
// (never raw termination message text) so credential material from the Job
// container cannot be echoed into Workspace.Status.
func (r *WorkspaceReconciler) readArchiveJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	return r.formatArchiveJobFailureReason(ctx, job, "archive Job", "keeping local PVC intact for retry")
}

func (r *WorkspaceReconciler) readArchiveRestoreJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	return r.formatArchiveJobFailureReason(ctx, job, "archive restore Job", "will retry")
}

func (r *WorkspaceReconciler) formatArchiveJobFailureReason(ctx context.Context, job *batchv1.Job, subject, tail string) string {
	term := r.findArchiveJobTerminatedStatus(ctx, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode != 0
	})
	if term == nil {
		return fmt.Sprintf("%s failed; %s", subject, tail)
	}

	if term.Reason != "" {
		return fmt.Sprintf("%s failed (exit %d, %s); %s", subject, term.ExitCode, term.Reason, tail)
	}

	return fmt.Sprintf("%s failed (exit %d); %s", subject, term.ExitCode, tail)
}
