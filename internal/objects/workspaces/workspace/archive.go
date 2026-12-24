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
	"sync"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/archiveartifacts"
	"github.com/nekomeowww/rc/internal/models/dockerclaims"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	"github.com/nekomeowww/rc/internal/models/volumesnapshots"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// REVIEW: Archiver's short-lived Push/Restore Job lifecycle duplicates the
// Observe/EnsureStarted/FailureReason/Cleanup shape used by
// environment/build.go and repositories/ exec/sync Jobs. Keeping it local here
// avoids pulling cross-package Job abstractions into this workspace refactor;
// consolidate once a dedicated pkg/k8s/jobrun extraction slice is scheduled.

const (
	archiveFailureRetryInitial    = 30 * time.Second
	archiveFailureRetryMax        = 15 * time.Minute
	suspendHoldScheduleTimeout    = 15 * time.Second
	archivedHomeMessage           = "Workspace home volume is archived in S3"
	archivedVolumeSnapshotMessage = "Workspace home volume is archived as a VolumeSnapshot"
)

type archiveRetryPhase string

const (
	archiveRetryPhasePush    archiveRetryPhase = "push"
	archiveRetryPhaseRestore archiveRetryPhase = "restore"
)

// ArchivedHomeStatusMessage returns the user-facing StorageReady/Ready status
// message describing ws's archived home backend.
func (ws *Workspace) ArchivedHomeStatusMessage() string {
	if ws != nil && ws.Raw != nil && ws.Raw.Status.StorageArchive != nil &&
		storagearchive.IsVolumeSnapshot(ws.Raw.Status.StorageArchive.SnapshotID) {
		return archivedVolumeSnapshotMessage
	}

	return archivedHomeMessage
}

type archiveRetryKey struct {
	uid   types.UID
	phase archiveRetryPhase
}

type archiveRetryEntry struct {
	attempts int
	delay    time.Duration
	retryAt  time.Time
}

type snapshotFallbackEntry struct {
	snapshotName     string
	storageClassName string
}

// Archiver coordinates storage-archive hold Pods, push/restore Jobs, CSI
// VolumeSnapshots, scoped STS credential Secrets, failure backoff, and
// deletion cleanup without mutating ws.Raw.Status.
type Archiver struct {
	client storagearchive.Client
	clk    clock.PassiveClock

	mu                sync.Mutex
	retries           map[archiveRetryKey]archiveRetryEntry
	snapshotFallbacks map[types.UID]snapshotFallbackEntry
}

// NewArchiver constructs an Archiver with its STS/S3 client and clock.
func NewArchiver(archiveClient storagearchive.Client, clk clock.PassiveClock) *Archiver {
	return &Archiver{client: archiveClient, clk: reconcilex.ClockOrReal(clk)}
}

// snapshotSourceMode returns no constraint for non-CSI archives. Older
// snapshots need a live lookup until the next archived status is persisted.
func snapshotSourceMode(session reconcilex.Session, raw *workspacesv1alpha1.Workspace) (corev1.PersistentVolumeMode, error) {
	archive := raw.Status.StorageArchive
	name, ok := storagearchive.VolumeSnapshotNameFromID(archive.SnapshotID)
	if !ok {
		return "", nil
	}
	if archive.SourceVolumeMode != "" {
		return archive.SourceVolumeMode, nil
	}

	return volumesnapshots.ResolveSourceMode(session, raw, name)
}

// ResolveVolumeSnapshotRestore returns the source VolumeSnapshot name and
// StorageClass override (empty if the Workspace's default StorageClass should
// be used) when ws is waking from a CSI VolumeSnapshot archive.
func (a *Archiver) ResolveVolumeSnapshotRestore(ws *Workspace) (string, string) {
	if !homeclaims.RecoverableFromArchive(ws.Raw) {
		return "", ""
	}

	snapName, ok := storagearchive.VolumeSnapshotNameFromID(ws.Raw.Status.StorageArchive.SnapshotID)
	if !ok {
		return "", ""
	}

	if fallbackSC := a.snapshotFallback(ws.Raw.UID, snapName); fallbackSC != "" {
		return snapName, fallbackSC
	}

	policy := ws.Plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshot(ws.Raw)

	return snapName, policy.RestoreStorageClassName
}

// TryVolumeSnapshotFallback switches an unbound VolumeSnapshot-restored Home
// PVC from a failing StorageClass (for example when VolumeInitializationRate
// quota is exhausted) to the configured fallback StorageClass. It re-validates
// the Home PVC live and guards deletion with UID+ResourceVersion preconditions
// so a PVC that concurrently transitioned to Bound is never deleted.
func (a *Archiver) TryVolumeSnapshotFallback(session reconcilex.Session, ws *Workspace) (bool, error) {
	snapName, ok := homeclaims.SourceSnapshot(ws.Home)
	if !ok {
		return false, nil
	}

	fallbackSC := ws.Plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshot(ws.Raw).FallbackStorageClassName
	currentSC := ptr.Deref(ws.Home.Spec.StorageClassName, "")
	if fallbackSC == "" || fallbackSC == currentSC {
		return false, nil
	}

	isProvFailed, err := volumeclaim.HasLatestWarningReason(session, session.Kube().Client(), ws.Home, "ProvisioningFailed")
	if err != nil || !isProvFailed {
		return false, err
	}

	_, liveHome, err := homeclaims.FindOneLiveOf(session, ws.Raw)
	if err != nil {
		if volumeclaim.IsTerminating(err) {
			msg := "Waiting for failed VolumeSnapshot home PVC to finish terminating before fallback retry"
			ws.Plan.SetStorage(metav1.ConditionFalse, "VolumeSnapshotFallback", msg)

			return true, workspaceobj.Block("VolumeSnapshotFallback", msg)
		}

		return true, fmt.Errorf("re-fetch Workspace home PVC for VolumeSnapshot fallback: %w", err)
	}
	if liveHome == nil || homeclaims.IsBound(liveHome) || liveHome.UID != ws.Home.UID {
		a.ClearSnapshotFallback(ws.Raw.UID)

		// The PVC event of the change wakes the next pass.
		return true, workspaceobj.Block(workspaceobj.ReasonProvisioning, "Workspace home volume changed while checking the VolumeSnapshot fallback")
	}

	a.setSnapshotFallback(ws.Raw.UID, snapName, fallbackSC)

	err = ws.LoadPodLive(session)
	if err != nil {
		return true, fmt.Errorf("get Workspace runtime Pod for VolumeSnapshot fallback: %w", err)
	}
	if ws.Pod != nil && ws.PodOwned() && !conditions.IsPodReady(ws.Pod) && ws.Pod.DeletionTimestamp.IsZero() {
		err = ws.DeletePod(session)
		if err != nil {
			return true, fmt.Errorf("delete Workspace runtime Pod for VolumeSnapshot fallback: %w", err)
		}
	}

	precond := client.Preconditions{UID: &liveHome.UID}
	if liveHome.ResourceVersion != "" {
		rv := liveHome.ResourceVersion
		precond.ResourceVersion = &rv
	}

	_, err = session.Kube().DeleteOne(session, liveHome, precond)
	if err != nil {
		if apierrors.IsConflict(err) {
			a.ClearSnapshotFallback(ws.Raw.UID)

			return true, workspaceobj.Block(workspaceobj.ReasonProvisioning, "Workspace home volume changed while checking the VolumeSnapshot fallback")
		}

		return true, fmt.Errorf("delete failed VolumeSnapshot home PVC %s: %w", liveHome.Name, err)
	}

	msg := "Retrying VolumeSnapshot restore with fallback StorageClass " + fallbackSC
	logf.FromContext(session).Info(
		"Falling back to secondary StorageClass after VolumeSnapshot provisioning failure",
		"pvc", liveHome.Name,
		"snapshot", snapName,
		"fromStorageClass", currentSC,
		"fallbackStorageClass", fallbackSC,
	)
	ws.Plan.SetStorage(metav1.ConditionFalse, "VolumeSnapshotFallback", msg)

	return true, workspaceobj.Block("VolumeSnapshotFallback", msg)
}

// HasActiveSnapshotFallback reports whether uid is currently transitioning a
// failed VolumeSnapshot restore onto its fallback StorageClass.
func (a *Archiver) HasActiveSnapshotFallback(uid types.UID) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	_, ok := a.snapshotFallbacks[uid]

	return ok
}

// ClearSnapshotFallback removes any remembered fallback StorageClass for uid.
func (a *Archiver) ClearSnapshotFallback(uid types.UID) {
	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.snapshotFallbacks, uid)
}

// NeedsVolumeSnapshotFallback reports whether ws has an unbound
// VolumeSnapshot-backed Home PVC with a configured fallback StorageClass. The
// controller watches the Warning Events of such a PVC, so a
// ProvisioningFailed Event starts the fallback without polling.
func (a *Archiver) NeedsVolumeSnapshotFallback(ws *Workspace) bool {
	if ws == nil || ws.Home == nil || ws.HomeBound() {
		return false
	}

	_, isSnap := homeclaims.SourceSnapshot(ws.Home)

	return isSnap && ws.Plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshot(ws.Raw).FallbackStorageClassName != ""
}

// SyncSuspended advances warm-suspend hold Pods, delayed S3 archive push Jobs,
// and archived PVC cleanup once a Workspace's runtime Pod has stopped.
func (a *Archiver) SyncSuspended(session reconcilex.Session, ws *Workspace) error {
	raw, plan := ws.Raw, ws.Plan

	if !storagearchive.Enabled(raw) || !ws.IsLinux() {
		var err error
		if raw.Status.StorageArchive != nil {
			err = cleanupSuspended(session, ws, false)
		} else {
			err = dockerclaims.DeleteEphemeralOf(session, raw)
		}
		if err != nil {
			return err
		}

		return workspaceobj.Block(workspaceobj.ReasonSuspended, "Workspace runtime is suspended")
	}

	if homeclaims.RecoverableFromArchive(raw) && (plan.HomeClaimUnbound || (plan.HomeClaimMissing && storagearchive.IsRestoring(raw))) {
		if name, ok := storagearchive.VolumeSnapshotNameFromID(raw.Status.StorageArchive.SnapshotID); ok {
			return a.cancelSnapshotRestore(session, ws, name)
		}
	}

	if storagearchive.IsArchived(raw) {
		return a.syncArchived(session, ws)
	}

	incompleteRestore := storagearchive.IsRestoring(raw) &&
		(raw.Status.StorageArchive == nil || !storagearchive.IsVolumeSnapshot(raw.Status.StorageArchive.SnapshotID))

	// Never create archive-hold/push Pods against an unbound PVC or an
	// incomplete S3 restore. A bound PVC restored from a CSI VolumeSnapshot is
	// already populated at bind time and can proceed to normal suspend/archive.
	if plan.HomeClaimUnbound || incompleteRestore {
		a.clearFailureBackoff(raw.UID, archiveRetryPhaseRestore)

		hasSnap := raw.Status.StorageArchive != nil && raw.Status.StorageArchive.SnapshotID != ""

		err := cleanupSuspended(session, ws, hasSnap)
		if err != nil {
			return err
		}
		if hasSnap {
			msg := ws.ArchivedHomeStatusMessage()
			plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, "")
			plan.SetStorage(metav1.ConditionTrue, "Archived", msg)

			return workspaceobj.Block(workspaceobj.ReasonSuspended, msg)
		}

		return workspaceobj.Block(workspaceobj.ReasonSuspended, "Workspace runtime is suspended")
	}

	now := a.clk.Now()

	var elapsed time.Duration
	if raw.Status.SuspendedAt != nil {
		elapsed = now.Sub(raw.Status.SuspendedAt.Time)
	}

	after := plan.ManagerConfig.StorageArchive.AfterSuspended(raw.Spec.Storage.Archive)
	useVolSnap := plan.ManagerConfig.StorageArchive.UseVolumeSnapshot(raw)

	if !storagearchive.IsArchiving(raw) && elapsed < after {
		if useVolSnap {
			// VolumeSnapshot archiving runs on network-attached CSI volumes:
			// no hold Pod is needed, so compute nodes can scale to zero
			// immediately while the Home PVC waits out the grace window.
			_, err := archiveartifacts.DeleteOwnedLive[*corev1.Pod](
				session,
				raw,
				client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.HoldPodName(raw)},
				"archive hold Pod",
			)
			if err != nil {
				return err
			}

			plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "")

			return workspaceobj.BlockFor(workspaceobj.ReasonSuspended, "Workspace runtime is warm-suspended before VolumeSnapshot archive", after-elapsed)
		}

		err := a.ensureHoldPod(session, ws)
		if err != nil {
			return err
		}

		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "")

		return workspaceobj.BlockFor(workspaceobj.ReasonSuspended, "Workspace runtime is warm-suspended before S3 archive", after-elapsed)
	}

	if useVolSnap {
		return a.syncVolumeSnapshotArchive(session, ws, now)
	}

	return a.syncPushJob(session, ws, now)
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
		plan == nil || plan.HomeClaimName == "" || ws.HomeNode() == "" ||
		plan.ManagerConfig.StorageArchive.UseVolumeSnapshot(raw) {
		return true, nil
	}

	hold := new(corev1.Pod)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.HoldPodName(raw)}, hold)
	if err != nil {
		return false, fmt.Errorf("get archive hold Pod: %w", err)
	}
	if !found {
		return false, createHoldPod(session, ws)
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

	if msg, unschedulable := conditions.PodUnschedulable(hold); unschedulable {
		logf.FromContext(session).Info(
			"Warm-suspend hold Pod is unschedulable; proceeding to stop runtime Pod",
			"pod", hold.Name,
			"message", msg,
		)

		return true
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
// kubernetes.io/pvc-protection alive on the claim. When the Workspace is
// Archiving and its owned push Job has already succeeded, it records Archived
// and returns (true, nil); the push Job and the remaining archive artifacts
// are deleted once that status is persisted, and a Workspace already Archived
// keeps returning true.
func (a *Archiver) CleanupForTerminatingHome(
	session reconcilex.Session,
	ws *Workspace,
) (bool, error) {
	if !storagearchive.Enabled(ws.Raw) && ws.Raw.Status.StorageArchive == nil {
		return false, nil
	}

	finalized, err := a.FinalizeSucceededPushWithMissingHome(session, ws)
	if err != nil || finalized {
		return finalized, err
	}

	_, err = deleteArchiveArtifacts(session, ws.Raw)
	if err != nil {
		return false, err
	}

	archive := ws.Raw.Status.StorageArchive

	return archive != nil && archive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, nil
}

// FinalizeSucceededPushWithMissingHome recovers a Workspace stuck in
// State==Archiving after its Home PVC disappeared (for example when a
// node-local CSI controller deleted the PVC right after a push Job succeeded,
// or after a VolumeSnapshot became ready) by persisting Archived and cleaning
// up leftover archive artifacts. Returns (false, nil) when neither a succeeded
// push Job nor a ready owned VolumeSnapshot exists so real volume loss still
// reports VolumeClaimLost.
func (a *Archiver) FinalizeSucceededPushWithMissingHome(
	session reconcilex.Session,
	ws *Workspace,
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
	if found && metav1.IsControlledBy(job, raw) && storagearchive.JobSucceeded(job) {
		plan.HomeClaimMissing = true

		err = a.completePushJob(session, ws, job, a.clk.Now())
		if err != nil {
			return false, err
		}

		return true, nil
	}

	if raw.Generation <= 0 && (raw.Status.SuspendedAt == nil || raw.Status.SuspendedAt.IsZero()) {
		return false, nil
	}

	snaps, err := volumesnapshots.ListOwnedLive(session, raw)
	if err != nil {
		return false, err
	}

	current := volumesnapshots.FindForArchiveCycle(snaps, plan.HomeClaimUID, raw.Generation, raw.Status.SuspendedAt)
	if current == nil || !volumesnapshots.IsReadyToUse(current) {
		return false, nil
	}

	// Never promote a previously archived snapshot from an earlier cycle as
	// proof that the current missing PVC was archived.
	if raw.Status.StorageArchive != nil &&
		storagearchive.VolumeSnapshotPrefix+current.GetName() == raw.Status.StorageArchive.SnapshotID {
		return false, nil
	}

	plan.HomeClaimMissing = true

	err = a.completeVolumeSnapshotArchive(session, ws, current, snaps, a.clk.Now())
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
func (a *Archiver) PrepareWake(session reconcilex.Session, ws *Workspace) error {
	raw, plan := ws.Raw, ws.Plan

	a.clearFailureBackoff(raw.UID, archiveRetryPhasePush)

	removedHold, err := reconcileHoldBeforeTransition(session, ws, storagearchive.Enabled(raw))
	if err != nil {
		return err
	}
	if !removedHold && (!plan.HomeBlockVolume || plan.HomeReadWriteOncePod) {
		return workspaceobj.Block(workspaceobj.ReasonProvisioning, "Stopping warm-suspend hold Pod before wake")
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

	if !storagearchive.IsArchived(raw) && !storagearchive.IsRestoring(raw) {
		return a.settleRestoreBeforeWake(session, ws, restoreJobName)
	}

	if storagearchive.IsArchived(raw) {
		a.clearFailureBackoff(raw.UID, archiveRetryPhaseRestore)
	}

	snapID := raw.Status.StorageArchive.SnapshotID
	if storagearchive.IsVolumeSnapshot(snapID) {
		// CSI VolumeSnapshot restores populate the Home PVC directly via
		// PVC.Spec.DataSource with zero restore Jobs, initContainers, or STS
		// credential Secrets.
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")

		return nil
	}

	archiveCfg := plan.ManagerConfig.StorageArchive
	job := new(batchv1.Job)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: restoreJobName}, job)
	if err != nil {
		return fmt.Errorf("get Workspace archive restore Job: %w", err)
	}
	if found {
		return a.syncObservedRestoreJob(session, ws, job, archiveCfg)
	}

	if remaining, pending := a.pendingFailureBackoff(raw.UID, archiveRetryPhaseRestore); pending {
		return workspaceobj.BlockFor("RestoreFailed", "Waiting to retry the archive restore", remaining)
	}

	useJob := archiveCfg.UseRestoreJob() || storagearchive.UseExt4BlockRestore(snapID, plan.HomeBlockVolume)

	if !useJob && storagearchive.IsExt4BlockSnapshot(snapID) && !plan.HomeBlockVolume {
		return errors.New("cannot restore ext4-block archive snapshot onto a Filesystem home PVC")
	}

	target, repoPass, err := resolveArchiveTargetAndPass(raw, archiveCfg, useJob && storagearchive.UseExt4BlockRestore(snapID, plan.HomeBlockVolume))
	if err != nil {
		return err
	}

	_, err = a.ensureCredsSecret(session, raw, *target, repoPass, archiveCfg)
	if err != nil {
		return err
	}

	if useJob {
		restoreJob := storagearchive.BuildRestoreJob(
			raw, plan.HomeClaimName, plan.HomeBlockVolume, plan.RCKubeImage, archiveCfg, *target,
			plan.ManagerConfig.ArchivePlacement(raw, plan),
		)

		return launchArchiveJob(
			session, ws, restoreJob, "archive restore Job", "Created Workspace S3 archive restore Job",
			workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "Restoring", "Restoring Workspace home volume from S3",
		)
	}

	plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")
	plan.RestoreArchive = &storagearchive.RestorePlan{
		Target:          *target,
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
	a.clearAllState(raw.UID)

	if !storagearchive.Enabled(raw) {
		return nil
	}
	if storagearchive.IsRestoring(raw) || storagearchive.IsArchiving(raw) {
		err := archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
		if err != nil {
			return err
		}
	}

	ws.Plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, "")

	return nil
}

// CleanupForDeletion deletes owned archive Pods, Jobs, VolumeSnapshots,
// credential Secrets, and the S3 prefix when a Workspace is being deleted.
func (a *Archiver) CleanupForDeletion(session reconcilex.Session, ws *workspacesv1alpha1.Workspace, archiveCfg storagearchive.Config) (bool, error) {
	if !storagearchive.Enabled(ws) && ws.Status.StorageArchive == nil {
		a.clearAllState(ws.UID)
		return true, nil
	}

	allRemoved, err := deleteArchiveArtifacts(session, ws)
	if err != nil || !allRemoved {
		return false, err
	}

	// Delete any pending VolumeSnapshot-restoring Home PVC before deleting
	// owned VolumeSnapshots so CSI snapshot bound-protection cannot deadlock
	// Workspace finalization.
	pendingHomeRemoved, err := deletePendingSnapshotRestoreHome(session, ws)
	if err != nil || !pendingHomeRemoved {
		return false, err
	}

	snapsRemoved, err := volumesnapshots.DeleteAllOwned(session, ws)
	if err != nil || !snapsRemoved {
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

	a.clearAllState(ws.UID)

	return true, nil
}

// syncArchived cleans up the archive helpers of an Archived Workspace once
// that state is persisted, and prunes older VolumeSnapshots. It always
// returns a *workspaces.BlockedError that reports the archive.
func (a *Archiver) syncArchived(session reconcilex.Session, ws *Workspace) error {
	raw, plan := ws.Raw, ws.Plan

	// The archive artifacts are the only proof of an archive that status
	// does not record yet, so they stay until Archived is persisted.
	if !archiveRecorded(ws.Recorded, raw.Status.StorageArchive) {
		return workspaceobj.Block(workspaceobj.ReasonSuspended, ws.ArchivedHomeStatusMessage())
	}

	a.clearFailureBackoff(raw.UID, archiveRetryPhasePush)
	a.clearFailureBackoff(raw.UID, archiveRetryPhaseRestore)

	archived := raw.Status.StorageArchive.DeepCopy()
	mode, err := snapshotSourceMode(session, raw)
	if err != nil {
		return err
	}

	archived.SourceVolumeMode = mode

	err = cleanupSuspended(session, ws, true)
	if err != nil {
		return err
	}

	if snapName, ok := storagearchive.VolumeSnapshotNameFromID(raw.Status.StorageArchive.SnapshotID); ok {
		snaps, err := volumesnapshots.ListOwnedLive(session, raw)
		if err != nil {
			return err
		}

		policy := plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshot(raw)
		err = volumesnapshots.PruneOldReady(session, snaps, policy.KeepLatest, snapName)
		if err != nil {
			return err
		}
	}

	msg := ws.ArchivedHomeStatusMessage()
	plan.StorageArchiveStatus = archived
	plan.SetStorage(metav1.ConditionTrue, "Archived", msg)

	return workspaceobj.Block(workspaceobj.ReasonSuspended, msg)
}

// settleRestoreBeforeWake finishes a restore that completed in an earlier
// pass, or cancels the restore Job of a Workspace that is no longer
// restoring, before its runtime Pod starts.
func (a *Archiver) settleRestoreBeforeWake(session reconcilex.Session, ws *Workspace, restoreJobName string) error {
	raw, plan := ws.Raw, ws.Plan

	a.clearFailureBackoff(raw.UID, archiveRetryPhaseRestore)

	if storagearchive.IsArchiving(raw) {
		err := cancelUnreadyVolumeSnapshots(session, raw)
		if err != nil {
			return err
		}

		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, "")
	}

	// A restore Job that succeeded is cleaned up with its credentials
	// once the pass that recorded Active is persisted.
	job := new(batchv1.Job)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: restoreJobName}, job)
	if err != nil {
		return fmt.Errorf("get Workspace archive restore Job: %w", err)
	}
	if found && storagearchive.JobSucceeded(job) {
		return a.syncObservedRestoreJob(session, ws, job, plan.ManagerConfig.StorageArchive)
	}

	if !found {
		return nil
	}

	removed, err := archiveartifacts.DeleteObservedOwned(session, raw, job, "archive restore Job")
	if err != nil || removed {
		return err
	}

	// The Job event of the deletion wakes the next pass.
	return workspaceobj.Block(workspaceobj.ReasonProvisioning, "Cancelling the archive restore Job before wake")
}

func (a *Archiver) cancelSnapshotRestore(session reconcilex.Session, ws *Workspace, name string) error {
	snap := new(unstructured.Unstructured)
	snap.SetGroupVersionKind(volumesnapshots.GVK)
	err := session.Kube().LiveReader().Get(session, client.ObjectKey{Namespace: ws.Raw.Namespace, Name: name}, snap)
	if err != nil {
		return fmt.Errorf("check restore snapshot %s: %w", name, err)
	}
	if !metav1.IsControlledBy(snap, ws.Raw) || snap.GetDeletionTimestamp() != nil || !volumesnapshots.IsReadyToUse(snap) {
		return workspaceobj.Block("SnapshotUnavailable", "Waiting for the Workspace restore snapshot")
	}

	if ws.Home != nil {
		source, ok := homeclaims.SourceSnapshot(ws.Home)
		if !ok || source != name || !metav1.IsControlledBy(ws.Home, ws.Raw) {
			return workspaceobj.Block("RestoreConflict", "Home PVC does not match the Workspace restore snapshot")
		}
		if ws.Home.Spec.VolumeName != "" || ws.Home.Status.Phase == corev1.ClaimLost {
			// The PVC event of the bind wakes the pass that suspends normally.
			return workspaceobj.Block(workspaceobj.ReasonStopping, "Workspace home volume is binding; suspending it normally")
		}

		// The volume may bind while the runtime Pod is stopping. A newer
		// resource version must go through normal suspension on the next pass.
		_, err = session.Kube().DeleteOne(session, ws.Home, client.Preconditions{
			UID:             &ws.Home.UID,
			ResourceVersion: &ws.Home.ResourceVersion,
		})
		if apierrors.IsConflict(err) {
			return workspaceobj.Block(workspaceobj.ReasonStopping, "Workspace home volume changed while cancelling its restore")
		}
		if err != nil {
			return fmt.Errorf("cancel snapshot restore PVC: %w", err)
		}
	}

	a.ClearSnapshotFallback(ws.Raw.UID)
	err = cleanupSuspended(session, ws, false)
	if err != nil {
		return err
	}

	ws.Plan.StorageArchiveStatus = archiveStatusWithSnapshot(ws.Raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchived, "")
	ws.Plan.SetStorage(metav1.ConditionTrue, "Archived", archivedVolumeSnapshotMessage)

	return workspaceobj.Block(workspaceobj.ReasonSuspended, archivedVolumeSnapshotMessage)
}

func (a *Archiver) pendingFailureBackoff(uid types.UID, phase archiveRetryPhase) (time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	entry, ok := a.retries[archiveRetryKey{uid: uid, phase: phase}]
	if !ok {
		return 0, false
	}

	remaining := entry.retryAt.Sub(a.clk.Now())
	if remaining <= 0 {
		return 0, false
	}

	return remaining, true
}

func (a *Archiver) failureAttempts(uid types.UID, phase archiveRetryPhase) int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.retries[archiveRetryKey{uid: uid, phase: phase}].attempts
}

// recordFailureBackoff advances exponential backoff (30s -> 1m -> 2m -> 4m ->
// 8m -> 15m cap) for (uid, phase) and returns the next wait duration.
func (a *Archiver) recordFailureBackoff(uid types.UID, phase archiveRetryPhase) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.clk.Now()
	if a.retries == nil {
		a.retries = map[archiveRetryKey]archiveRetryEntry{}
	}

	for key, entry := range a.retries {
		if now.Sub(entry.retryAt) > 2*archiveFailureRetryMax {
			delete(a.retries, key)
		}
	}

	key := archiveRetryKey{uid: uid, phase: phase}
	prev, found := a.retries[key]
	if !found || prev.delay <= 0 {
		a.retries[key] = archiveRetryEntry{
			attempts: 1,
			delay:    archiveFailureRetryInitial,
			retryAt:  now.Add(archiveFailureRetryInitial),
		}

		return archiveFailureRetryInitial
	}

	nextDelay := min(prev.delay*2, archiveFailureRetryMax)
	a.retries[key] = archiveRetryEntry{
		attempts: prev.attempts + 1,
		delay:    nextDelay,
		retryAt:  now.Add(nextDelay),
	}

	return nextDelay
}

func (a *Archiver) clearFailureBackoff(uid types.UID, phase archiveRetryPhase) {
	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.retries, archiveRetryKey{uid: uid, phase: phase})
}

func (a *Archiver) clearAllState(uid types.UID) {
	a.mu.Lock()
	defer a.mu.Unlock()

	delete(a.retries, archiveRetryKey{uid: uid, phase: archiveRetryPhasePush})
	delete(a.retries, archiveRetryKey{uid: uid, phase: archiveRetryPhaseRestore})
	delete(a.snapshotFallbacks, uid)
}

func (a *Archiver) snapshotFallback(uid types.UID, snapName string) string {
	a.mu.Lock()
	defer a.mu.Unlock()

	if entry, ok := a.snapshotFallbacks[uid]; ok && entry.snapshotName == snapName {
		return entry.storageClassName
	}

	return ""
}

func (a *Archiver) setSnapshotFallback(uid types.UID, snapName, storageClassName string) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.snapshotFallbacks == nil {
		a.snapshotFallbacks = map[types.UID]snapshotFallbackEntry{}
	}

	a.snapshotFallbacks[uid] = snapshotFallbackEntry{
		snapshotName:     snapName,
		storageClassName: storageClassName,
	}
}

const volumeSnapshotStatusResync = 30 * time.Second

func (a *Archiver) syncVolumeSnapshotArchive(
	session reconcilex.Session,
	ws *Workspace,
	now time.Time,
) error {
	raw, plan := ws.Raw, ws.Plan
	policy := plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshot(raw)

	if remaining, pending := a.pendingFailureBackoff(raw.UID, archiveRetryPhasePush); pending {
		return workspaceobj.BlockFor("ArchiveFailed", "Waiting to retry the archive", remaining)
	}

	snaps, err := volumesnapshots.ListOwnedLive(session, raw)
	if err != nil {
		return err
	}

	current := volumesnapshots.FindForArchiveCycle(snaps, plan.HomeClaimUID, raw.Generation, raw.Status.SuspendedAt)
	if current == nil {
		attempt := a.failureAttempts(raw.UID, archiveRetryPhasePush)
		snapName := volumesnapshots.BuildName(raw.Name, now, attempt)
		snap := volumesnapshots.New(
			raw,
			snapName,
			plan.HomeClaimName,
			volumesnapshots.WithHomeUID(plan.HomeClaimUID),
			volumesnapshots.WithGeneration(raw.Generation),
			volumesnapshots.WithSuspendedAt(raw.Status.SuspendedAt),
			volumesnapshots.WithSnapshotClassName(policy.SnapshotClassName),
		)

		err = volumesnapshots.CreateOwned(session, raw, snap)
		if err != nil {
			return err
		}

		logf.FromContext(session).Info("Created Workspace archive VolumeSnapshot", "snapshot", snapName, "pvc", plan.HomeClaimName)
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")

		return workspaceobj.BlockFor("Archiving", "Creating VolumeSnapshot for Workspace home volume", volumeSnapshotStatusResync)
	}

	if volumesnapshots.IsReadyToUse(current) {
		err = a.completeVolumeSnapshotArchive(session, ws, current, snaps, now)
		if err != nil {
			return err
		}

		return workspaceobj.Block(workspaceobj.ReasonSuspended, archivedVolumeSnapshotMessage)
	}

	if errMsg := volumesnapshots.ErrorMessage(current); errMsg != "" {
		detail := fmt.Sprintf("VolumeSnapshot %s failed: %s; keeping Home PVC intact", current.GetName(), errMsg)
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, detail)

		err = ws.requireRecorded("ArchiveFailed", detail)
		if err != nil {
			return err
		}

		// Delete the errored VolumeSnapshot so the next retry creates a fresh
		// snapshot after backoff instead of wedging on a permanent error.
		_, err = volumesnapshots.Delete(session, current)
		if err != nil {
			return err
		}

		return workspaceobj.BlockFor("ArchiveFailed", detail, a.recordFailureBackoff(raw.UID, archiveRetryPhasePush))
	}

	plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")

	return workspaceobj.BlockFor("Archiving", "Waiting for VolumeSnapshot to become ready", volumeSnapshotStatusResync)
}

func (a *Archiver) completeVolumeSnapshotArchive(
	session reconcilex.Session,
	ws *Workspace,
	current *unstructured.Unstructured,
	snaps []unstructured.Unstructured,
	now time.Time,
) error {
	raw, plan := ws.Raw, ws.Plan
	snapshotID := storagearchive.VolumeSnapshotPrefix + current.GetName()

	// Persist Archived BEFORE deleting the Home PVC so a crash cannot leave
	// the Workspace in VolumeClaimLost.
	plan.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
		SnapshotID: snapshotID,
		ArchivedAt: ws.recordedArchivedAt(snapshotID, now),
	}
	if ws.Home != nil {
		plan.StorageArchiveStatus.SourceVolumeMode = ptr.Deref(ws.Home.Spec.VolumeMode, corev1.PersistentVolumeFilesystem)
	}

	plan.SetStorage(metav1.ConditionTrue, "Archived", archivedVolumeSnapshotMessage)

	err := ws.requireRecorded(workspaceobj.ReasonSuspended, archivedVolumeSnapshotMessage)
	if err != nil {
		return err
	}

	a.clearFailureBackoff(raw.UID, archiveRetryPhasePush)

	_, err = deleteArchiveArtifacts(session, raw)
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

	policy := plan.ManagerConfig.StorageArchive.ResolveVolumeSnapshot(raw)

	return volumesnapshots.PruneOldReady(session, snaps, policy.KeepLatest, current.GetName())
}

func cancelUnreadyVolumeSnapshots(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) error {
	snaps, err := volumesnapshots.ListOwnedLive(session, ws)
	if err != nil {
		return err
	}

	for i := range snaps {
		if !volumesnapshots.IsReadyToUse(&snaps[i]) {
			_, err = volumesnapshots.Delete(session, &snaps[i])
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func deletePendingSnapshotRestoreHome(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) (bool, error) {
	claimName := ws.Status.HomeVolumeClaimName
	if claimName == "" {
		claimName = volumeclaim.Name(volumeclaim.WorkspaceHome, ws.Name, 0)
	}

	var homePVC corev1.PersistentVolumeClaim

	err := session.Kube().LiveReader().Get(session, client.ObjectKey{Namespace: ws.Namespace, Name: claimName}, &homePVC)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return true, nil
		}

		return false, fmt.Errorf("get Workspace home PVC %s during deletion cleanup: %w", claimName, err)
	}

	if !metav1.IsControlledBy(&homePVC, ws) || homeclaims.IsBound(&homePVC) {
		return true, nil
	}

	// Only wait on or delete an unbound VolumeSnapshot restore target PVC
	// (which blocks snapshot deletion via volumesnapshot-bound-protection). A
	// terminating snapshot source PVC may be held by pvc-as-source-protection
	// and requires deleting the VolumeSnapshot first.
	if _, isSnapRestore := homeclaims.SourceSnapshot(&homePVC); !isSnapRestore {
		return true, nil
	}
	if !homePVC.DeletionTimestamp.IsZero() {
		return false, nil
	}

	if homePVC.UID != "" {
		_, err = homeclaims.DeleteWithUID(session, ws.Namespace, homePVC.Name, homePVC.UID)
	} else {
		_, err = session.Kube().DeleteOne(session, &homePVC)
	}
	if err != nil {
		return false, err
	}

	return false, nil
}

func (a *Archiver) syncPushJob(session reconcilex.Session, ws *Workspace, now time.Time) error {
	raw, plan := ws.Raw, ws.Plan
	archiveCfg := plan.ManagerConfig.StorageArchive

	if remaining, pending := a.pendingFailureBackoff(raw.UID, archiveRetryPhasePush); pending {
		return workspaceobj.BlockFor("ArchiveFailed", "Waiting to retry the archive", remaining)
	}

	target, repoPass, err := resolveArchiveTargetAndPass(raw, archiveCfg, archiveCfg.UseExt4BlockPush(plan.HomeBlockVolume))
	if err != nil {
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, err.Error())
		return workspaceobj.Block("ArchiveConfigInvalid", err.Error())
	}

	removedHold, err := reconcileHoldBeforeTransition(session, ws, true)
	if err != nil {
		return err
	}
	if !removedHold {
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")
		return workspaceobj.Block("Archiving", "Stopping warm-suspend hold Pod before S3 archive")
	}

	job := new(batchv1.Job)

	found, err := archiveartifacts.FindOneLive(session, client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.PushJobName(raw)}, job)
	if err != nil {
		return fmt.Errorf("get Workspace archive Job: %w", err)
	}

	if !found {
		_, err = a.ensureCredsSecret(session, raw, *target, repoPass, archiveCfg)
		if err != nil {
			return err
		}

		pushJob := storagearchive.BuildPushJob(
			raw, plan.HomeClaimName, plan.HomeBlockVolume, plan.RCKubeImage, archiveCfg, *target,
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
		err = a.completePushJob(session, ws, job, now)
		if err != nil {
			return err
		}

		return workspaceobj.Block(workspaceobj.ReasonSuspended, archivedHomeMessage)

	case storagearchive.JobFailed(job):
		err = recordArchiveJobFailure(session, ws, job, "archive Job", "keeping local PVC intact for retry", workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "ArchiveFailed")
		if err != nil {
			return err
		}

		err = archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
		if err != nil {
			logf.FromContext(session).Error(err, "Failed to clean up archive creds Secret after failed archive Job")
		}

		err = deletePushAndRestoreJobs(session, raw, job)
		if err != nil {
			return err
		}

		err = a.ensureHoldPod(session, ws)
		if err != nil {
			return fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
		}

		return workspaceobj.BlockFor("ArchiveFailed", ws.Plan.StorageArchiveStatus.LastError, a.recordFailureBackoff(raw.UID, archiveRetryPhasePush))

	default:
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")
		return workspaceobj.Block("Archiving", "Archiving Workspace home volume to S3")
	}
}

func (a *Archiver) syncObservedRestoreJob(session reconcilex.Session, ws *Workspace, job *batchv1.Job, archiveCfg storagearchive.Config) error {
	raw, plan := ws.Raw, ws.Plan

	err := archiveartifacts.CheckOwner(raw, job)
	if err != nil {
		return err
	}

	switch {
	case storagearchive.JobSucceeded(job):
		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateActive, "")

		err = ws.requireRecorded(workspaceobj.ReasonProvisioning, "Workspace home volume restored; cleaning up restore Job")
		if err != nil {
			return err
		}

		a.clearFailureBackoff(raw.UID, archiveRetryPhaseRestore)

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
			// The Job event of the deletion wakes the next pass.
			return workspaceobj.Block(workspaceobj.ReasonProvisioning, "Workspace home volume restored; cleaning up restore Job")
		}

		return nil

	case storagearchive.JobFailed(job):
		err = recordArchiveJobFailure(session, ws, job, "archive restore Job", "will retry", workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "RestoreFailed")
		if err != nil {
			return err
		}

		_, err = archiveartifacts.DeleteObservedOwned(session, raw, job, "archive restore Job")
		if err != nil {
			return err
		}

		return workspaceobj.BlockFor("RestoreFailed", ws.Plan.StorageArchiveStatus.LastError, a.recordFailureBackoff(raw.UID, archiveRetryPhaseRestore))

	default:
		// The Job watch reports completion; only the credentials expire on a
		// clock.
		requeue, err := a.refreshRestoreCredsSecret(session, raw, archiveCfg)
		if err != nil {
			return err
		}

		plan.StorageArchiveStatus = archiveStatusWithSnapshot(raw, workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring, "")

		return workspaceobj.BlockFor("Restoring", "Restoring Workspace home volume from S3", requeue)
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

	return createHoldPod(session, ws)
}

func createHoldPod(session reconcilex.Session, ws *Workspace) error {
	raw, plan := ws.Raw, ws.Plan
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

	fallbackExpiry := a.clk.Now().UTC().Add(sessionDuration)
	key := client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.CredsSecretName(ws)}

	existing, err := session.Kube().GetOne[*corev1.Secret](session, key)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return time.Time{}, fmt.Errorf("get archive creds Secret: %w", err)
		}

		secret := &corev1.Secret{
			Name:      key.Name,
			Namespace: ws.Namespace,
			Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			Type:      corev1.SecretTypeOpaque,
		}
		expiresAt := creds.ApplyToSecret(secret, repoPass, fallbackExpiry)

		return expiresAt, archiveartifacts.CreateOwned(session, ws, secret, "archive creds Secret")
	}

	expiresAt := creds.ApplyToSecret(existing, repoPass, fallbackExpiry)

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

	expiresAt, err := a.ensureCredsSecret(session, ws, *target, repoPass, archiveCfg)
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

	// NOTICE: the refresh above did not move the expiry past the margin, so
	// retry after a short delay rather than spinning.
	return credsRefreshRetry, nil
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

	return workspaceobj.Block(reason, message)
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

func cancelJobBeforeWake(session reconcilex.Session, raw *workspacesv1alpha1.Workspace, jobName, kind, msg string) error {
	removed, err := archiveartifacts.DeleteOwnedLive[*batchv1.Job](
		session,
		raw,
		client.ObjectKey{Namespace: raw.Namespace, Name: jobName},
		kind,
	)
	if err != nil || removed {
		return err
	}

	err = archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
	if err != nil {
		return err
	}

	return workspaceobj.Block(workspaceobj.ReasonProvisioning, msg)
}

func resolveArchiveTargetAndPass(raw *workspacesv1alpha1.Workspace, archiveCfg storagearchive.Config, isBlock bool) (*storagearchive.Target, string, error) {
	target := archiveCfg.ResolveTarget(raw)

	err := storagearchive.ValidateTarget(target)
	if err != nil {
		return nil, "", err
	}
	if isBlock && strings.TrimSpace(archiveCfg.RepoPasswordSecret) == "" {
		return &target, "", nil
	}

	repoPass, err := archiveCfg.DeriveRepoPassword(raw)
	if err != nil {
		return nil, "", err
	}

	return &target, repoPass, nil
}

func recordArchiveJobFailure(
	session reconcilex.Session, ws *Workspace, job *batchv1.Job,
	subject, tail string, state workspacesv1alpha1.WorkspaceStorageArchiveState, reason string,
) error {
	detail := formatJobFailureReason(session, job, subject, tail)
	ws.Plan.StorageArchiveStatus = archiveStatusWithSnapshot(ws.Raw, state, detail)

	return ws.requireRecorded(reason, detail)
}

func cleanupSuspended(session reconcilex.Session, ws *Workspace, dropHome bool) error {
	_, err := deleteArchiveArtifacts(session, ws.Raw)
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

func deletePushAndRestoreJobs(session reconcilex.Session, raw *workspacesv1alpha1.Workspace, job *batchv1.Job) error {
	_, err := archiveartifacts.DeleteObservedOwned(session, raw, job, "archive push Job")
	if err != nil {
		return err
	}

	_, err = archiveartifacts.DeleteOwnedLive[*batchv1.Job](
		session,
		raw,
		client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.RestoreJobName(raw)},
		"archive restore Job",
	)

	return err
}

func deleteArchiveArtifacts(session reconcilex.Session, ws *workspacesv1alpha1.Workspace) (bool, error) {
	allRemoved, err := archiveartifacts.DeleteOwnedLive[*corev1.Pod](
		session,
		ws,
		client.ObjectKey{Namespace: ws.Namespace, Name: storagearchive.HoldPodName(ws)},
		"archive hold Pod",
	)
	if err != nil {
		return false, err
	}

	for _, job := range [2][2]string{
		{storagearchive.PushJobName(ws), "archive push Job"},
		{storagearchive.RestoreJobName(ws), "archive restore Job"},
	} {
		removed, err := archiveartifacts.DeleteOwnedLive[*batchv1.Job](
			session,
			ws,
			client.ObjectKey{Namespace: ws.Namespace, Name: job[0]},
			job[1],
		)
		if err != nil {
			return false, err
		}

		allRemoved = allRemoved && removed
	}

	err = archiveartifacts.DeleteSecret(session, ws.Namespace, storagearchive.CredsSecretName(ws))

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
		status.SourceVolumeMode = ws.Status.StorageArchive.SourceVolumeMode
		status.ArchivedAt = ws.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return status
}

func (a *Archiver) completePushJob(
	session reconcilex.Session,
	ws *Workspace,
	job *batchv1.Job,
	now time.Time,
) error {
	raw, plan := ws.Raw, ws.Plan
	snapshotID := readArchiveJobSnapshotID(session, job)

	// Persist Archived BEFORE deleting the local PVC and hold Pod so a crash
	// or node disruption cannot leave the Workspace in VolumeClaimLost with
	// State==Archiving.
	plan.StorageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
		SnapshotID: snapshotID,
		ArchivedAt: ws.recordedArchivedAt(snapshotID, now),
	}
	plan.SetStorage(metav1.ConditionTrue, "Archived", archivedHomeMessage)

	err := ws.requireRecorded(workspaceobj.ReasonSuspended, archivedHomeMessage)
	if err != nil {
		return err
	}

	a.clearFailureBackoff(raw.UID, archiveRetryPhasePush)

	err = archiveartifacts.DeleteSecret(session, raw.Namespace, storagearchive.CredsSecretName(raw))
	if err != nil {
		return err
	}

	err = deletePushAndRestoreJobs(session, raw, job)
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
	_, err = archiveartifacts.DeleteOwnedLive[*corev1.Pod](
		session,
		raw,
		client.ObjectKey{Namespace: raw.Namespace, Name: storagearchive.HoldPodName(raw)},
		"archive hold Pod",
	)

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

// credsRefreshRetry is the delay before retrying a restore credentials
// refresh that did not extend their expiry.
const credsRefreshRetry = 30 * time.Second

// requireRecorded is the second half of a two-pass protocol that replaces a
// status write in the middle of a pass. A step that must not run before its
// result is persisted, such as deleting the Job whose exit is the only record
// of an archive, first sets ws.Plan.StorageArchiveStatus. Until ws.Recorded
// shows that state, requireRecorded returns a *workspaces.BlockedError with reason
// and message: the pass writes the status at its end, and the watch event of
// that write starts the pass that runs the step.
func (ws *Workspace) requireRecorded(reason, message string) error {
	if archiveRecorded(ws.Recorded, ws.Plan.StorageArchiveStatus) {
		return nil
	}

	return workspaceobj.Block(reason, message)
}

func archiveRecorded(recorded *workspacesv1alpha1.WorkspaceStatus, want *workspacesv1alpha1.WorkspaceStorageArchiveStatus) bool {
	if want == nil {
		return true
	}

	if recorded == nil || recorded.StorageArchive == nil {
		return false
	}

	got := recorded.StorageArchive

	return got.State == want.State && got.SnapshotID == want.SnapshotID && got.LastError == want.LastError
}

// recordedArchivedAt returns the archive time already recorded for
// snapshotID, so a repeated pass does not move it, or now.
func (ws *Workspace) recordedArchivedAt(snapshotID string, now time.Time) *metav1.Time {
	if recorded := ws.Recorded; recorded != nil && recorded.StorageArchive != nil &&
		recorded.StorageArchive.SnapshotID == snapshotID && recorded.StorageArchive.ArchivedAt != nil {
		return recorded.StorageArchive.ArchivedAt.DeepCopy()
	}

	stamp := metav1.NewTime(now)

	return &stamp
}
