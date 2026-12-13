package workspaces

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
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
	pkgaws "github.com/nekomeowww/rc/pkg/aws"
)

const (
	defaultArchiveAfterSuspended = time.Hour
	defaultArchiveKopiaImage     = "kopia/kopia:0.22.3"
	defaultArchiveHoldImage      = "registry.k8s.io/pause:3.10"

	archiveHoldPodSuffix       = "-archive-hold"
	archiveJobSuffix           = "-archive-push"
	archiveRestoreJobSuffix    = "-archive-restore"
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

// ArchiveCredentials are short-lived AWS STS or static S3 credentials scoped to
// a single Workspace archive prefix.
type ArchiveCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// StorageArchiveClient abstracts credential minting and object-prefix cleanup
// so the Workspace controller stays cloud-agnostic and testable.
type StorageArchiveClient interface {
	MintScopedCredentials(ctx context.Context, bucket, region, prefix string) (*ArchiveCredentials, error)
	DeletePrefix(ctx context.Context, bucket, region, prefix string) error
}

// StorageArchiveConfig holds cluster-level defaults for Workspace kopia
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

// LoadStorageArchiveConfigFromEnv parses RC_ARCHIVE_* environment variables and
// fails fast if RC_ARCHIVE_AFTER_SUSPENDED is malformed.
func LoadStorageArchiveConfigFromEnv() (StorageArchiveConfig, error) {
	cfg := StorageArchiveConfig{
		ClusterName:           os.Getenv("RC_ARCHIVE_CLUSTER_NAME"),
		DefaultBucket:         os.Getenv("RC_ARCHIVE_S3_BUCKET"),
		DefaultRegion:         os.Getenv("RC_ARCHIVE_AWS_REGION"),
		Endpoint:              os.Getenv("RC_ARCHIVE_S3_ENDPOINT"),
		DisableTLS:            strings.EqualFold(os.Getenv("RC_ARCHIVE_S3_DISABLE_TLS"), hotMountLabelValue),
		AccessRoleARN:         os.Getenv("RC_ARCHIVE_ACCESS_ROLE_ARN"),
		StaticAccessKeyID:     os.Getenv("RC_ARCHIVE_STATIC_ACCESS_KEY_ID"),
		StaticSecretAccessKey: os.Getenv("RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY"),
		KopiaImage:            os.Getenv("RC_ARCHIVE_KOPIA_IMAGE"),
		HoldImage:             os.Getenv("RC_ARCHIVE_HOLD_IMAGE"),
		RepoPasswordSecret:    os.Getenv("RC_ARCHIVE_REPO_PASSWORD_SECRET"),
	}

	if raw := os.Getenv("RC_ARCHIVE_AFTER_SUSPENDED"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_AFTER_SUSPENDED %q: %w", raw, err)
		}

		cfg.DefaultAfterSuspended = d
	}

	return cfg, nil
}

// NewClient builds the configured StorageArchiveClient, or returns (nil, nil)
// when no archive credential source is configured.
func (c StorageArchiveConfig) NewClient(ctx context.Context) (StorageArchiveClient, error) {
	hasRole := c.AccessRoleARN != ""
	hasStatic := c.StaticAccessKeyID != "" && c.StaticSecretAccessKey != ""

	if !hasRole && !hasStatic {
		return nil, nil
	}

	if hasRole && hasStatic {
		return nil, errors.New("configure either RC_ARCHIVE_ACCESS_ROLE_ARN or static S3 credentials, not both")
	}

	opts := []pkgaws.S3ArchiveClientOption{
		pkgaws.WithRegion(c.DefaultRegion),
	}
	if c.Endpoint != "" {
		opts = append(opts, pkgaws.WithEndpoint(c.Endpoint))
	}

	if hasRole {
		opts = append(opts, pkgaws.WithAccessRoleARN(c.AccessRoleARN))
	} else {
		opts = append(opts, pkgaws.WithStaticCredentials(c.StaticAccessKeyID, c.StaticSecretAccessKey))
	}

	return NewAWSStorageArchiveClient(ctx, opts...)
}

// archiveTarget carries all resolved object-store coordinates for one Workspace
// archive or restore operation.
type archiveTarget struct {
	bucket     string
	region     string
	prefix     string
	endpoint   string
	disableTLS bool
	snapshotID string
}

func (t archiveTarget) normalizedEndpoint() (string, bool) {
	tlsDisabled := t.disableTLS
	if t.endpoint == "" {
		return "", tlsDisabled
	}

	ep := t.endpoint
	if trimmed, ok := strings.CutPrefix(ep, "http://"); ok {
		ep = trimmed
		tlsDisabled = true
	} else {
		ep = strings.TrimPrefix(ep, "https://")
	}

	return strings.TrimRight(ep, "/"), tlsDisabled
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

func (c StorageArchiveConfig) resolveTarget(workspace *workspacesv1alpha1.Workspace) archiveTarget {
	var spec *workspacesv1alpha1.StorageArchiveSpec
	if workspace.Spec.Storage != nil {
		spec = workspace.Spec.Storage.Archive
	}

	target := archiveTarget{
		bucket:     c.DefaultBucket,
		region:     c.DefaultRegion,
		endpoint:   c.Endpoint,
		disableTLS: c.DisableTLS,
	}

	if spec != nil {
		if spec.S3 != nil {
			if spec.S3.Bucket != "" {
				target.bucket = spec.S3.Bucket
			}

			if spec.S3.Region != "" {
				target.region = spec.S3.Region
			}
		}

		if spec.Prefix != "" {
			target.prefix = strings.Trim(spec.Prefix, "/")
		}
	}

	if target.prefix == "" {
		cluster := c.ClusterName
		if cluster == "" {
			cluster = "default"
		}

		target.prefix = fmt.Sprintf("%s/%s/%s", cluster, workspace.Namespace, workspace.Name)
	}

	if workspace.Status.StorageArchive != nil {
		target.snapshotID = workspace.Status.StorageArchive.SnapshotID
	}

	return target
}

func (c StorageArchiveConfig) deriveRepoPassword(workspace *workspacesv1alpha1.Workspace) (string, error) {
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

func isStorageRestoring(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring
}

func archiveHoldPodName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + archiveHoldPodSuffix
}

func archiveJobName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + archiveJobSuffix
}

func archiveRestoreJobName(workspace *workspacesv1alpha1.Workspace) string {
	return workspace.Name + archiveRestoreJobSuffix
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
	if !archiveEnabled(workspace) || resolved.runtime.OS() != corev1.Linux {
		err := r.cleanupDisabledArchiveArtifacts(ctx, workspace)
		if err != nil {
			return ctrl.Result{}, err
		}

		return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace runtime is suspended")
	}

	// Already marked Archived: finish cleaning up any leftover local PVC, Job,
	// or creds Secret (crash-safe when status write succeeded before cleanup).
	if isStorageArchived(workspace) {
		return r.reconcileArchivedCleanup(ctx, workspace, resolved)
	}

	// Never create read-only archive-hold or archive-push Pods against an
	// unbound (e.g. WaitForFirstConsumer Pending) PVC or an incompletely
	// restored PVC (State == Restoring): an unbound PVC binds a brand-new
	// unformatted volume that fails read-only mount, and an unrestored PVC
	// (even if already Bound) risks overwriting a prior S3 snapshot with an
	// empty disk.
	if resolved.homeClaimUnbound || isStorageRestoring(workspace) {
		return r.reconcileUnboundSuspendedArchive(ctx, workspace, resolved)
	}

	now := r.clock().Now()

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

func (r *WorkspaceReconciler) reconcileArchivedCleanup(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, error) {
	err := r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.deleteArchiveJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !resolved.homeClaimMissing && resolved.homeClaimName != "" {
		claim := new(corev1.PersistentVolumeClaim)
		claim.Name = resolved.homeClaimName
		claim.Namespace = workspace.Namespace

		err = r.Delete(ctx, claim)
		if err != nil && !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("delete archived home PVC: %w", err)
		}

		logf.FromContext(ctx).Info("Deleted archived Workspace home PVC", "pvc", resolved.homeClaimName)
	}

	resolved.storageArchiveStatus = workspace.Status.StorageArchive.DeepCopy()
	resolved.setStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

	return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace home volume is archived in S3")
}

func (r *WorkspaceReconciler) reconcileUnboundSuspendedArchive(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, error) {
	_, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	_, err = r.deleteArchivePushJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	// If a prior S3 snapshot exists (e.g. a wake attempt created a fresh PVC
	// and then suspended before the runtime Pod scheduled or before
	// restore-home completed), restore Archived state and remove the unused or
	// incomplete local PVC.
	if workspace.Status.StorageArchive != nil && workspace.Status.StorageArchive.SnapshotID != "" {
		if resolved.homeClaimName != "" {
			claim := new(corev1.PersistentVolumeClaim)
			claim.Name = resolved.homeClaimName
			claim.Namespace = workspace.Namespace

			err = r.Delete(ctx, claim)
			if err != nil && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("delete unrestored home PVC: %w", err)
			}
		}

		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
			SnapshotID: workspace.Status.StorageArchive.SnapshotID,
			ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
		}
		resolved.setStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

		return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace home volume is archived in S3")
	}

	return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace runtime is suspended")
}

func (r *WorkspaceReconciler) reconcileWarmSuspend(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	remaining time.Duration,
) (ctrl.Result, error) {
	err := r.ensureArchiveHoldPod(ctx, workspace, resolved.homeClaimName, resolved.homeBlockVolume)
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

func (r *WorkspaceReconciler) setArchiveConfigInvalid(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	errMsg string,
) (ctrl.Result, error) {
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
		LastError: errMsg,
	}

	return ctrl.Result{}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "ArchiveConfigInvalid", errMsg)
}

func (r *WorkspaceReconciler) setArchivingRequeue(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	message string,
) (ctrl.Result, error) {
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State: workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.storageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.storageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Archiving", message)
}

func (r *WorkspaceReconciler) reconcileArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	now time.Time,
) (ctrl.Result, error) {
	target := r.StorageArchive.resolveTarget(workspace)
	if target.bucket == "" {
		return r.setArchiveConfigInvalid(ctx, workspace, resolved, "storage archive bucket is not configured")
	}

	repoPass, passErr := r.StorageArchive.deriveRepoPassword(workspace)
	if passErr != nil {
		return r.setArchiveConfigInvalid(ctx, workspace, resolved, passErr.Error())
	}

	removedHold, err := r.deleteArchiveHoldPod(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	if !removedHold {
		return r.setArchivingRequeue(ctx, workspace, resolved, "Stopping warm-suspend hold Pod before S3 archive")
	}

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveJobName(workspace)}

	err = r.APIReader.Get(ctx, jobKey, job)
	if apierrors.IsNotFound(err) {
		return r.startArchivePushJob(ctx, workspace, resolved, target, repoPass)
	} else if err != nil {
		return ctrl.Result{}, fmt.Errorf("get Workspace archive Job: %w", err)
	}

	if archiveJobSucceeded(job) {
		return r.completeArchiveJob(ctx, workspace, resolved, job, now)
	}

	if archiveJobFailed(job) {
		return r.failArchiveJob(ctx, workspace, resolved, job)
	}

	return r.setArchivingRequeue(ctx, workspace, resolved, "Archiving Workspace home volume to S3")
}

func (r *WorkspaceReconciler) startArchivePushJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	target archiveTarget,
	repoPass string,
) (ctrl.Result, error) {
	err := r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass)
	if err != nil {
		return ctrl.Result{}, err
	}

	job := buildArchivePushJob(workspace, resolved.homeClaimName, resolved.homeBlockVolume, resolved.rcKubeImage, r.StorageArchive, target, effectiveArchivePlacement(workspace, r.Docker))

	err = controllerutil.SetControllerReference(workspace, job, r.Scheme)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("set Workspace owner on archive Job: %w", err)
	}

	err = r.Create(ctx, job)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("create Workspace archive Job: %w", err)
	}

	logf.FromContext(ctx).Info("Created Workspace S3 archive Job", "job", job.Name)

	return r.setArchivingRequeue(ctx, workspace, resolved, "Archiving Workspace home volume to S3")
}

func (r *WorkspaceReconciler) completeArchiveJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	job *batchv1.Job,
	now time.Time,
) (ctrl.Result, error) {
	snapshotID := r.readArchiveJobSnapshotID(ctx, job)

	// Persist Archived status BEFORE deleting the local PVC so a crash or
	// status-update conflict can never leave the Workspace stuck in
	// VolumeClaimLost with a missing PVC and State==Archiving.
	archivedAt := metav1.NewTime(now)
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateArchived,
		SnapshotID: snapshotID,
		ArchivedAt: &archivedAt,
	}
	resolved.setStorage(metav1.ConditionTrue, "Archived", "Workspace home volume is archived in S3")

	err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonSuspended, "Workspace home volume is archived in S3")
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.deleteArchiveJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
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

	return ctrl.Result{}, nil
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

	err = r.deleteArchiveJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.ensureArchiveHoldPod(ctx, workspace, resolved.homeClaimName, resolved.homeBlockVolume)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
		LastError: failureDetail,
	}

	return ctrl.Result{RequeueAfter: 30 * time.Second}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "ArchiveFailed", resolved.storageArchiveStatus.LastError)
}

func (r *WorkspaceReconciler) ensureArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, homeClaimName string, homeBlockVolume bool) error {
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

	hold := buildArchiveHoldPod(workspace, homeClaimName, homeBlockVolume, r.StorageArchive, effectiveArchivePlacement(workspace, r.Docker))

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

func (r *WorkspaceReconciler) deleteArchiveObject(
	ctx context.Context,
	key client.ObjectKey,
	obj client.Object,
	kind string,
	opts ...client.DeleteOption,
) (bool, error) {
	err := r.APIReader.Get(ctx, key, obj)
	if apierrors.IsNotFound(err) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("get %s: %w", kind, err)
	}

	if obj.GetDeletionTimestamp().IsZero() {
		err = r.Delete(ctx, obj, opts...)
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete %s: %w", kind, err)
		}
	}

	return false, nil
}

func (r *WorkspaceReconciler) deleteArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveHoldPodName(workspace)}

	return r.deleteArchiveObject(ctx, key, new(corev1.Pod), "archive hold Pod")
}

// deleteArchivePushJob cancels and removes any in-flight or leftover archive
// Job so waking during Archiving cannot orphan the Job or cause a subsequent
// suspend to treat a stale Complete Job as a fresh archive.
func (r *WorkspaceReconciler) deleteArchivePushJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveJobName(workspace)}
	bg := metav1.DeletePropagationBackground

	removed, err := r.deleteArchiveObject(ctx, key, new(batchv1.Job), "archive push Job", &client.DeleteOptions{PropagationPolicy: &bg})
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
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveRestoreJobName(workspace)}
	bg := metav1.DeletePropagationBackground

	removed, err := r.deleteArchiveObject(ctx, key, new(batchv1.Job), "archive restore Job", &client.DeleteOptions{PropagationPolicy: &bg})
	if err != nil || removed {
		return removed, err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return false, err
	}

	return false, nil
}

func (r *WorkspaceReconciler) deleteArchiveJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) error {
	job := new(batchv1.Job)
	job.Name = archiveJobName(workspace)
	job.Namespace = workspace.Namespace
	bg := metav1.DeletePropagationBackground

	err := r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &bg})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete Workspace archive Job: %w", err)
	}

	return nil
}

func (r *WorkspaceReconciler) ensureArchiveCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	target archiveTarget,
	repoPass string,
) error {
	if r.StorageArchiveClient == nil {
		return errors.New("storage archive client is not configured")
	}

	creds, err := r.StorageArchiveClient.MintScopedCredentials(ctx, target.bucket, target.region, target.prefix)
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

// reconcileArchiveRestoreJob runs a standalone non-Kata (runc) Job to restore
// an Archived Workspace's home PVC from S3 before creating the runtime Pod.
// Returns handled=true while restoration or restore-Job cleanup is in progress.
func (r *WorkspaceReconciler) reconcileArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, bool, error) {
	if !archiveEnabled(workspace) || resolved.runtime.OS() != corev1.Linux {
		return ctrl.Result{}, false, nil
	}

	if !isStorageArchived(workspace) && !isStorageRestoring(workspace) {
		return ctrl.Result{}, false, nil
	}

	target := r.StorageArchive.resolveTarget(workspace)
	if target.bucket == "" {
		return ctrl.Result{}, true, errors.New("storage archive bucket is not configured")
	}

	repoPass, err := r.StorageArchive.deriveRepoPassword(workspace)
	if err != nil {
		return ctrl.Result{}, true, err
	}

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveRestoreJobName(workspace)}

	err = r.APIReader.Get(ctx, jobKey, job)
	if apierrors.IsNotFound(err) {
		err = r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		restoreJob := buildArchiveRestoreJob(
			workspace,
			resolved.homeClaimName,
			resolved.homeBlockVolume,
			resolved.rcKubeImage,
			r.StorageArchive,
			target,
			effectiveArchivePlacement(workspace, r.Docker),
		)

		err = controllerutil.SetControllerReference(workspace, restoreJob, r.Scheme)
		if err != nil {
			return ctrl.Result{}, true, fmt.Errorf("set Workspace owner on archive restore Job: %w", err)
		}

		err = r.Create(ctx, restoreJob)
		if err != nil {
			return ctrl.Result{}, true, fmt.Errorf("create Workspace archive restore Job: %w", err)
		}

		logf.FromContext(ctx).Info("Created Workspace S3 archive restore Job", "job", restoreJob.Name)

		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
			SnapshotID: workspace.Status.StorageArchive.SnapshotID,
			ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
		}

		return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, r.setWorkspaceStatus(
			ctx,
			client.ObjectKeyFromObject(workspace),
			resolved,
			metav1.ConditionFalse,
			"Restoring",
			"Restoring Workspace home volume from S3",
		)
	} else if err != nil {
		return ctrl.Result{}, true, fmt.Errorf("get Workspace archive restore Job: %w", err)
	}

	if archiveJobSucceeded(job) {
		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
			SnapshotID: workspace.Status.StorageArchive.SnapshotID,
			ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
		}

		err = r.setWorkspaceStatus(
			ctx,
			client.ObjectKeyFromObject(workspace),
			resolved,
			metav1.ConditionFalse,
			reasonStarting,
			"Workspace home volume restored from S3",
		)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		_, err = r.deleteArchiveRestoreJob(ctx, workspace)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		err = r.deleteArchiveCredsSecret(ctx, workspace)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, nil
	}

	if archiveJobFailed(job) {
		failureDetail := r.readArchiveRestoreJobFailureReason(ctx, job)

		err = r.deleteArchiveCredsSecret(ctx, workspace)
		if err != nil {
			logf.FromContext(ctx).Error(err, "Failed to clean up archive creds Secret after failed restore Job")
		}

		_, err = r.deleteArchiveRestoreJob(ctx, workspace)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
			State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
			SnapshotID: workspace.Status.StorageArchive.SnapshotID,
			ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
			LastError:  failureDetail,
		}

		return ctrl.Result{RequeueAfter: 30 * time.Second}, true, r.setWorkspaceStatus(
			ctx,
			client.ObjectKeyFromObject(workspace),
			resolved,
			metav1.ConditionFalse,
			"RestoreFailed",
			failureDetail,
		)
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, r.setWorkspaceStatus(
		ctx,
		client.ObjectKeyFromObject(workspace),
		resolved,
		metav1.ConditionFalse,
		"Restoring",
		"Restoring Workspace home volume from S3",
	)
}

func (r *WorkspaceReconciler) readArchiveRestoreJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	const fallback = "archive restore Job failed; retrying restore from S3"

	term := r.findArchiveJobTerminatedStatus(ctx, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode != 0
	})
	if term == nil {
		return fallback
	}

	if term.Reason != "" {
		return fmt.Sprintf("archive restore Job failed (exit %d, %s); retrying restore from S3", term.ExitCode, term.Reason)
	}

	return fmt.Sprintf("archive restore Job failed (exit %d); retrying restore from S3", term.ExitCode)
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

	err = r.deleteArchiveJob(ctx, workspace)
	if err != nil {
		return err
	}

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return err
	}

	if archiveEnabled(workspace) && r.StorageArchiveClient != nil {
		target := r.StorageArchive.resolveTarget(workspace)
		if target.bucket != "" {
			err = r.StorageArchiveClient.DeletePrefix(ctx, target.bucket, target.region, target.prefix)
			if err != nil {
				return fmt.Errorf("delete Workspace S3 archive prefix: %w", err)
			}
		}
	}

	return nil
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

	return strings.TrimSpace(term.Message)
}

// readArchiveJobFailureReason reports only the exit code and container Reason
// (never raw termination message text) so credential material from the Job
// container cannot be echoed into Workspace.Status.
func (r *WorkspaceReconciler) readArchiveJobFailureReason(ctx context.Context, job *batchv1.Job) string {
	const fallback = "archive Job failed; keeping local PVC intact for retry"

	term := r.findArchiveJobTerminatedStatus(ctx, job, func(t *corev1.ContainerStateTerminated) bool {
		return t.ExitCode != 0
	})
	if term == nil {
		return fallback
	}

	if term.Reason != "" {
		return fmt.Sprintf("archive Job failed (exit %d, %s); keeping local PVC intact for retry", term.ExitCode, term.Reason)
	}

	return fmt.Sprintf("archive Job failed (exit %d); keeping local PVC intact for retry", term.ExitCode)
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
