package workspaces

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	defaultArchiveAfterSuspended = time.Hour
	defaultArchiveKopiaImage     = "kopia/kopia:0.22.3"
	defaultArchiveHoldImage      = "registry.k8s.io/pause:3.10"

	archiveHoldPodSuffix       = "-archive-hold"
	archiveJobSuffix           = "-archive-push"
	archiveCredsSecretSuffix   = "-archive-creds"
	archiveRestoreInitName     = "restore-home"
	archiveHomeVolumeName      = "home"
	archiveHomeMountPath       = "/home"
	archiveRestoreMarkerPath   = "/home/.rc-archive-restored"
	karpenterDoNotDisruptKey   = "karpenter.sh/do-not-disrupt"
	archiveSecretKeyAccessKey  = "AWS_ACCESS_KEY_ID"
	archiveSecretKeySecretKey  = "AWS_SECRET_ACCESS_KEY"
	archiveSecretKeySessionTok = "AWS_SESSION_TOKEN"
	archiveSecretKeyRepoPass   = "KOPIA_PASSWORD"
)

// ArchiveCredentials are short-lived AWS STS credentials scoped to a single
// Workspace S3 prefix.
type ArchiveCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// StorageArchiveClient abstracts AWS STS credential minting and S3 prefix
// cleanup so the Workspace controller can be tested without live AWS calls.
type StorageArchiveClient interface {
	MintScopedCredentials(ctx context.Context, bucket, region, prefix string) (*ArchiveCredentials, error)
	DeletePrefix(ctx context.Context, bucket, region, prefix string) error
}

// StorageArchiveConfig holds cluster-level defaults for Workspace S3 kopia
// archiving.
type StorageArchiveConfig struct {
	ClusterName           string
	DefaultBucket         string
	DefaultRegion         string
	Endpoint              string
	DisableTLS            bool
	AccessRoleARN         string
	StaticAccessKeyID     string
	StaticSecretAccessKey string
	KopiaImage            string
	HoldImage             string
	RepoPasswordSecret    string
	DefaultAfterSuspended time.Duration
}

type archiveRestorePlan struct {
	bucket     string
	region     string
	endpoint   string
	disableTLS bool
	prefix     string
	snapshotID string
	secretName string
	kopiaImage string
}

func (c StorageArchiveConfig) kopiaImage() string {
	if c.KopiaImage != "" {
		return c.KopiaImage
	}

	return defaultArchiveKopiaImage
}

func (c StorageArchiveConfig) holdImage() string {
	if c.HoldImage != "" {
		return c.HoldImage
	}

	return defaultArchiveHoldImage
}

func (c StorageArchiveConfig) afterSuspended(spec *workspacesv1alpha1.StorageArchiveSpec) time.Duration {
	if spec != nil && spec.AfterSuspended != nil {
		return spec.AfterSuspended.Duration
	}

	if c.DefaultAfterSuspended > 0 {
		return c.DefaultAfterSuspended
	}

	return defaultArchiveAfterSuspended
}

func (c StorageArchiveConfig) resolveTarget(workspace *workspacesv1alpha1.Workspace) (string, string, string) {
	var spec *workspacesv1alpha1.StorageArchiveSpec
	if workspace.Spec.Storage != nil {
		spec = workspace.Spec.Storage.Archive
	}

	bucket := c.DefaultBucket
	region := c.DefaultRegion
	prefix := ""

	if spec != nil {
		if spec.S3 != nil {
			if spec.S3.Bucket != "" {
				bucket = spec.S3.Bucket
			}

			if spec.S3.Region != "" {
				region = spec.S3.Region
			}
		}

		if spec.Prefix != "" {
			prefix = strings.Trim(spec.Prefix, "/")
		}
	}

	if prefix == "" {
		cluster := c.ClusterName
		if cluster == "" {
			cluster = "default"
		}

		prefix = fmt.Sprintf("%s/%s/%s", cluster, workspace.Namespace, workspace.Name)
	}

	return bucket, region, prefix
}

func (c StorageArchiveConfig) repoPassword(workspace *workspacesv1alpha1.Workspace) (string, error) {
	if strings.TrimSpace(c.RepoPasswordSecret) == "" {
		return "", errors.New("storage archive repository password secret (RC_ARCHIVE_REPO_PASSWORD_SECRET) is not configured")
	}

	mac := hmac.New(sha256.New, []byte(c.RepoPasswordSecret))
	_, _ = mac.Write([]byte(workspace.Namespace + "/" + workspace.Name + "/" + string(workspace.UID)))

	return hex.EncodeToString(mac.Sum(nil)), nil
}

func archiveEnabled(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.Enabled
}

func isStorageArchived(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchived
}

func archiveHoldPodName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + archiveHoldPodSuffix
}

func archiveJobName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + archiveJobSuffix
}

func archiveCredsSecretName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + archiveCredsSecretSuffix
}

// reconcileSuspendedArchive manages the warm-suspend hold Pod and delayed S3
// kopia archive Job once the runtime Pod has stopped.
func (r *WorkspaceReconciler) reconcileSuspendedArchive(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, error) {
	if !archiveEnabled(workspace) {
		return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace runtime is suspended")
	}

	if isStorageArchived(workspace) && resolved.homeClaimMissing {
		resolved.storageArchiveStatus = workspace.Status.StorageArchive.DeepCopy()

		return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace home volume is archived in S3")
	}

	now := r.archiveNow()

	suspendedAt := now
	if workspace.Status.SuspendedAt != nil {
		suspendedAt = workspace.Status.SuspendedAt.Time
	}

	after := r.StorageArchive.afterSuspended(workspace.Spec.Storage.Archive)
	elapsed := now.Sub(suspendedAt)
	archivingInProgress := workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving

	if !archivingInProgress && elapsed < after {
		return r.reconcileWarmSuspend(ctx, workspace, resolved, after-elapsed)
	}

	return r.reconcileArchiveJob(ctx, workspace, resolved, now)
}

func (r *WorkspaceReconciler) archiveNow() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}

	return time.Now()
}

func (r *WorkspaceReconciler) reconcileWarmSuspend(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	remaining time.Duration,
) (ctrl.Result, error) {
	err := r.ensureArchiveHoldPod(ctx, workspace, resolved.homeClaimName)
	if err != nil {
		return ctrl.Result{}, err
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.storageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.storageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt
	}

	return ctrl.Result{RequeueAfter: remaining}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace runtime is warm-suspended before S3 archive")
}

func (r *WorkspaceReconciler) reconcileArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	now time.Time,
) (ctrl.Result, error) {
	bucket, region, prefix := r.StorageArchive.resolveTarget(workspace)
	if bucket == "" {
		errMsg := "storage archive bucket is not configured"
		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
			LastError: errMsg,
		}

		return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "ArchiveConfigInvalid", errMsg)
	}

	_, passErr := r.StorageArchive.repoPassword(workspace)
	if passErr != nil {
		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
			LastError: passErr.Error(),
		}

		return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "ArchiveConfigInvalid", passErr.Error())
	}

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !removedHold {
		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
		}

		return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Archiving", "Stopping warm-suspend hold Pod before S3 archive")
	}

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveJobName(workspace)}

	err = r.APIReader.Get(ctx, jobKey, job)
	if apierrors.IsNotFound(err) {
		return r.startArchivePushJob(ctx, workspace, resolved, bucket, region, prefix)
	} else if err != nil {
		return ctrl.Result{}, fmt.Errorf("get Workspace archive Job: %w", err)
	}

	if archiveJobSucceeded(job) {
		return r.completeArchiveJob(ctx, workspace, resolved, job, now)
	}

	if archiveJobFailed(job) {
		return r.failArchiveJob(ctx, workspace, resolved, job)
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
	}

	return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Archiving", "Archiving Workspace home volume to S3")
}

func (r *WorkspaceReconciler) startArchivePushJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	bucket, region, prefix string,
) (ctrl.Result, error) {
	err := r.ensureArchiveCredsSecret(ctx, workspace, bucket, region, prefix)
	if err != nil {
		return ctrl.Result{}, err
	}

	job := buildArchivePushJob(workspace, resolved.homeClaimName, r.StorageArchive, bucket, region, prefix)

	err = controllerutil.SetControllerReference(workspace, job, r.Scheme)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("set Workspace owner on archive Job: %w", err)
	}

	err = r.Create(ctx, job)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("create Workspace archive Job: %w", err)
	}

	logf.FromContext(ctx).Info("Created Workspace S3 archive Job", "job", job.Name)

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
	}

	return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Archiving", "Archiving Workspace home volume to S3")
}

func (r *WorkspaceReconciler) completeArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	job *batchv1.Job,
	now time.Time,
) (ctrl.Result, error) {
	snapshotID := r.readArchiveJobSnapshotID(ctx, job)

	err := r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	bg := metav1.DeletePropagationBackground

	err = r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &bg})
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("delete completed archive Job: %w", err)
	}

	if resolved.homeClaimName != "" {
		claim := new(corev1.PersistentVolumeClaim)
		claim.Name = resolved.homeClaimName
		claim.Namespace = workspace.Namespace

		err = r.Delete(ctx, claim)
		if err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("delete archived home PVC: %w", err)
		}

		logf.FromContext(ctx).Info("Deleted archived Workspace home PVC", "pvc", resolved.homeClaimName)
	}

	archivedAt := metav1.NewTime(now)
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
		SnapshotID: snapshotID,
		ArchivedAt: &archivedAt,
	}
	resolved.setStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

	return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace home volume is archived in S3")
}

func (r *WorkspaceReconciler) failArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	job *batchv1.Job,
) (ctrl.Result, error) {
	failureDetail := r.readArchiveJobFailureReason(ctx, job)

	err := r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to clean up archive creds Secret after failed archive Job")
	}

	bg := metav1.DeletePropagationBackground

	err = r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &bg})
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("delete failed archive Job: %w", err)
	}

	err = r.ensureArchiveHoldPod(ctx, workspace, resolved.homeClaimName)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
		LastError: failureDetail,
	}

	return ctrl.Result{RequeueAfter: 30 * time.Second}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "ArchiveFailed", resolved.storageArchiveStatus.LastError)
}

func (r *WorkspaceReconciler) ensureArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, homeClaimName string) error {
	if homeClaimName == "" {
		return nil
	}

	pod := new(corev1.Pod)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveHoldPodName(workspace)}

	err := r.APIReader.Get(ctx, key, pod)
	if err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get archive hold Pod: %w", err)
	}

	hold := buildArchiveHoldPod(workspace, homeClaimName, r.StorageArchive)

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

func (r *WorkspaceReconciler) deleteArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	pod := new(corev1.Pod)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveHoldPodName(workspace)}

	err := r.APIReader.Get(ctx, key, pod)
	if apierrors.IsNotFound(err) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("get archive hold Pod: %w", err)
	}

	if pod.DeletionTimestamp.IsZero() {
		err = r.Delete(ctx, pod)
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete archive hold Pod: %w", err)
		}
	}

	return false, nil
}

// deleteArchivePushJob cancels and removes any in-flight or leftover archive
// Job so waking during Archiving cannot orphan the Job or cause a subsequent
// suspend to treat a stale Complete Job as a fresh archive.
func (r *WorkspaceReconciler) deleteArchivePushJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	job := new(batchv1.Job)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveJobName(workspace)}

	err := r.APIReader.Get(ctx, key, job)
	if apierrors.IsNotFound(err) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("get archive push Job: %w", err)
	}

	if job.DeletionTimestamp.IsZero() {
		bg := metav1.DeletePropagationBackground

		err = r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &bg})
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete archive push Job: %w", err)
		}
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return false, err
	}

	return false, nil
}

func (r *WorkspaceReconciler) ensureArchiveCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	bucket, region, prefix string,
) error {
	if r.StorageArchiveClient == nil {
		return errors.New("storage archive client is not configured")
	}

	repoPass, err := r.StorageArchive.repoPassword(workspace)
	if err != nil {
		return err
	}

	creds, err := r.StorageArchiveClient.MintScopedCredentials(ctx, bucket, region, prefix)
	if err != nil {
		return fmt.Errorf("mint scoped archive STS credentials: %w", err)
	}

	data := map[string]string{
		archiveSecretKeyAccessKey: creds.AccessKeyID,
		archiveSecretKeySecretKey: creds.SecretAccessKey,
		archiveSecretKeyRepoPass:  repoPass,
	}
	if creds.SessionToken != "" {
		data[archiveSecretKeySessionTok] = creds.SessionToken
	}

	secret := &corev1.Secret{
		Name:      archiveCredsSecretName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: data,
	}

	err = controllerutil.SetControllerReference(workspace, secret, r.Scheme)
	if err != nil {
		return fmt.Errorf("set Workspace owner on archive creds Secret: %w", err)
	}

	existing := new(corev1.Secret)

	err = r.APIReader.Get(ctx, client.ObjectKeyFromObject(secret), existing)
	if apierrors.IsNotFound(err) {
		err = r.Create(ctx, secret)
		if err != nil {
			return fmt.Errorf("create archive creds Secret: %w", err)
		}

		return nil
	} else if err != nil {
		return fmt.Errorf("get archive creds Secret: %w", err)
	}

	existing.StringData = secret.StringData

	err = r.Update(ctx, existing)
	if err != nil {
		return fmt.Errorf("update archive creds Secret: %w", err)
	}

	return nil
}

func (r *WorkspaceReconciler) deleteArchiveCredsSecret(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	secret := new(corev1.Secret)
	secret.Name = archiveCredsSecretName(workspace)
	secret.Namespace = workspace.Namespace

	err := r.Delete(ctx, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete archive creds Secret: %w", err)
	}

	return nil
}

func (r *WorkspaceReconciler) prepareArchiveRestore(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	if !archiveEnabled(workspace) {
		return nil
	}

	if workspace.Status.StorageArchive == nil ||
		(workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateArchived &&
			workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring) {
		return nil
	}

	bucket, region, prefix := r.StorageArchive.resolveTarget(workspace)
	if bucket == "" {
		return errors.New("storage archive bucket is not configured")
	}

	err := r.ensureArchiveCredsSecret(ctx, workspace, bucket, region, prefix)
	if err != nil {
		return err
	}

	resolved.restoreArchive = &archiveRestorePlan{
		bucket:     bucket,
		region:     region,
		endpoint:   r.StorageArchive.Endpoint,
		disableTLS: r.StorageArchive.DisableTLS,
		prefix:     prefix,
		snapshotID: workspace.Status.StorageArchive.SnapshotID,
		secretName: archiveCredsSecretName(workspace),
		kopiaImage: r.StorageArchive.kopiaImage(),
	}
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt,
	}

	return nil
}

func (r *WorkspaceReconciler) cleanupWorkspaceArchive(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	if !archiveEnabled(workspace) && workspace.Status.StorageArchive == nil {
		return nil
	}

	_, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return err
	}

	job := new(batchv1.Job)
	job.Name = archiveJobName(workspace)
	job.Namespace = workspace.Namespace
	bg := metav1.DeletePropagationBackground

	err = r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &bg})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete Workspace archive Job during finalize: %w", err)
	}

	if archiveEnabled(workspace) && r.StorageArchiveClient != nil {
		bucket, region, prefix := r.StorageArchive.resolveTarget(workspace)
		if bucket != "" {
			err = r.StorageArchiveClient.DeletePrefix(ctx, bucket, region, prefix)
			if err != nil {
				return fmt.Errorf("delete Workspace S3 archive prefix: %w", err)
			}
		}
	}

	return nil
}

func (r *WorkspaceReconciler) readArchiveJobSnapshotID(ctx context.Context, job *batchv1.Job) string {
	pods := new(corev1.PodList)

	err := r.APIReader.List(ctx, pods,
		client.InNamespace(job.Namespace),
		client.MatchingLabels{"job-name": job.Name},
	)
	if err != nil {
		return "latest"
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Terminated != nil && cs.State.Terminated.ExitCode == 0 {
				if id := strings.TrimSpace(cs.State.Terminated.Message); id != "" {
					return id
				}
			}
		}
	}

	return "latest"
}

func (r *WorkspaceReconciler) readArchiveJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	const fallback = "archive Job failed; keeping local PVC intact for retry"

	pods := new(corev1.PodList)

	err := r.APIReader.List(ctx, pods,
		client.InNamespace(job.Namespace),
		client.MatchingLabels{"job-name": job.Name},
	)
	if err != nil {
		return fallback
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		for _, cs := range pod.Status.ContainerStatuses {
			if cs.State.Terminated != nil && cs.State.Terminated.ExitCode != 0 {
				msg := strings.TrimSpace(cs.State.Terminated.Message)
				if msg != "" {
					return fmt.Sprintf("archive Job failed (exit %d: %s); keeping local PVC intact for retry", cs.State.Terminated.ExitCode, msg)
				}

				if cs.State.Terminated.Reason != "" {
					return fmt.Sprintf("archive Job failed (exit %d, %s); keeping local PVC intact for retry", cs.State.Terminated.ExitCode, cs.State.Terminated.Reason)
				}
			}
		}
	}

	return fallback
}

func archiveJobSucceeded(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobComplete && cond.Status == corev1.ConditionTrue {
			return true
		}
	}

	return job.Status.Succeeded > 0
}

func archiveJobFailed(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
			return true
		}
	}

	return false
}

func applyStorageArchiveStatus(current *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) {
	if resolved != nil && resolved.storageArchiveStatus != nil {
		current.Status.StorageArchive = resolved.storageArchiveStatus.DeepCopy()
	}
}
