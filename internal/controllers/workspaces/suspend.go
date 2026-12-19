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
// Dependency availability is required to start a runtime, not to stop it.
//
//nolint:gocyclo,nestif // Show each storage transition and cleanup barrier before allowing suspension.
func (r *WorkspaceReconciler) suspendWorkspace(ctx *workspaceContext, workspace *workspacesv1alpha1.Workspace, inputs workspaceobj.RuntimePlan, home *corev1.PersistentVolumeClaim, update workspaceobj.WorkspaceStatusUpdate, active bool) error {
	resolved := &inputs
	if active {
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "ActiveProcesses", "Workspace cannot suspend while processes are active", reconcilex.Stop())
	}

	mgrCfg := resolved.ManagerConfig
	runnerImage := mgrCfg.HotMountImage

	removed, err := r.removeHotMounts(ctx, workspace, runnerImage)
	if err != nil {
		return err
	} else if !removed {
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, reasonUnmounting, "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	podStore := workspacemodel.NewRuntimePodStore(r.kube())
	pod, err := podStore.GetOneOf(ctx, workspace)
	if err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("get suspended Workspace runtime Pod: %w", err)
		}
	} else {
		if !metav1.IsControlledBy(pod, workspace) {
			return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "RuntimePodConflict", "A Pod with the Workspace runtime name exists but is not owned by this Workspace", reconcilex.Stop())
		}

		if pod.DeletionTimestamp.IsZero() {
			err := podStore.DeleteOneWithUID(ctx, pod)
			if err != nil {
				return fmt.Errorf("delete suspended Workspace runtime Pod: %w", err)
			}

			logf.FromContext(ctx).Info("Deleted Workspace runtime Pod", "name", pod.Name)
		}

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "Stopping", "Workspace runtime Pod is stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
	}

	update.Outdated = resolved.RuntimeDriftCondition(false)
	// Recheck consumers before releasing writers or deleting storage. A helper
	// can appear while the runtime is stopping.
	_, err = podStore.GetOneOf(ctx, workspace)
	if err == nil {
		return reconcilex.NextLoop()
	}
	if !errors.IsNotFound(err) {
		return fmt.Errorf("verify suspended Workspace runtime Pod absence: %w", err)
	}

	removed, err = r.removeHotMounts(ctx, workspace, runnerImage)
	if err != nil {
		return err
	}
	if !removed {
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, reasonUnmounting, "Workspace Worktree mounts are stopping", reconcilex.RequeueAfter(workspaceDependencyRequeue))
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

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, workspaceobj.ReasonSuspended, "Workspace runtime is suspended", reconcilex.Stop())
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

		update.StorageArchive = workspace.Status.StorageArchive.DeepCopy()
		update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3", reconcilex.Stop())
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

			update.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
				State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
				SnapshotID: workspace.Status.StorageArchive.SnapshotID,
				ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
			}
			update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

			return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3", reconcilex.Stop())
		}

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, workspaceobj.ReasonSuspended, "Workspace runtime is suspended", reconcilex.Stop())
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

		update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, "")

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, workspaceobj.ReasonSuspended, "Workspace runtime is warm-suspended before S3 archive", reconcilex.RequeueAfter(after-elapsed))
	}

	archiveCfg := mgrCfg.StorageArchive
	target := archiveCfg.ResolveTarget(workspace)

	var repoPass string

	err = storagearchive.ValidateTarget(target)
	if err == nil && (!archiveCfg.UseExt4BlockPush(resolved.HomeBlockVolume) || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "") {
		repoPass, err = archiveCfg.DeriveRepoPassword(workspace)
	}
	if err != nil {
		update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, err.Error())
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "ArchiveConfigInvalid", err.Error(), reconcilex.Stop())
	}

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}
	if !removedHold {
		update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")
		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "Archiving", "Stopping warm-suspend hold Pod before S3 archive", reconcilex.RequeueAfter(workspaceDependencyRequeue))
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
		update.StorageArchive = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
			SnapshotID: snapshotID,
			ArchivedAt: &archivedAt,
		}
		update.StorageReady = workspaceobj.StorageReadyCondition(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

		err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), &update, metav1.ConditionFalse, workspaceobj.ReasonSuspended, "Workspace home volume is archived in S3")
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

		update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended, failureDetail)

		return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "ArchiveFailed", failureDetail, reconcilex.RequeueAfter(30*time.Second))
	}

	update.StorageArchive = archiveStatus(workspace, workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving, "")

	return r.setNotReady(ctx, client.ObjectKeyFromObject(workspace), update, "Archiving", "Archiving Workspace home volume to S3", reconcilex.RequeueAfter(workspaceDependencyRequeue))
}
