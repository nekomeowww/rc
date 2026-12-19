package workspaces

import (
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/nekomeowww/rc/internal/storagearchive"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/workspacemodel"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// suspendWorkspace tears down consumers even when storage admission has closed.
// Only the Worktree deletion refusal can bypass dependency validation.
//
//nolint:gocyclo,nestif // Show each storage transition and cleanup barrier before allowing suspension.
func (r *WorkspaceReconciler) suspendWorkspace(
	ctx *workspaceContext,
	resolved *workspaceobj.RuntimePlan,
	home *corev1.PersistentVolumeClaim,
	update workspaceobj.WorkspaceStatusUpdate,

) error {
	workspace := ctx.Object()
	podStore := workspacemodel.NewRuntimePodStore(ctx.Kube())
	// A closing Worktree may refuse new consumers while this consumer still needs to stop.
	_, err := podStore.ResolvePodSources(ctx, workspace, resolved)
	if err != nil {
		rej, ok := workspaceobj.AsPlanRejection(err)
		if !ok {
			return err
		}
		if rej.Reason != reasonWorktreeDeleting {
			if rej.Retryable {
				return r.setNotReady(ctx, update, rej.Reason, rej.Message, reconcilex.RequeueAfter(workspaceDependencyRequeue))
			}

			return r.setNotReady(ctx, update, rej.Reason, rej.Message, reconcilex.Stop())
		}
	}

	processes, err := listWorkspaceProcesses(ctx, r.Client, workspace)
	if err != nil {
		return err
	}
	if processes.Active > 0 {
		return r.setNotReady(ctx, update, "ActiveProcesses", "Workspace cannot suspend while processes are active", reconcilex.Stop())
	}

	mgrCfg := resolved.ManagerConfig
	retention := workspacemodel.HotMountRetention{CleanupImage: mgrCfg.HotMountImage}

	hotPods := workspacemodel.NewHotMountPodStore(ctx.Kube())
	cleanup, err := hotPods.Observe(ctx, workspace, retention)
	if err != nil {
		return err
	}
	if cleanup.CreateCleaner != nil {
		err = hotPods.CreateCleaner(ctx, cleanup.CreateCleaner)
	} else if cleanup.DeletePod != nil {
		_, err = ctx.Kube().DeleteOne(ctx, cleanup.DeletePod, cleanup.Preconditions)
	}
	if err != nil {
		return err
	}

	if cleanup.Reason != "" {
		return r.setNotReady(ctx, update, reasonUnmounting, "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	pod, err := podStore.GetOneOf(ctx, workspace)
	if err != nil && !errors.IsNotFound(err) {
		return fmt.Errorf("get suspended Workspace runtime Pod: %w", err)
	}
	if pod != nil {
		if !metav1.IsControlledBy(pod, workspace) {
			return r.setNotReady(ctx, update, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace", reconcilex.Stop())
		}

		if pod.DeletionTimestamp.IsZero() {
			err := podStore.DeleteOneWithUID(ctx, pod)
			if err != nil {
				return fmt.Errorf("delete suspended Workspace runtime Pod: %w", err)
			}

			logf.FromContext(ctx).Info("Deleted Workspace runtime Pod", "name", pod.Name)
		}

		return r.setNotReady(ctx, update, "Stopping", "Workspace runtime Pod is stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	noPod := update
	noPod.Outdated = resolved.RuntimeDriftCondition(false)
	// Recheck consumers before releasing writers or deleting storage. A helper
	// can appear while the runtime is stopping.
	_, err = podStore.GetOneOf(ctx, workspace)
	if err == nil {
		return reconcilex.NextLoop()
	}
	if !errors.IsNotFound(err) {
		return fmt.Errorf("verify suspended Workspace runtime Pod absence: %w", err)
	}

	cleanup, err = hotPods.Observe(ctx, workspace, retention)
	if err != nil {
		return err
	}
	if cleanup.CreateCleaner != nil {
		err = hotPods.CreateCleaner(ctx, cleanup.CreateCleaner)
	} else if cleanup.DeletePod != nil {
		_, err = ctx.Kube().DeleteOne(ctx, cleanup.DeletePod, cleanup.Preconditions)
	}
	if err != nil {
		return err
	}
	if cleanup.Reason != "" {
		return r.setNotReady(ctx, noPod, reasonUnmounting, "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	err = r.releaseWorktreeMounts(ctx, workspace, nil)
	if err != nil {
		return err
	}

	err = r.releaseRepositoryMounts(ctx, workspace)
	if err != nil {
		return err
	}

	if !storagearchive.Enabled(workspace) || resolved.Runtime.OS() != corev1.Linux {
		err := r.deleteEphemeralDockerPVC(ctx, workspace)
		if err != nil {
			return err
		}

		if workspace.Status.StorageArchive != nil {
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
		}

		return r.setNotReady(ctx, noPod.WithRuntimePod(workspaceobj.ClearRuntimePod), workspaceobj.ReasonSuspended, "Workspace runtime is suspended", reconcilex.Stop())
	}

	// Already marked Archived: finish cleaning up any leftover local PVC, Job,
	// or creds Secret (crash-safe when status write succeeded before cleanup).
	if storagearchive.IsArchived(workspace) {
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

		err = r.deleteArchivedHome(ctx, home)
		if err != nil {
			return err
		}

		err = r.deleteEphemeralDockerPVC(ctx, workspace)
		if err != nil {
			return err
		}

		archiveUpdate := noPod
		archiveUpdate.StorageArchive = workspace.Status.StorageArchive.DeepCopy()
		archiveUpdate.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

		return r.setNotReady(ctx, archiveUpdate.WithRuntimePod(workspaceobj.ClearRuntimePod), workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3", reconcilex.Stop())
	}

	// Never create read-only archive-hold or archive-push Pods against an
	// unbound (e.g. WaitForFirstConsumer Pending) PVC or an incompletely
	// restored PVC (State == Restoring): an unbound PVC binds a brand-new
	// unformatted volume that fails read-only mount, and an unrestored PVC
	// (even if already Bound) risks overwriting a prior S3 snapshot with an
	// empty disk.
	if (home != nil && home.Status.Phase != corev1.ClaimBound) || storagearchive.IsRestoring(workspace) {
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
			err = r.deleteArchivedHome(ctx, home)
			if err != nil {
				return err
			}

			archiveUpdate := noPod
			archiveUpdate.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
				SnapshotID: workspace.Status.StorageArchive.SnapshotID,
				ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
			}
			archiveUpdate.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

			return r.setNotReady(ctx, archiveUpdate.WithRuntimePod(workspaceobj.ClearRuntimePod), workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3", reconcilex.Stop())
		}

		return r.setNotReady(ctx, noPod.WithRuntimePod(workspaceobj.ClearRuntimePod), workspaceobj.ReasonSuspended, "Workspace runtime is suspended", reconcilex.Stop())
	}

	now := r.clock().Now()

	suspendedAt := now
	if workspace.Status.SuspendedAt != nil {
		suspendedAt = workspace.Status.SuspendedAt.Time
	}

	after := mgrCfg.StorageArchive.AfterSuspended(workspace.Spec.Storage.Archive)
	elapsed := now.Sub(suspendedAt)
	archivingInProgress := workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving

	if !archivingInProgress && elapsed < after {
		err := r.ensureArchiveHoldPod(ctx, workspace, resolved, mgrCfg)
		if err != nil {
			return err
		}

		archiveUpdate := noPod
		archiveUpdate.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "")

		return r.setNotReady(ctx, archiveUpdate.WithRuntimePod(workspaceobj.ClearRuntimePod), workspaceobj.ReasonSuspended, "Workspace runtime is warm-suspended before S3 archive", reconcilex.RequeueAfter(after-elapsed))
	}

	archiveCfg := mgrCfg.StorageArchive
	target := archiveCfg.ResolveTarget(workspace)

	var repoPass string

	err = storagearchive.ValidateTarget(target)
	if err == nil && (!archiveCfg.UseExt4BlockPush(resolved.HomeBlockVolume) || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "") {
		repoPass, err = archiveCfg.DeriveRepoPassword(workspace)
	}
	if err != nil {
		archiveUpdate := noPod
		archiveUpdate.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, err.Error())

		return r.setNotReady(ctx, archiveUpdate, "ArchiveConfigInvalid", err.Error(), reconcilex.Stop())
	}

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}
	if !removedHold {
		archiveUpdate := noPod
		archiveUpdate.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")

		return r.setNotReady(ctx, archiveUpdate, "Archiving", "Stopping warm-suspend hold Pod before S3 archive", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: storagearchive.PushJobName(workspace)}
	err = r.APIReader.Get(ctx, jobKey, job)
	if err == nil {
		ownerErr := checkArchiveOwner(workspace, job)
		if ownerErr != nil {
			return ownerErr
		}
	}

	switch {
	case errors.IsNotFound(err):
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
	case err != nil:
		return fmt.Errorf("get Workspace archive Job: %w", err)
	case storagearchive.JobSucceeded(job):
		snapshotID := r.readArchiveJobSnapshotID(ctx, job)

		// Persist Archived status BEFORE deleting the local PVC so a crash or
		// status-update conflict can never leave the Workspace stuck in
		// VolumeClaimLost with a missing PVC and State==Archiving.
		archivedAt := metav1.NewTime(now)
		archiveUpdate := noPod
		archiveUpdate.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
			SnapshotID: snapshotID,
			ArchivedAt: &archivedAt,
		}
		archiveUpdate.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

		err := r.setWorkspaceStatus(ctx, archiveUpdate.WithRuntimePod(workspaceobj.ClearRuntimePod), metav1.ConditionFalse, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3")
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

		err = r.deleteArchivedHome(ctx, home)
		if err != nil {
			return err
		}

		err = r.deleteEphemeralDockerPVC(ctx, workspace)
		if err != nil {
			return err
		}

		return reconcilex.Stop()
	case storagearchive.JobFailed(job):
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

		err = r.ensureArchiveHoldPod(ctx, workspace, resolved, mgrCfg)
		if err != nil {
			return fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
		}

		archiveUpdate := noPod
		archiveUpdate.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, failureDetail)

		return r.setNotReady(ctx, archiveUpdate, "ArchiveFailed", failureDetail, reconcilex.RequeueAfter(30*time.Second))
	}

	archiveUpdate := noPod
	archiveUpdate.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")

	return r.setNotReady(ctx, archiveUpdate, "Archiving", "Archiving Workspace home volume to S3", reconcilex.RequeueAfter(workspaceDependencyRequeue))
}
