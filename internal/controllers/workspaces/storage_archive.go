package workspaces

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/version"
	pkgaws "github.com/nekomeowww/rc/pkg/aws"
)

const (
	defaultArchiveAfterSuspended     = time.Hour
	defaultArchiveKopiaImage         = "kopia/kopia:0.22.3"
	defaultArchiveHoldImage          = "registry.k8s.io/pause:3.10"
	defaultArchiveKopiaCPURequest    = "100m"
	defaultArchiveKopiaMemoryRequest = "256Mi"
	defaultArchiveKopiaCPULimit      = "2"
	defaultArchiveKopiaMemoryLimit   = "2Gi"
	defaultArchiveRestoreParallel    = 8
	defaultArchiveKopiaContentCache  = 64
	defaultArchiveKopiaMetadataCache = 128
	defaultArchiveKopiaTmpfsSize     = "1Gi"

	archiveExt4BlockSnapshotPrefix   = "ext4-block:"
	archiveBlockPushContainerName    = "block-archive"
	archiveBlockRestoreContainerName = "block-restore"

	archiveHoldPodSuffix            = "-archive-hold"
	archiveJobSuffix                = "-archive-push"
	archiveRestoreJobSuffix         = "-archive-restore"
	archiveCredsSecretSuffix        = "-archive-creds"
	archiveCredsExpiresAtAnnotation = "workspaces.rc.ayaka.io/creds-expires-at"
	archiveCredsRefreshMargin       = 10 * time.Minute
	archiveRestoreInitName          = "restore-home"
	archiveHomeVolumeName           = "home"
	archiveHomeMountPath            = "/home"
	archiveRestoreMarkerPath        = "/home/.rc-archive-restored"
	karpenterDoNotDisruptKey        = "karpenter.sh/do-not-disrupt"
	archiveSecretKeyAccessKey       = "AWS_ACCESS_KEY_ID"
	archiveSecretKeySecretKey       = "AWS_SECRET_ACCESS_KEY"
	archiveSecretKeySessionTok      = "AWS_SESSION_TOKEN"
	archiveSecretKeyRepoPass        = "KOPIA_PASSWORD"
)

// ArchiveCredentials are short-lived AWS STS or static S3 credentials scoped to
// a single Workspace archive prefix.
type ArchiveCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Expiration      time.Time
}

// StorageArchiveClient abstracts credential minting and object-prefix cleanup
// so the Workspace controller stays cloud-agnostic and testable.
type StorageArchiveClient interface {
	MintScopedCredentials(ctx context.Context, bucket, region, prefix string, sessionDuration time.Duration) (*ArchiveCredentials, error)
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
	BlockArchiveImage     string
	HoldImage             string
	Format                string
	RepoPasswordSecret    string
	DefaultAfterSuspended time.Duration
	KopiaCPURequest       *resource.Quantity
	KopiaMemoryRequest    *resource.Quantity
	KopiaCPULimit         *resource.Quantity
	KopiaMemoryLimit      *resource.Quantity
	KopiaResources        *corev1.ResourceRequirements
	KopiaContentCacheMB   int
	KopiaMetadataCacheMB  int
	KopiaTmpfsSize        *resource.Quantity
	KopiaExtraArgs        []string
	KopiaExtraEnvs        []corev1.EnvVar
	RestoreParallel       int
	RestoreMode           string
	SessionDuration       time.Duration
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
		BlockArchiveImage:     os.Getenv("RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE"),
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

	qtyFields := []struct {
		env  string
		dest **resource.Quantity
	}{
		{"RC_ARCHIVE_KOPIA_CPU_REQUEST", &cfg.KopiaCPURequest},
		{"RC_ARCHIVE_KOPIA_MEMORY_REQUEST", &cfg.KopiaMemoryRequest},
		{"RC_ARCHIVE_KOPIA_CPU_LIMIT", &cfg.KopiaCPULimit},
		{"RC_ARCHIVE_KOPIA_MEMORY_LIMIT", &cfg.KopiaMemoryLimit},
		{"RC_ARCHIVE_KOPIA_TMPFS_SIZE", &cfg.KopiaTmpfsSize},
	}
	for _, field := range qtyFields {
		if raw := strings.TrimSpace(os.Getenv(field.env)); raw != "" {
			qty, err := resource.ParseQuantity(raw)
			if err != nil || qty.Sign() <= 0 {
				return StorageArchiveConfig{}, fmt.Errorf("parse %s %q: must be a positive Kubernetes quantity", field.env, raw)
			}

			*field.dest = &qty
		}
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_RESTORE_PARALLEL")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_RESTORE_PARALLEL %q: must be a positive integer", raw)
		}

		cfg.RestoreParallel = n
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB %q: must be a positive integer", raw)
		}

		cfg.KopiaContentCacheMB = n
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_KOPIA_METADATA_CACHE_MB")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_KOPIA_METADATA_CACHE_MB %q: must be a positive integer", raw)
		}

		cfg.KopiaMetadataCacheMB = n
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_RESTORE_MODE")); raw != "" {
		if raw != managerconfig.ArchiveRestoreModePod && raw != managerconfig.ArchiveRestoreModeJob {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_RESTORE_MODE %q: must be %q or %q", raw, managerconfig.ArchiveRestoreModePod, managerconfig.ArchiveRestoreModeJob)
		}

		cfg.RestoreMode = raw
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_FORMAT")); raw != "" {
		if raw != managerconfig.ArchiveFormatKopia && raw != managerconfig.ArchiveFormatExt4Block {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_FORMAT %q: must be %q or %q", raw, managerconfig.ArchiveFormatKopia, managerconfig.ArchiveFormatExt4Block)
		}

		cfg.Format = raw
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_SESSION_DURATION")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 15*time.Minute || d > 12*time.Hour || d%time.Second != 0 {
			return StorageArchiveConfig{}, fmt.Errorf("parse RC_ARCHIVE_SESSION_DURATION %q: must be a whole-second duration between 15m and 12h", raw)
		}

		cfg.SessionDuration = d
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
		if c.SessionDuration > 0 {
			opts = append(opts, pkgaws.WithSessionDuration(c.SessionDuration))
		}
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

func (t archiveTarget) endpointURL() string {
	host, tlsDisabled := t.normalizedEndpoint()
	if host == "" {
		return ""
	}

	if tlsDisabled {
		return "http://" + host
	}

	return "https://" + host
}

type archiveRestorePlan struct {
	target          archiveTarget
	secretName      string
	kopiaImage      string
	homeBlockVolume bool
	config          StorageArchiveConfig
	override        *workspacesv1alpha1.StorageArchiveSpec
}

func (c StorageArchiveConfig) restoreParallel() int {
	if c.RestoreParallel > 0 {
		return c.RestoreParallel
	}

	return defaultArchiveRestoreParallel
}

func (c StorageArchiveConfig) kopiaContentCacheMB() int {
	if c.KopiaContentCacheMB > 0 {
		return c.KopiaContentCacheMB
	}

	return defaultArchiveKopiaContentCache
}

func (c StorageArchiveConfig) kopiaMetadataCacheMB() int {
	if c.KopiaMetadataCacheMB > 0 {
		return c.KopiaMetadataCacheMB
	}

	return defaultArchiveKopiaMetadataCache
}

func (c StorageArchiveConfig) kopiaTmpfsSize() resource.Quantity {
	if c.KopiaTmpfsSize != nil && c.KopiaTmpfsSize.Sign() > 0 {
		return c.KopiaTmpfsSize.DeepCopy()
	}

	return resource.MustParse(defaultArchiveKopiaTmpfsSize)
}

func (c StorageArchiveConfig) useRestoreJob() bool {
	return c.RestoreMode == managerconfig.ArchiveRestoreModeJob
}

func (c StorageArchiveConfig) sessionDuration() time.Duration {
	if c.SessionDuration > 0 {
		return c.SessionDuration
	}

	return pkgaws.DefaultArchiveSessionDuration
}

func (c StorageArchiveConfig) kopiaImage() string {
	if c.KopiaImage != "" {
		return c.KopiaImage
	}

	return defaultArchiveKopiaImage
}

func (c StorageArchiveConfig) blockArchiveImage() string {
	if c.BlockArchiveImage != "" {
		return c.BlockArchiveImage
	}

	return version.DefaultBlockArchiveImage()
}

// NOTICE: Block-level persistence ("ext4-block") follows the architecture used
// by E2B, Sandbox0, and Fly Sprites: streaming only allocated ext4 blocks via
// partclone.ext4 + multi-core zstd makes archive/restore O(allocated ext4
// blocks) instead of O(inode count), eliminating the 100k-1M small-file
// restore cliff (e.g. node_modules) without needing a mount-home sidecar.
// Snapshot format is encoded in Status.StorageArchive.SnapshotID via the
// "ext4-block:" prefix so clusters can roll out ext4-block progressively with
// zero CRD changes and zero-loss compatibility for legacy Kopia snapshots.
func (c StorageArchiveConfig) useExt4BlockPush(homeBlockVolume bool) bool {
	return homeBlockVolume && c.Format == managerconfig.ArchiveFormatExt4Block
}

func isExt4BlockSnapshot(snapshotID string) bool {
	return strings.HasPrefix(snapshotID, archiveExt4BlockSnapshotPrefix)
}

func useExt4BlockRestore(snapshotID string, homeBlockVolume bool) bool {
	return homeBlockVolume && isExt4BlockSnapshot(snapshotID)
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
		err := r.deleteEphemeralDockerPVC(ctx, workspace)
		if err != nil {
			return ctrl.Result{}, err
		}

		err = r.cleanupDisabledArchiveArtifacts(ctx, workspace)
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

	after := r.managerConfig(ctx).storageArchive.afterSuspended(workspace.Spec.Storage.Archive)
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

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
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

	err = r.deleteEphemeralDockerPVC(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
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

	err = r.deleteEphemeralDockerPVC(ctx, workspace)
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
	err := r.ensureArchiveHoldPod(ctx, workspace, resolved)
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
	if workspace.Status.StorageArchive != nil {
		resolved.storageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.storageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt.DeepCopy()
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
	archiveCfg := r.managerConfig(ctx).storageArchive

	target := archiveCfg.resolveTarget(workspace)
	if target.bucket == "" {
		return r.setArchiveConfigInvalid(ctx, workspace, resolved, "storage archive bucket is not configured")
	}

	var repoPass string

	if !archiveCfg.useExt4BlockPush(resolved.homeBlockVolume) || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		var passErr error

		repoPass, passErr = archiveCfg.deriveRepoPassword(workspace)
		if passErr != nil {
			return r.setArchiveConfigInvalid(ctx, workspace, resolved, passErr.Error())
		}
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
	_, err := r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass)
	if err != nil {
		return ctrl.Result{}, err
	}

	mgrCfg := r.managerConfig(ctx)
	job := buildArchivePushJob(workspace, resolved.homeClaimName, resolved.homeBlockVolume, resolved.rcKubeImage, mgrCfg.storageArchive, target, resolvedArchivePlacement(workspace, resolved, mgrCfg.docker))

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

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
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

	err = r.deleteEphemeralDockerPVC(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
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

	_, err = r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	err = r.ensureArchiveHoldPod(ctx, workspace, resolved)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("restore archive hold Pod after failed archive Job: %w", err)
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:     workspacesv1alpha1.WorkspaceStorageArchiveStateWarmSuspended,
		LastError: failureDetail,
	}
	if workspace.Status.StorageArchive != nil {
		resolved.storageArchiveStatus.SnapshotID = workspace.Status.StorageArchive.SnapshotID
		resolved.storageArchiveStatus.ArchivedAt = workspace.Status.StorageArchive.ArchivedAt.DeepCopy()
	}

	return ctrl.Result{RequeueAfter: 30 * time.Second}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "ArchiveFailed", resolved.storageArchiveStatus.LastError)
}

func (r *WorkspaceReconciler) ensureArchiveHoldPod(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) error {
	if resolved == nil || resolved.homeClaimName == "" {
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

	mgrCfg := r.managerConfig(ctx)
	hold := buildArchiveHoldPod(workspace, resolved.homeClaimName, resolved.homeBlockVolume, mgrCfg.storageArchive, resolvedArchivePlacement(workspace, resolved, mgrCfg.docker))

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

func (r *WorkspaceReconciler) deleteArchiveRestoreJob(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveRestoreJobName(workspace)}
	bg := metav1.DeletePropagationBackground

	return r.deleteArchiveObject(ctx, key, new(batchv1.Job), "archive restore Job", &client.DeleteOptions{PropagationPolicy: &bg})
}

func (r *WorkspaceReconciler) ensureArchiveCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	target archiveTarget,
	repoPass string,
) (time.Time, error) {
	if r.StorageArchiveClient == nil {
		return time.Time{}, errors.New("storage archive client is not configured")
	}

	sessionDuration := r.managerConfig(ctx).storageArchive.sessionDuration()

	creds, err := r.StorageArchiveClient.MintScopedCredentials(ctx, target.bucket, target.region, target.prefix, sessionDuration)
	if err != nil {
		return time.Time{}, fmt.Errorf("mint scoped archive STS credentials: %w", err)
	}

	data := map[string][]byte{
		archiveSecretKeyAccessKey: []byte(creds.AccessKeyID),
		archiveSecretKeySecretKey: []byte(creds.SecretAccessKey),
	}
	if repoPass != "" {
		data[archiveSecretKeyRepoPass] = []byte(repoPass)
	}

	var (
		annotations map[string]string
		expiresAt   time.Time
	)

	if creds.SessionToken != "" {
		data[archiveSecretKeySessionTok] = []byte(creds.SessionToken)

		expiresAt = creds.Expiration.UTC()
		if expiresAt.IsZero() {
			expiresAt = r.clock().Now().UTC().Add(sessionDuration)
		}

		annotations = map[string]string{
			archiveCredsExpiresAtAnnotation: expiresAt.Format(time.RFC3339),
		}
	}

	secret := &corev1.Secret{
		Name:        archiveCredsSecretName(workspace),
		Namespace:   workspace.Namespace,
		Annotations: annotations,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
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
	if apierrors.IsNotFound(err) {
		err = r.Create(ctx, secret)
		if err != nil {
			return time.Time{}, fmt.Errorf("create archive creds Secret: %w", err)
		}

		return expiresAt, nil
	} else if err != nil {
		return time.Time{}, fmt.Errorf("get archive creds Secret: %w", err)
	}

	existing.Data = secret.Data
	existing.StringData = nil

	if expiresAt.IsZero() {
		delete(existing.Annotations, archiveCredsExpiresAtAnnotation)
	} else {
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}

		existing.Annotations[archiveCredsExpiresAtAnnotation] = expiresAt.Format(time.RFC3339)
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
	resolved *resolvedWorkspace,
	pod *corev1.Pod,
) (time.Duration, error) {
	if !archiveEnabled(workspace) || !isStorageRestoring(workspace) || resolved.runtime.OS() != corev1.Linux {
		return 0, nil
	}

	if !podHasRestoreInitContainer(pod) || archiveRestoreInitSucceeded(pod) {
		return 0, nil
	}

	return r.refreshArchiveRestoreCredsSecret(ctx, workspace)
}

func (r *WorkspaceReconciler) refreshArchiveRestoreCredsSecret(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
) (time.Duration, error) {
	secret := new(corev1.Secret)
	key := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveCredsSecretName(workspace)}

	err := r.APIReader.Get(ctx, key, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get archive creds Secret: %w", err)
	}

	now := r.clock().Now().UTC()

	if err == nil {
		expiresAt, hasExpiry := archiveCredsExpiresAt(secret)
		if !hasExpiry && !secretHasSessionToken(secret) {
			return 0, nil
		}

		if hasExpiry {
			refreshAt := expiresAt.Add(-archiveCredsRefreshMargin)
			if now.Before(refreshAt) {
				return refreshAt.Sub(now), nil
			}
		}
	}

	archiveCfg := r.managerConfig(ctx).storageArchive

	target := archiveCfg.resolveTarget(workspace)
	if target.bucket == "" {
		return 0, errors.New("storage archive bucket is not configured")
	}

	var repoPass string

	isBlockRestore := workspace.Status.StorageArchive != nil && isExt4BlockSnapshot(workspace.Status.StorageArchive.SnapshotID)
	if !isBlockRestore || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		repoPass, err = archiveCfg.deriveRepoPassword(workspace)
		if err != nil {
			return 0, err
		}
	}

	expiresAt, err := r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass)
	if err != nil {
		return 0, err
	}

	logf.FromContext(ctx).Info("Refreshed archive restore STS credentials Secret", "secret", key.Name)

	if expiresAt.IsZero() {
		return 0, nil
	}

	if delay := expiresAt.Add(-archiveCredsRefreshMargin).Sub(now); delay > 0 {
		return delay, nil
	}

	return workspaceDependencyRequeue, nil
}

func podHasRestoreInitContainer(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	for i := range pod.Spec.InitContainers {
		if pod.Spec.InitContainers[i].Name == archiveRestoreInitName {
			return true
		}
	}

	return false
}

func archiveRestoreInitSucceeded(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	for i := range pod.Status.InitContainerStatuses {
		status := &pod.Status.InitContainerStatuses[i]
		if status.Name == archiveRestoreInitName {
			return status.State.Terminated != nil && status.State.Terminated.ExitCode == 0
		}
	}

	return false
}

func archiveCredsExpiresAt(secret *corev1.Secret) (time.Time, bool) {
	if secret == nil || secret.Annotations == nil {
		return time.Time{}, false
	}

	raw := strings.TrimSpace(secret.Annotations[archiveCredsExpiresAtAnnotation])
	if raw == "" {
		return time.Time{}, false
	}

	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}

	return parsed.UTC(), true
}

func secretHasSessionToken(secret *corev1.Secret) bool {
	if secret == nil {
		return false
	}

	return len(secret.Data[archiveSecretKeySessionTok]) > 0 || secret.StringData[archiveSecretKeySessionTok] != ""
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

// reconcileArchiveRestoreJob manages a standalone native runc restore Job
// (<workspace>-archive-restore) when storageArchive.restoreMode is "job" (or
// when a previously started restore Job is still in flight). Returning
// handled=false lets Reconcile proceed immediately to runtime Pod creation.
func (r *WorkspaceReconciler) reconcileArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, bool, error) {
	if resolved.runtime.OS() != corev1.Linux {
		return ctrl.Result{}, false, nil
	}

	if !archiveEnabled(workspace) {
		if workspace.Status.StorageArchive == nil {
			return ctrl.Result{}, false, nil
		}

		removed, err := r.deleteArchiveRestoreJob(ctx, workspace)
		if err != nil {
			return ctrl.Result{}, true, err
		}

		if !removed {
			err = r.deleteArchiveCredsSecret(ctx, workspace)
			if err != nil {
				return ctrl.Result{}, true, err
			}

			return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonProvisioning, "Cancelling in-flight archive restore Job before wake")
		}

		return ctrl.Result{}, false, nil
	}

	if workspace.Status.StorageArchive == nil ||
		(workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateArchived &&
			workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring) {
		if workspace.Status.StorageArchive != nil {
			removed, err := r.deleteArchiveRestoreJob(ctx, workspace)
			if err != nil {
				return ctrl.Result{}, true, err
			}

			if !removed {
				return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, nil
			}
		}

		return ctrl.Result{}, false, nil
	}

	archiveCfg := r.managerConfig(ctx).storageArchive

	useBlockRestore := useExt4BlockRestore(workspace.Status.StorageArchive.SnapshotID, resolved.homeBlockVolume)

	job := new(batchv1.Job)
	jobKey := client.ObjectKey{Namespace: workspace.Namespace, Name: archiveRestoreJobName(workspace)}

	err := r.APIReader.Get(ctx, jobKey, job)
	if apierrors.IsNotFound(err) {
		if !archiveCfg.useRestoreJob() && !useBlockRestore {
			return ctrl.Result{}, false, nil
		}

		res, startErr := r.startArchiveRestoreJob(ctx, workspace, resolved)

		return res, true, startErr
	} else if err != nil {
		return ctrl.Result{}, true, fmt.Errorf("get Workspace archive restore Job: %w", err)
	}

	if archiveJobSucceeded(job) {
		return r.completeArchiveRestoreJob(ctx, workspace, resolved)
	}

	if archiveJobFailed(job) {
		res, failErr := r.failArchiveRestoreJob(ctx, workspace, resolved, job)

		return res, true, failErr
	}

	requeue := workspaceDependencyRequeue

	credsRequeue, err := r.refreshArchiveRestoreCredsSecret(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, true, err
	}

	if credsRequeue > 0 && credsRequeue < requeue {
		requeue = credsRequeue
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	return ctrl.Result{RequeueAfter: requeue}, true, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Restoring", "Restoring Workspace home volume from S3")
}

func (r *WorkspaceReconciler) startArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, error) {
	mgrCfg := r.managerConfig(ctx)
	archiveCfg := mgrCfg.storageArchive

	target := archiveCfg.resolveTarget(workspace)
	if target.bucket == "" {
		return ctrl.Result{}, errors.New("storage archive bucket is not configured")
	}

	var (
		repoPass string
		err      error
	)

	if !useExt4BlockRestore(target.snapshotID, resolved.homeBlockVolume) || strings.TrimSpace(archiveCfg.RepoPasswordSecret) != "" {
		repoPass, err = archiveCfg.deriveRepoPassword(workspace)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	_, err = r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass)
	if err != nil {
		return ctrl.Result{}, err
	}

	job := buildArchiveRestoreJob(workspace, resolved.homeClaimName, resolved.homeBlockVolume, resolved.rcKubeImage, archiveCfg, target, resolvedArchivePlacement(workspace, resolved, mgrCfg.docker))

	err = controllerutil.SetControllerReference(workspace, job, r.Scheme)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("set Workspace owner on archive restore Job: %w", err)
	}

	err = r.Create(ctx, job)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("create Workspace archive restore Job: %w", err)
	}

	logf.FromContext(ctx).Info("Created Workspace S3 archive restore Job", "job", job.Name)

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "Restoring", "Restoring Workspace home volume from S3")
}

func (r *WorkspaceReconciler) completeArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) (ctrl.Result, bool, error) {
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateActive,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
	}

	err := r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, reasonProvisioning, "Workspace home volume restored; cleaning up restore Job")
	if err != nil {
		return ctrl.Result{}, true, err
	}

	removed, err := r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, true, err
	}

	err = r.deleteArchiveCredsSecret(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, true, err
	}

	logf.FromContext(ctx).Info("Completed Workspace S3 archive restore Job", "job", archiveRestoreJobName(workspace))

	if !removed {
		return ctrl.Result{RequeueAfter: workspaceDependencyRequeue}, true, nil
	}

	return ctrl.Result{}, false, nil
}

func (r *WorkspaceReconciler) failArchiveRestoreJob(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
	job *batchv1.Job,
) (ctrl.Result, error) {
	failureDetail := r.readArchiveRestoreJobFailureReason(ctx, job)

	_, err := r.deleteArchiveRestoreJob(ctx, workspace)
	if err != nil {
		return ctrl.Result{}, err
	}

	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt.DeepCopy(),
		LastError:  failureDetail,
	}

	return ctrl.Result{RequeueAfter: 30 * time.Second}, r.setWorkspaceStatus(ctx, client.ObjectKeyFromObject(workspace), resolved, metav1.ConditionFalse, "RestoreFailed", failureDetail)
}

func (r *WorkspaceReconciler) prepareArchiveRestore(
	ctx context.Context,
	workspace *workspacesv1alpha1.Workspace,
	resolved *resolvedWorkspace,
) error {
	if !archiveEnabled(workspace) || resolved.runtime.OS() != corev1.Linux {
		return nil
	}

	if resolved.storageArchiveStatus != nil &&
		resolved.storageArchiveStatus.State == workspacesv1alpha1.WorkspaceStorageArchiveStateActive {
		return nil
	}

	if workspace.Status.StorageArchive == nil ||
		(workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateArchived &&
			workspace.Status.StorageArchive.State != workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring) {
		return nil
	}

	archiveCfg := r.managerConfig(ctx).storageArchive

	target := archiveCfg.resolveTarget(workspace)
	if target.bucket == "" {
		return errors.New("storage archive bucket is not configured")
	}

	if isExt4BlockSnapshot(target.snapshotID) && !resolved.homeBlockVolume {
		return errors.New("cannot restore ext4-block archive snapshot onto a Filesystem home PVC")
	}

	repoPass, err := archiveCfg.deriveRepoPassword(workspace)
	if err != nil {
		return err
	}

	_, err = r.ensureArchiveCredsSecret(ctx, workspace, target, repoPass)
	if err != nil {
		return err
	}

	resolved.restoreArchive = &archiveRestorePlan{
		target:          target,
		secretName:      archiveCredsSecretName(workspace),
		kopiaImage:      archiveCfg.kopiaImage(),
		homeBlockVolume: resolved.homeBlockVolume,
		config:          archiveCfg,
		override:        workspace.Spec.Storage.Archive,
	}
	resolved.storageArchiveStatus = &workspacesv1alpha1.WorkspaceStorageArchiveStatus{
		State:      workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring,
		SnapshotID: workspace.Status.StorageArchive.SnapshotID,
		ArchivedAt: workspace.Status.StorageArchive.ArchivedAt,
	}

	return nil
}

func (r *WorkspaceReconciler) cleanupWorkspaceArchive(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (bool, error) {
	if !archiveEnabled(workspace) && workspace.Status.StorageArchive == nil {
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

	if archiveEnabled(workspace) && r.StorageArchiveClient != nil {
		archiveCfg := r.managerConfig(ctx).storageArchive

		target := archiveCfg.resolveTarget(workspace)
		if target.bucket != "" {
			err = r.StorageArchiveClient.DeletePrefix(ctx, target.bucket, target.region, target.prefix)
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
	if !isValidArchiveSnapshotID(candidate) {
		return "latest"
	}

	return candidate
}

// isValidArchiveSnapshotID restricts persisted SnapshotID values to safe
// Kopia or ext4-block identifiers so unexpected container termination output
// (which could include secret-derived text) is never echoed into Workspace.Status.
func isValidArchiveSnapshotID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}

	body := strings.TrimPrefix(id, archiveExt4BlockSnapshotPrefix)
	if body == "" {
		return false
	}

	for i := range len(body) {
		ch := body[i]

		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
		if !isAlphaNum && ch != '-' && ch != '_' {
			return false
		}
	}

	return true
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
