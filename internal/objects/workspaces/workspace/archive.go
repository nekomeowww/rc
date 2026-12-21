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
	"errors"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/archiveartifacts"
	"github.com/nekomeowww/rc/internal/models/dockerclaims"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// REVIEW: Archiver's short-lived Push/Restore Job lifecycle duplicates the
// Observe/EnsureStarted/FailureReason/Cleanup shape used by
// environment/build.go and repositories/ exec/sync Jobs. Keeping it local here
// avoids pulling cross-package Job abstractions into this workspace refactor;
// consolidate once a dedicated pkg/k8s/jobrun extraction slice is scheduled.

const (
	archiveFailureRetryDelay   = 30 * time.Second
	suspendHoldScheduleTimeout = 15 * time.Second
	archivedHomeMessage        = "Workspace home volume is archived in S3"
)

// Archiver coordinates S3 storage-archive hold Pods, push/restore Jobs, scoped
// STS credential Secrets, and deletion cleanup without mutating ws.Raw.Status.
type Archiver struct {
	client storagearchive.Client
	clk    clock.PassiveClock
}

// NewArchiver constructs an Archiver with its STS/S3 client and clock.
func NewArchiver(archiveClient storagearchive.Client, clk clock.PassiveClock) *Archiver {
	return &Archiver{client: archiveClient, clk: reconcilex.ClockOrReal(clk)}
}

// SyncSuspended advances warm-suspend hold Pods, delayed S3 archive push Jobs,
// and archived PVC cleanup once a Workspace's runtime Pod has stopped.
func (a *Archiver) SyncSuspended(session reconcilex.Session, ws *Workspace, checkpoint func(reason, message string) error) error {
	raw, plan := ws.Raw, ws.Plan

	if !storagearchive.Enabled(raw) || !ws.IsLinux() {
		var err error
		if raw.Status.StorageArchive != nil {
			err = cleanupSuspended(session, ws, true, false)
		} else {
			err = dockerclaims.DeleteEphemeralOf(session, raw)
		}
		if err != nil {
			return err
		}

		return reconcilex.PermanentRejection(workspaceobj.ReasonSuspended, "Workspace runtime is suspended")
	}

	if storagearchive.IsArchived(raw) {
		err := cleanupSuspended(session, ws, true, true)
		if err != nil {
			return err
		}

		return archivedRejection(ws, raw.Status.StorageArchive.DeepCopy())
	}

	// Never create archive-hold/push Pods against an unbound or restoring PVC.
	if plan.HomeClaimUnbound || storagearchive.IsRestoring(raw) {
		hasSnap := raw.Status.StorageArchive != nil && raw.Status.StorageArchive.SnapshotID != ""

		err := cleanupSuspended(session, ws, true, hasSnap)
		if err != nil {
			return err
		}
		if hasSnap {
			return archivedRejection(ws, archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, ""))
		}

		return reconcilex.PermanentRejection(workspaceobj.ReasonSuspended, "Workspace runtime is suspended")
	}

	now := a.clk.Now()

	var elapsed time.Duration
	if raw.Status.SuspendedAt != nil {
		elapsed = now.Sub(raw.Status.SuspendedAt.Time)
	}

	after := plan.ManagerConfig.StorageArchive.AfterSuspended(raw.Spec.Storage.Archive)
	archiving := raw.Status.StorageArchive != nil && raw.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving

	if !archiving && elapsed < after {
		err := a.ensureHoldPod(session, ws)
		if err != nil {
			return err
		}

		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "")

		return reconcilex.RetryableRejection(workspaceobj.ReasonSuspended, "Workspace runtime is warm-suspended before S3 archive", after-elapsed)
	}

	return a.syncPushJob(session, ws, now, checkpoint)
}

// EnsureHoldPodForSuspend ensures a node-pinned warm-suspend hold Pod is
// scheduled before the controller deletes the runtime Pod so Karpenter never
// observes a zero-protected-Pod window on a node carrying a local Home PVC.
// Returns (false, nil) while waiting for the newly created hold Pod to be
// scheduled; falls back to (true, nil) if the hold Pod is reported
// Unschedulable or exceeds suspendHoldScheduleTimeout so suspend never
// deadlocks on a full node or wedged scheduler.
func (a *Archiver) EnsureHoldPodForSuspend(session reconcilex.Session, ws *Workspace) (bool, error) {
	raw, plan := ws.Raw, ws.Plan
	if !storagearchive.Enabled(raw) || !ws.IsLinux() || !ws.HomeBound() ||
		storagearchive.IsArchived(raw) || storagearchive.IsRestoring(raw) ||
		plan == nil || plan.HomeClaimName == "" || ws.HomeNode() == "" {
		return true, nil
	}

	hold := new(corev1.Pod)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.HoldPodName(raw)}, hold)
	if err != nil {
		return false, fmt.Errorf("get archive hold Pod: %w", err)
	}
	if !found {
		mgrCfg := plan.ManagerConfig
		built := storagearchive.BuildHoldPod(
			raw,
			plan.HomeClaimName,
			plan.HomeBlockVolume,
			mgrCfg.StorageArchive,
			mgrCfg.ArchivePlacement(raw, plan),
			storagearchive.WithHoldNodeName(ws.HomeNode()),
		)

		err = archiveartifacts.CreateOwned(session, raw, built, "archive hold Pod")
		if err != nil {
			return false, err
		}

		return false, nil
	}

	err = archiveartifacts.CheckOwner(raw, hold)
	if err != nil {
		return false, err
	}
	if !hold.DeletionTimestamp.IsZero() {
		return false, nil
	}

	return holdPodReadyForSuspend(session, hold, a.clk.Now()), nil
}

func holdPodReadyForSuspend(session reconcilex.Session, hold *corev1.Pod, now time.Time) bool {
	if hold.Spec.NodeName != "" {
		return true
	}

	for _, cond := range hold.Status.Conditions {
		if cond.Type == corev1.PodScheduled &&
			cond.Status == corev1.ConditionFalse &&
			cond.Reason == corev1.PodReasonUnschedulable {
			logf.FromContext(session).Info(
				"Warm-suspend hold Pod is unschedulable; proceeding to stop runtime Pod",
				"pod", hold.Name,
				"message", cond.Message,
			)

			return true
		}
	}

	if !hold.CreationTimestamp.IsZero() {
		if waited := now.Sub(hold.CreationTimestamp.Time); waited >= suspendHoldScheduleTimeout {
			logf.FromContext(session).Info(
				"Timed out waiting for warm-suspend hold Pod to schedule; proceeding to stop runtime Pod",
				"pod", hold.Name,
				"waited", waited,
			)

			return true
		}
	}

	return false
}

// CleanupForTerminatingHome removes Workspace-owned archive helper Pods, Jobs,
// and credential Secrets when the Home PVC is terminating so none of them keep
// kubernetes.io/pvc-protection alive on the claim.
func (a *Archiver) CleanupForTerminatingHome(session reconcilex.Session, ws *Workspace) error {
	if !storagearchive.Enabled(ws.Raw) && ws.Raw.Status.StorageArchive == nil {
		return nil
	}

	_, err := deleteArchiveArtifacts(session, ws.Raw, true)

	return err
}

// FinalizeSucceededPushWithMissingHome recovers a Workspace stuck in
// State==Archiving after its local Home PVC disappeared (for example when a
// node-local CSI controller deleted the PVC right after the push Job succeeded)
// by persisting Archived from the completed owned push Job and cleaning up
// leftover archive artifacts. Returns (false, nil) when no owned succeeded push
// Job exists so real volume loss still reports VolumeClaimLost.
func (a *Archiver) FinalizeSucceededPushWithMissingHome(
	session reconcilex.Session,
	ws *Workspace,
	checkpoint func(reason, message string) error,
) (bool, error) {
	raw, plan := ws.Raw, ws.Plan
	if !storagearchive.Enabled(raw) || !ws.IsLinux() || !storagearchive.IsArchiving(raw) {
		return false, nil
	}

	job := new(batchv1.Job)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.PushJobName(raw)}, job)
	if err != nil {
		return false, fmt.Errorf("get Workspace archive Job: %w", err)
	}
	if !found || !metav1.IsControlledBy(job, raw) || !storagearchive.JobSucceeded(job) {
		return false, nil
	}

	plan.HomeClaimMissing = true

	err = a.completePushJob(session, ws, job, a.clk.Now(), checkpoint)
	if err != nil {
		return false, err
	}

	return true, nil
}

// ReleaseHoldOnScheduledPod deletes any leftover warm-suspend hold Pod once the
// waking runtime Pod is scheduled on a node (or Ready) and holds its own
// do-not-disrupt protection. Reads from the informer cache first so steady-state
// reconciles issue no extra live API calls.
func (a *Archiver) ReleaseHoldOnScheduledPod(session reconcilex.Session, ws *Workspace) error {
	raw := ws.Raw
	if !ws.IsLinux() || (!storagearchive.Enabled(raw) && raw.Status.StorageArchive == nil) {
		return nil
	}

	key := client.ObjectKey{
		Namespace: raw.Namespace,
		Name:      storagearchive.HoldPodName(raw),
	}

	hold, err := session.Kube().GetCachedOne[*corev1.Pod](session, key)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get archive hold Pod: %w", err)
	}

	_, err = archiveartifacts.DeleteObservedOwned(session, raw, hold, "archive hold Pod")

	return err
}

// PrepareWake cancels any hold Pod or in-flight push Job, drives standalone
// restore Jobs to completion, or attaches an initContainer restore plan onto ws.Plan.
func (a *Archiver) PrepareWake(session reconcilex.Session, ws *Workspace, checkpoint func(reason, message string) error) error {
	raw, plan := ws.Raw, ws.Plan

	removedHold, err := reconcileHoldBeforeTransition(session, ws, storagearchive.Enabled(raw))
	if err != nil {
		return err
	}
	if !removedHold && (!plan.HomeBlockVolume || plan.HomeReadWriteOncePod) {
		return reconcilex.RetryableRejection(workspaceobj.ReasonProvisioning, "Stopping warm-suspend hold Pod before wake", workspaceobj.DefaultDependencyRequeue)
	}
	if storagearchive.Enabled(raw) {
		err = cancelJobBeforeWake(session, raw, storagearchive.PushJobName(raw), "archive push Job", "Cancelling in-flight archive Job before wake")
		if err != nil {
			return err
		}
	}
	if !ws.IsLinux() || raw.Status.StorageArchive == nil {
		return nil
	}

	restoreJobName := storagearchive.RestoreJobName(raw)
	if !storagearchive.Enabled(raw) {
		return cancelJobBeforeWake(session, raw, restoreJobName, "archive restore Job", "Cancelling in-flight archive restore Job before wake")
	}

	state := raw.Status.StorageArchive.State
	if state != workspacesv1alpha1.WorkspaceStorageArchiveStateArchived && state != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring {
		removed, err := deleteArchiveObj[*batchv1.Job](session, raw, restoreJobName, "archive restore Job")
		if err != nil || removed {
			return err
		}

		return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
	}

	archiveCfg := plan.ManagerConfig.StorageArchive
	job := new(batchv1.Job)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: restoreJobName}, job)
	if err != nil {
		return fmt.Errorf("get Workspace archive restore Job: %w", err)
	}
	if found {
		return a.syncObservedRestoreJob(session, ws, job, archiveCfg, checkpoint)
	}

	snapID := raw.Status.StorageArchive.SnapshotID
	useJob := archiveCfg.UseRestoreJob() || storagearchive.UseExt4BlockRestore(snapID, plan.HomeBlockVolume)

	if !useJob && storagearchive.IsExt4BlockSnapshot(snapID) && !plan.HomeBlockVolume {
		return errors.New("cannot restore ext4-block archive snapshot onto a Filesystem home PVC")
	}

	target, repoPass, err := resolveArchiveTargetAndPass(raw, archiveCfg, useJob && storagearchive.UseExt4BlockRestore(snapID, plan.HomeBlockVolume))
	if err != nil {
		return err
	}

	_, err = a.ensureCredsSecret(session, raw, target, repoPass, archiveCfg)
	if err != nil {
		return err
	}

	if useJob {
		restoreJob := storagearchive.BuildRestoreJob(
			raw, plan.HomeClaimName, plan.HomeBlockVolume, plan.RCKubeImage, archiveCfg, target,
			plan.ManagerConfig.ArchivePlacement(raw, plan),
		)

		return launchArchiveJob(
			session, ws, restoreJob, "archive restore Job", "Created Workspace S3 archive restore Job",
			workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "Restoring", "Restoring Workspace home volume from S3",
		)
	}

	plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")
	plan.RestoreArchive = &storagearchive.RestorePlan{
		Target:          target,
		SecretName:      storagearchive.CredsSecretName(raw),
		KopiaImage:      archiveCfg.KopiaImageOrDefault(),
		HomeBlockVolume: plan.HomeBlockVolume,
		Config:          archiveCfg,
		Override:        raw.Spec.Storage.Archive,
	}

	return nil
}

// EnsureRestoreCredsFresh refreshes the scoped STS credentials Secret while a
// Workspace is restoring via initContainer and restore-home has not yet exited 0.
func (a *Archiver) EnsureRestoreCredsFresh(session reconcilex.Session, ws *Workspace) (time.Duration, error) {
	raw := ws.Raw
	if !storagearchive.Enabled(raw) || !storagearchive.IsRestoring(raw) || !ws.IsLinux() ||
		!storagearchive.PodHasRestoreInitContainer(ws.Pod) || storagearchive.RestoreInitSucceeded(ws.Pod) {
		return 0, nil
	}

	return a.refreshRestoreCredsSecret(session, raw, ws.Plan.ManagerConfig.StorageArchive)
}

// MarkActive cleans up leftover archive creds Secret on Ready and marks Active.
func (a *Archiver) MarkActive(session reconcilex.Session, ws *Workspace) error {
	raw := ws.Raw
	if !storagearchive.Enabled(raw) {
		return nil
	}
	if storagearchive.IsRestoring(raw) ||
		(raw.Status.StorageArchive != nil && raw.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving) {
		err := archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
		if err != nil {
			return err
		}
	}

	ws.Plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, "")

	return nil
}

// CleanupForDeletion deletes owned archive Pods, Jobs, credential Secrets, and
// the S3 prefix when a Workspace is being deleted.
func (a *Archiver) CleanupForDeletion(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, archiveCfg storagearchive.Config) (bool, error) {
	if !storagearchive.Enabled(ws) && ws.Status.StorageArchive == nil {
		return true, nil
	}

	allRemoved, err := deleteArchiveArtifacts(session, ws, true)
	if err != nil || !allRemoved {
		return false, err
	}
	if storagearchive.Enabled(ws) && a.client != nil {
		if target := archiveCfg.ResolveTarget(ws); target.Bucket != "" {
			err = a.client.DeletePrefix(session, target.Bucket, target.Region, target.Prefix)
			if err != nil {
				return false, fmt.Errorf("delete Workspace S3 archive prefix: %w", err)
			}
		}
	}

	return true, nil
}

func (a *Archiver) syncPushJob(session reconcilex.Session, ws *Workspace, now time.Time, checkpoint func(reason, message string) error) error {
	raw, plan := ws.Raw, ws.Plan
	archiveCfg := plan.ManagerConfig.StorageArchive

	target, repoPass, err := resolveArchiveTargetAndPass(raw, archiveCfg, archiveCfg.UseExt4BlockPush(plan.HomeBlockVolume))
	if err != nil {
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, err.Error())
		return reconcilex.PermanentRejection("ArchiveConfigInvalid", err.Error())
	}

	removedHold, err := reconcileHoldBeforeTransition(session, ws, true)
	if err != nil {
		return err
	}
	if !removedHold {
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")
		return reconcilex.RetryableRejection("Archiving", "Stopping warm-suspend hold Pod before S3 archive", workspaceobj.DefaultDependencyRequeue)
	}

	job := new(batchv1.Job)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.PushJobName(raw)}, job)
	if err != nil {
		return fmt.Errorf("get Workspace archive Job: %w", err)
	}

	if !found {
		_, err = a.ensureCredsSecret(session, raw, target, repoPass, archiveCfg)
		if err != nil {
			return err
		}

		pushJob := storagearchive.BuildPushJob(
			raw, plan.HomeClaimName, plan.HomeBlockVolume, plan.RCKubeImage, archiveCfg, target,
			plan.ManagerConfig.ArchivePlacement(raw, plan),
		)

		return launchArchiveJob(
			session, ws, pushJob, "archive Job", "Created Workspace S3 archive Job",
			workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "Archiving", "Archiving Workspace home volume to S3",
		)
	}

	err = archiveartifacts.CheckOwner(raw, job)
	if err != nil {
		return err
	}

	switch {
	case storagearchive.JobSucceeded(job):
		err = a.completePushJob(session, ws, job, now, checkpoint)
		if err != nil {
			return err
		}

		return reconcilex.Stop()

	case storagearchive.JobFailed(job):
		err = recordArchiveJobFailure(session, ws, job, "archive Job", "keeping local PVC intact for retry", workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "ArchiveFailed", checkpoint)
		if err != nil {
			return err
		}

		err = cleanupPushJobArtifacts(session, raw, job, true)
		if err != nil {
			return err
		}

		err = a.ensureHoldPod(session, ws)
		if err != nil {
			return fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
		}

		return reconcilex.RequeueAfter(archiveFailureRetryDelay)

	default:
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")
		return reconcilex.RetryableRejection("Archiving", "Archiving Workspace home volume to S3", workspaceobj.DefaultDependencyRequeue)
	}
}

func (a *Archiver) syncObservedRestoreJob(session reconcilex.Session, ws *Workspace, job *batchv1.Job, archiveCfg storagearchive.Config, checkpoint func(reason, message string) error) error {
	raw, plan := ws.Raw, ws.Plan

	err := archiveartifacts.CheckOwner(raw, job)
	if err != nil {
		return err
	}

	switch {
	case storagearchive.JobSucceeded(job):
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, "")

		err = runCheckpoint(checkpoint, workspaceobj.ReasonProvisioning, "Workspace home volume restored; cleaning up restore Job")
		if err != nil {
			return err
		}

		removed, err := archiveartifacts.DeleteObservedOwned(session, raw, job, "archive restore Job")
		if err != nil {
			return err
		}

		err = archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
		if err != nil {
			return err
		}

		logf.FromContext(session).Info("Completed Workspace S3 archive restore Job", "job", job.Name)
		if !removed {
			return reconcilex.RequeueAfter(workspaceobj.DefaultDependencyRequeue)
		}

		return nil

	case storagearchive.JobFailed(job):
		err = recordArchiveJobFailure(session, ws, job, "archive restore Job", "will retry", workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "RestoreFailed", checkpoint)
		if err != nil {
			return err
		}

		_, err = archiveartifacts.DeleteObservedOwned(session, raw, job, "archive restore Job")
		if err != nil {
			return err
		}

		return reconcilex.RequeueAfter(archiveFailureRetryDelay)

	default:
		requeue := workspaceobj.DefaultDependencyRequeue

		credsRequeue, err := a.refreshRestoreCredsSecret(session, raw, archiveCfg)
		if err != nil {
			return err
		}
		if credsRequeue > 0 && credsRequeue < requeue {
			requeue = credsRequeue
		}

		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")

		return reconcilex.RetryableRejection("Restoring", "Restoring Workspace home volume from S3", requeue)
	}
}

func (a *Archiver) ensureHoldPod(session reconcilex.Session, ws *Workspace) error {
	raw, plan := ws.Raw, ws.Plan
	if plan == nil || plan.HomeClaimName == "" {
		return nil
	}

	pod := new(corev1.Pod)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.HoldPodName(raw)}, pod)
	if err != nil {
		return fmt.Errorf("get archive hold Pod: %w", err)
	}
	if found {
		return archiveartifacts.CheckOwner(raw, pod)
	}

	mgrCfg := plan.ManagerConfig
	hold := storagearchive.BuildHoldPod(
		raw,
		plan.HomeClaimName,
		plan.HomeBlockVolume,
		mgrCfg.StorageArchive,
		mgrCfg.ArchivePlacement(raw, plan),
		storagearchive.WithHoldNodeName(ws.HomeNode()),
	)

	return archiveartifacts.CreateOwned(session, raw, hold, "archive hold Pod")
}

func (a *Archiver) ensureCredsSecret(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, target storagearchive.Target, repoPass string, archiveCfg storagearchive.Config) (time.Time, error) {
	if a.client == nil {
		return time.Time{}, errors.New("storage archive client is not configured")
	}

	sessionDuration := archiveCfg.SessionDurationOrDefault()

	creds, err := a.client.MintScopedCredentials(session, target.Bucket, target.Region, target.Prefix, sessionDuration)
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

	var expiresAt time.Time
	if creds.SessionToken != "" {
		data[storagearchive.SecretKeySessionToken] = []byte(creds.SessionToken)

		expiresAt = creds.Expiration.UTC()
		if expiresAt.IsZero() {
			expiresAt = a.clk.Now().UTC().Add(sessionDuration)
		}
	}

	key := client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.CredsSecretName(ws)}

	existing, err := session.Kube().GetOne[*corev1.Secret](session, key)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return time.Time{}, fmt.Errorf("get archive creds Secret: %w", err)
		}

		secret := &corev1.Secret{
			Name:        key.Name,
			Namespace:   ws.Namespace,
			Annotations: applyCredsExpiryAnnotation(nil, expiresAt),
			Labels:      map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			Type:        corev1.SecretTypeOpaque,
			Data:        data,
		}

		return expiresAt, archiveartifacts.CreateOwned(session, ws, secret, "archive creds Secret")
	}

	existing.Data, existing.StringData = data, nil
	existing.Annotations = applyCredsExpiryAnnotation(existing.Annotations, expiresAt)

	err = session.Kube().Client().Update(session, existing)
	if err != nil {
		return time.Time{}, fmt.Errorf("update archive creds Secret: %w", err)
	}

	return expiresAt, nil
}

func (a *Archiver) refreshRestoreCredsSecret(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, archiveCfg storagearchive.Config) (time.Duration, error) {
	key := client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.CredsSecretName(ws)}

	secret, err := session.Kube().GetOne[*corev1.Secret](session, key)
	if err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get archive creds Secret: %w", err)
	}

	now := a.clk.Now().UTC()
	if err == nil {
		expiresAt, hasExpiry := storagearchive.CredsExpiresAt(secret)
		if !hasExpiry && !storagearchive.SecretHasSessionToken(secret) {
			return 0, nil
		}
		if hasExpiry {
			if refreshAt := expiresAt.Add(-storagearchive.CredsRefreshMargin); now.Before(refreshAt) {
				return refreshAt.Sub(now), nil
			}
		}
	}

	isBlock := ws.Status.StorageArchive != nil && storagearchive.IsExt4BlockSnapshot(ws.Status.StorageArchive.SnapshotID)

	target, repoPass, err := resolveArchiveTargetAndPass(ws, archiveCfg, isBlock)
	if err != nil {
		return 0, err
	}

	expiresAt, err := a.ensureCredsSecret(session, ws, target, repoPass, archiveCfg)
	if err != nil {
		return 0, err
	}

	logf.FromContext(session).Info("Refreshed archive restore STS credentials Secret", "secret", key.Name)

	if expiresAt.IsZero() {
		return 0, nil
	}
	if delay := expiresAt.Add(-storagearchive.CredsRefreshMargin).Sub(now); delay > 0 {
		return delay, nil
	}

	return workspaceobj.DefaultDependencyRequeue, nil
}

func launchArchiveJob(
	session reconcilex.Session, ws *Workspace, job *batchv1.Job, kind, logMsg string,
	state workspacesv1alpha1.WorkspaceStorageArchiveState, reason, message string,
) error {
	err := archiveartifacts.CreateOwned(session, ws.Raw, job, kind)
	if err != nil {
		return err
	}

	logf.FromContext(session).Info(logMsg, "job", job.Name)

	ws.Plan.StorageArchiveStatus = archiveStatusWithSnapshot(ws.Raw, state, "")

	return reconcilex.RetryableRejection(reason, message, workspaceobj.DefaultDependencyRequeue)
}

func applyCredsExpiryAnnotation(annotations map[string]string, expiresAt time.Time) map[string]string {
	if expiresAt.IsZero() {
		delete(annotations, storagearchive.CredsExpiresAtAnnotation)
		return annotations
	}
	if annotations == nil {
		annotations = map[string]string{}
	}

	annotations[storagearchive.CredsExpiresAtAnnotation] = expiresAt.Format(time.RFC3339)

	return annotations
}

// reconcileHoldBeforeTransition inspects any existing warm-suspend hold Pod
// before waking or launching an archive push Job. When keepNodePinned is true
// and the hold Pod is node-pinned (not mounting the Home PVC), it verifies
// ownership and leaves the hold Pod running to overlap the handoff with zero
// disruption-protection gap, returning (true, nil). Otherwise it deletes the
// legacy PVC-mounting hold Pod and returns whether removal has completed.
func reconcileHoldBeforeTransition(session reconcilex.Session, ws *Workspace, keepNodePinned bool) (bool, error) {
	raw, plan := ws.Raw, ws.Plan
	holdKey := client.ObjectKey{
		Namespace: raw.Namespace,
		Name:      storagearchive.HoldPodName(raw),
	}
	holdPod := new(corev1.Pod)

	holdFound, err := archiveartifacts.FindOneLive(session, holdKey, holdPod)
	if err != nil {
		return false, fmt.Errorf("get archive hold Pod: %w", err)
	}
	if !holdFound {
		return true, nil
	}
	if keepNodePinned && storagearchive.IsNodePinnedHoldPod(holdPod, plan.HomeClaimName) {
		err = archiveartifacts.CheckOwner(raw, holdPod)
		if err != nil {
			return false, err
		}

		return true, nil
	}

	return archiveartifacts.DeleteObservedOwned(session, raw, holdPod, "archive hold Pod")
}

func deleteArchiveObj[T client.Object](session reconcilex.Session, raw *workspacesv1alpha1.Workspace, name, kind string) (bool, error) {
	return archiveartifacts.DeleteOwnedLive[T](session, raw, client.ObjectKey{Namespace: raw.Namespace, Name: name}, kind)
}

func runCheckpoint(checkpoint func(reason, message string) error, reason, message string) error {
	if checkpoint == nil {
		return nil
	}

	return checkpoint(reason, message)
}

func cancelJobBeforeWake(session reconcilex.Session, raw *workspacesv1alpha1.Workspace, jobName, kind, msg string) error {
	removed, err := deleteArchiveObj[*batchv1.Job](session, raw, jobName, kind)
	if err != nil || removed {
		return err
	}

	err = archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
	if err != nil {
		return err
	}

	return reconcilex.RetryableRejection(workspaceobj.ReasonProvisioning, msg, workspaceobj.DefaultDependencyRequeue)
}

func resolveArchiveTargetAndPass(raw *workspacesv1alpha1.Workspace, archiveCfg storagearchive.Config, isBlock bool) (storagearchive.Target, string, error) {
	target := archiveCfg.ResolveTarget(raw)

	err := storagearchive.ValidateTarget(target)
	if err != nil {
		return storagearchive.Target{}, "", err
	}
	if isBlock && strings.TrimSpace(archiveCfg.RepoPasswordSecret) == "" {
		return target, "", nil
	}

	repoPass, err := archiveCfg.DeriveRepoPassword(raw)
	if err != nil {
		return storagearchive.Target{}, "", err
	}

	return target, repoPass, nil
}

func recordArchiveJobFailure(
	session reconcilex.Session, ws *Workspace, job *batchv1.Job,
	subject, tail string, state workspacesv1alpha1.WorkspaceStorageArchiveState, reason string,
	checkpoint func(reason, message string) error,
) error {
	detail := formatJobFailureReason(session, job, subject, tail)
	ws.Plan.StorageArchiveStatus = archiveStatusWithSnapshot(ws.Raw, state, detail)

	return runCheckpoint(checkpoint, reason, detail)
}

func cleanupSuspended(session reconcilex.Session, ws *Workspace, includeHold, dropHome bool) error {
	_, err := deleteArchiveArtifacts(session, ws.Raw, includeHold)
	if err != nil {
		return err
	}
	if dropHome {
		err = deleteArchivedHome(session, ws)
		if err != nil {
			return err
		}
	}

	return dockerclaims.DeleteEphemeralOf(session, ws.Raw)
}

func archivedRejection(ws *Workspace, status *workspacesv1alpha1.WorkspaceStorageArchiveStatus) error {
	ws.Plan.StorageArchiveStatus = status
	ws.Plan.SetStorage(metav1.ConditionTrue, "Archived", archivedHomeMessage)

	return reconcilex.PermanentRejection(workspaceobj.ReasonSuspended, archivedHomeMessage)
}

func cleanupPushJobArtifacts(session reconcilex.Session, raw *workspacesv1alpha1.Workspace, job *batchv1.Job, logSecretErr bool) error {
	err := archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
	if err != nil {
		if !logSecretErr {
			return err
		}

		logf.FromContext(session).Error(err, "Failed to clean up archive creds Secret after failed archive Job")
	}

	_, err = archiveartifacts.DeleteObservedOwned(session, raw, job, "archive push Job")
	if err != nil {
		return err
	}

	_, err = deleteArchiveObj[*batchv1.Job](session, raw, storagearchive.RestoreJobName(raw), "archive restore Job")

	return err
}

func deleteArchiveArtifacts(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, includeHold bool) (bool, error) {
	allRemoved := true
	if includeHold {
		removed, err := deleteArchiveObj[*corev1.Pod](session, ws, storagearchive.HoldPodName(ws), "archive hold Pod")
		if err != nil {
			return false, err
		}

		allRemoved = removed
	}

	for _, job := range [2][2]string{
		{storagearchive.PushJobName(ws), "archive push Job"},
		{storagearchive.RestoreJobName(ws), "archive restore Job"},
	} {
		removed, err := deleteArchiveObj[*batchv1.Job](session, ws, job[0], job[1])
		if err != nil {
			return false, err
		}

		allRemoved = allRemoved && removed
	}

	err := archiveartifacts.DeleteSecret(session, ws.Namespace, storagearchive.CredsSecretName(ws))

	return allRemoved, err
}

func deleteArchivedHome(session reconcilex.Session, ws *Workspace) error {
	plan := ws.Plan
	if plan.HomeClaimMissing || plan.HomeClaimName == "" {
		return nil
	}

	deleted, err := homeclaims.DeleteWithUID(session, ws.Raw.Namespace, plan.HomeClaimName, plan.HomeClaimUID)
	if err != nil {
		return fmt.Errorf("delete archived home PVC: %w", err)
	}
	if deleted {
		logf.FromContext(session).Info("Deleted archived Workspace home PVC", "pvc", plan.HomeClaimName)
	}

	return nil
}

func archiveStatusWithSnapshot(ws *workspacesv1alpha1.Workspace, state workspacesv1alpha1.WorkspaceStorageArchiveState, lastError string) *workspacesv1alpha1.WorkspaceStorageArchiveStatus {
	status := &workspacesv1alpha1.WorkspaceStorageArchiveStatus{State: state, LastError: lastError}
	if ws.Status.StorageArchive != nil {
		status.SnapshotID = ws.Status.StorageArchive.SnapshotID
		status.ArchivedAt = ws.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return status
}

func (a *Archiver) completePushJob(
	session reconcilex.Session,
	ws *Workspace,
	job *batchv1.Job,
	now time.Time,
	checkpoint func(reason, message string) error,
) error {
	raw, plan := ws.Raw, ws.Plan
	archivedAt := metav1.NewTime(now)

	// Persist Archived BEFORE deleting the local PVC and hold Pod so a crash
	// or node disruption cannot leave the Workspace in VolumeClaimLost with
	// State==Archiving.
	plan.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
		SnapshotID: readArchiveJobSnapshotID(session, job),
		ArchivedAt: &archivedAt,
	}
	plan.SetStorage(metav1.ConditionTrue, "Archived", archivedHomeMessage)

	err := runCheckpoint(checkpoint, workspaceobj.ReasonSuspended, archivedHomeMessage)
	if err != nil {
		return err
	}

	err = cleanupPushJobArtifacts(session, raw, job, false)
	if err != nil {
		return err
	}

	err = deleteArchivedHome(session, ws)
	if err != nil {
		return err
	}

	err = dockerclaims.DeleteEphemeralOf(session, raw)
	if err != nil {
		return err
	}

	// Delete any node-pinned hold Pod LAST, after Archived is persisted and
	// local volumes are deleted, so the node remains protected from Karpenter
	// disruption throughout the push completion handoff.
	_, err = deleteArchiveObj[*corev1.Pod](session, raw, storagearchive.HoldPodName(raw), "archive hold Pod")

	return err
}

func readArchiveJobSnapshotID(session reconcilex.Session, job *batchv1.Job) string {
	term := archiveartifacts.FindJobTerminatedStatusLive(session, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode == 0 && strings.TrimSpace(t.Message) != ""
	})
	if term != nil {
		if candidate := strings.TrimSpace(term.Message); storagearchive.IsValidSnapshotID(candidate) {
			return candidate
		}
	}

	if storagearchive.IsBlockPushJob(job) {
		return storagearchive.Ext4BlockSnapshotPrefix + "latest"
	}

	return "latest"
}

// formatJobFailureReason reports only exit code and container Reason (never
// raw termination message text) so credentials cannot leak into status.
func formatJobFailureReason(session reconcilex.Session, job *batchv1.Job, subject, tail string) string {
	term := archiveartifacts.FindJobTerminatedStatusLive(session, job, func(t *corev1.ContainerStateTerminated) bool {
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
