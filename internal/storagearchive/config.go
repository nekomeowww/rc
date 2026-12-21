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

package storagearchive

import (
	"cmp"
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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/version"
	pkgaws "github.com/nekomeowww/rc/pkg/aws"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

const (
	// FormatKopia selects file-level Kopia snapshots.
	FormatKopia = managerconfig.ArchiveFormatKopia
	// FormatExt4Block selects partclone.ext4 + zstd block-level snapshots.
	FormatExt4Block = managerconfig.ArchiveFormatExt4Block
	// FormatVolumeSnapshot selects CSI VolumeSnapshot archiving and lazy restores.
	FormatVolumeSnapshot = managerconfig.ArchiveFormatVolumeSnapshot

	// Ext4BlockSnapshotPrefix prefixes Status.StorageArchive.SnapshotID for
	// ext4-block snapshots so clusters can roll out ext4-block progressively
	// with zero-loss compatibility for legacy Kopia snapshots.
	Ext4BlockSnapshotPrefix = "ext4-block:"
	// VolumeSnapshotPrefix prefixes Status.StorageArchive.SnapshotID for CSI
	// VolumeSnapshot archives so clusters can roll out VolumeSnapshot archiving
	// with zero-downtime compatibility for legacy S3 (Kopia / ext4-block) archives.
	VolumeSnapshotPrefix = "volumesnapshot:"
	// DefaultVolumeSnapshotKeepLatest is the default number of ready
	// VolumeSnapshots retained per Workspace.
	DefaultVolumeSnapshotKeepLatest = 2

	// BlockPushContainerName is the container name for ext4-block push Jobs.
	BlockPushContainerName = "block-archive"
	// BlockRestoreContainerName is the container name for ext4-block restore Jobs.
	BlockRestoreContainerName = "block-restore"

	// HoldPodSuffix is appended to a Workspace name for warm-suspend hold Pods.
	HoldPodSuffix = "-archive-hold"
	// PushJobSuffix is appended to a Workspace name for archive push Jobs.
	PushJobSuffix = "-archive-push"
	// RestoreJobSuffix is appended to a Workspace name for archive restore Jobs.
	RestoreJobSuffix = "-archive-restore"
	// CredsSecretSuffix is appended to a Workspace name for scoped credentials Secrets.
	CredsSecretSuffix = "-archive-creds"

	// CredsExpiresAtAnnotation records the RFC3339 expiry timestamp of minted STS credentials.
	CredsExpiresAtAnnotation = metadata.AnnotationStorageArchiveCredsExpiresAt
	// CredsRefreshMargin is how early before expiry STS credentials are refreshed.
	CredsRefreshMargin = 10 * time.Minute

	// RestoreInitName is the initContainer name used for in-Pod Kopia restores.
	RestoreInitName = "restore-home"
	// HomeVolumeName is the volume name for the Workspace home PVC.
	HomeVolumeName = "home"
	// HomeMountPath is the mount path for filesystem home volumes in archive containers.
	HomeMountPath = "/home"
	// RestoreMarkerPath is the idempotency marker written after a Kopia restore finishes.
	RestoreMarkerPath = "/home/.rc-archive-restored"

	// SecretKeyAccessKey is the Secret data key for AWS_ACCESS_KEY_ID.
	SecretKeyAccessKey = "AWS_ACCESS_KEY_ID"
	// SecretKeySecretKey is the Secret data key for AWS_SECRET_ACCESS_KEY.
	SecretKeySecretKey = "AWS_SECRET_ACCESS_KEY"
	// SecretKeySessionToken is the Secret data key for AWS_SESSION_TOKEN.
	SecretKeySessionToken = "AWS_SESSION_TOKEN"
	// SecretKeyRepoPassword is the Secret data key for KOPIA_PASSWORD.
	SecretKeyRepoPassword = "KOPIA_PASSWORD"

	// WorkspaceManagedByLabel identifies the Workspace owning an archive resource.
	WorkspaceManagedByLabel = metadata.LabelWorkspace
	// HoldNodeAnnotation records the node pinned by a non-mounting hold Pod.
	HoldNodeAnnotation = metadata.AnnotationStorageArchiveHoldNode
	// KarpenterDoNotDisruptKey protects archive Pods and Jobs from Karpenter eviction.
	KarpenterDoNotDisruptKey = "karpenter.sh/do-not-disrupt"
	// KarpenterDisruptedKey is the taint Karpenter applies to nodes marked for disruption.
	KarpenterDisruptedKey = "karpenter.sh/disrupted"

	// DefaultKopiaImage is the built-in Kopia container image.
	DefaultKopiaImage = "kopia/kopia:0.22.3"
	// DefaultKopiaTmpfsSize is the default tmpfs size limit for Kopia cache/config.
	DefaultKopiaTmpfsSize = "1Gi"
	// KopiaTmpVolumeName is the volume name for the Kopia tmpfs EmptyDir.
	KopiaTmpVolumeName = "kopia-tmp"
	// KopiaTmpMountPath is the mount path for the Kopia tmpfs EmptyDir.
	KopiaTmpMountPath = "/tmp/kopia"
	// JobActiveDeadlineSeconds is the default activeDeadlineSeconds on archive Jobs.
	JobActiveDeadlineSeconds = int64(1800)

	defaultAfterSuspended     = time.Hour
	defaultHoldImage          = "registry.k8s.io/pause:3.10"
	defaultKopiaCPURequest    = "100m"
	defaultKopiaMemoryRequest = "256Mi"
	defaultKopiaCPULimit      = "2"
	defaultKopiaMemoryLimit   = "2Gi"
	defaultRestoreParallel    = 8
	defaultKopiaContentCache  = 64
	defaultKopiaMetadataCache = 128

	archiveShell      = "/bin/sh"
	archiveTrueString = "true"
)

// Config holds cluster-level defaults for Workspace home-volume archiving.
type Config struct {
	ClusterName                        string
	DefaultBucket                      string
	DefaultRegion                      string
	Endpoint                           string
	DisableTLS                         bool
	AccessRoleARN                      string
	StaticAccessKeyID                  string
	StaticSecretAccessKey              string
	KopiaImage                         string
	BlockArchiveImage                  string
	HoldImage                          string
	Format                             string
	RepoPasswordSecret                 string
	DefaultAfterSuspended              time.Duration
	DefaultAfterSuspendedSet           bool
	VolumeSnapshotClassName            string
	VolumeSnapshotKeepLatest           int
	VolumeSnapshotRestoreStorageClass  string
	VolumeSnapshotFallbackStorageClass string
	KopiaCPURequest                    *resource.Quantity
	KopiaMemoryRequest                 *resource.Quantity
	KopiaCPULimit                      *resource.Quantity
	KopiaMemoryLimit                   *resource.Quantity
	KopiaResources                     *corev1.ResourceRequirements
	KopiaContentCacheMB                int
	KopiaMetadataCacheMB               int
	KopiaTmpfsSize                     *resource.Quantity
	KopiaExtraArgs                     []string
	KopiaExtraEnvs                     []corev1.EnvVar
	RestoreParallel                    int
	RestoreMode                        string
	SessionDuration                    time.Duration
}

// Target carries all resolved object-store coordinates for one Workspace
// archive or restore operation.
type Target struct {
	Bucket     string
	Region     string
	Prefix     string
	Endpoint   string
	DisableTLS bool
	SnapshotID string
}

// RestorePlan holds the resolved inputs for injecting an in-Pod Kopia restore
// initContainer into a Workspace runtime Pod.
type RestorePlan struct {
	Target          Target
	SecretName      string
	KopiaImage      string
	HomeBlockVolume bool
	Config          Config
	Override        *workspacesv1alpha1.StorageArchiveSpec
}

// LoadConfigFromEnv parses RC_ARCHIVE_* environment variables and fails fast if
// any duration, quantity, integer, format, or restore-mode value is malformed.
func LoadConfigFromEnv() (Config, error) {
	cfg := Config{
		ClusterName:           os.Getenv("RC_ARCHIVE_CLUSTER_NAME"),
		DefaultBucket:         os.Getenv("RC_ARCHIVE_S3_BUCKET"),
		DefaultRegion:         os.Getenv("RC_ARCHIVE_AWS_REGION"),
		Endpoint:              os.Getenv("RC_ARCHIVE_S3_ENDPOINT"),
		DisableTLS:            strings.EqualFold(os.Getenv("RC_ARCHIVE_S3_DISABLE_TLS"), archiveTrueString),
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
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_AFTER_SUSPENDED %q: %w", raw, err)
		}

		cfg.DefaultAfterSuspended = d
		cfg.DefaultAfterSuspendedSet = true
	}

	qtyFields := []struct {
		env  string
		dest **resource.Quantity
	}{
		{
			env:  "RC_ARCHIVE_KOPIA_CPU_REQUEST",
			dest: &cfg.KopiaCPURequest,
		},
		{
			env:  "RC_ARCHIVE_KOPIA_MEMORY_REQUEST",
			dest: &cfg.KopiaMemoryRequest,
		},
		{
			env:  "RC_ARCHIVE_KOPIA_CPU_LIMIT",
			dest: &cfg.KopiaCPULimit,
		},
		{
			env:  "RC_ARCHIVE_KOPIA_MEMORY_LIMIT",
			dest: &cfg.KopiaMemoryLimit,
		},
		{
			env:  "RC_ARCHIVE_KOPIA_TMPFS_SIZE",
			dest: &cfg.KopiaTmpfsSize,
		},
	}
	for _, field := range qtyFields {
		if raw := strings.TrimSpace(os.Getenv(field.env)); raw != "" {
			qty, err := resource.ParseQuantity(raw)
			if err != nil || qty.Sign() <= 0 {
				return Config{}, fmt.Errorf("parse %s %q: must be a positive Kubernetes quantity", field.env, raw)
			}

			*field.dest = &qty
		}
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_RESTORE_PARALLEL")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_RESTORE_PARALLEL %q: must be a positive integer", raw)
		}

		cfg.RestoreParallel = n
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB %q: must be a positive integer", raw)
		}

		cfg.KopiaContentCacheMB = n
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_KOPIA_METADATA_CACHE_MB")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_KOPIA_METADATA_CACHE_MB %q: must be a positive integer", raw)
		}

		cfg.KopiaMetadataCacheMB = n
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_RESTORE_MODE")); raw != "" {
		if raw != managerconfig.ArchiveRestoreModePod && raw != managerconfig.ArchiveRestoreModeJob {
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_RESTORE_MODE %q: must be %q or %q", raw, managerconfig.ArchiveRestoreModePod, managerconfig.ArchiveRestoreModeJob)
		}

		cfg.RestoreMode = raw
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_FORMAT")); raw != "" {
		if raw != FormatKopia && raw != FormatExt4Block && raw != FormatVolumeSnapshot {
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_FORMAT %q: must be %q, %q, or %q", raw, FormatKopia, FormatExt4Block, FormatVolumeSnapshot)
		}

		cfg.Format = raw
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_SESSION_DURATION")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 15*time.Minute || d > 12*time.Hour || d%time.Second != 0 {
			return Config{}, fmt.Errorf("parse RC_ARCHIVE_SESSION_DURATION %q: must be a whole-second duration between 15m and 12h", raw)
		}

		cfg.SessionDuration = d
	}

	return cfg, nil
}

// WithManagerConfig takes all non-secret settings from the resolved manager
// configuration. Only credentials survive a reload that removes a setting.
func (c Config) WithManagerConfig(cfg managerconfig.StorageArchiveConfig) Config {
	kopia := ptr.Deref(cfg.Kopia, managerconfig.KopiaConfig{})
	volSnap := ptr.Deref(cfg.VolumeSnapshot, managerconfig.VolumeSnapshotConfig{})
	out := Config{
		StaticAccessKeyID:     c.StaticAccessKeyID,
		StaticSecretAccessKey: c.StaticSecretAccessKey,
		RepoPasswordSecret:    c.RepoPasswordSecret,

		ClusterName:                        cfg.ClusterName,
		DefaultBucket:                      cfg.Bucket,
		DefaultRegion:                      cfg.Region,
		Endpoint:                           cfg.Endpoint,
		DisableTLS:                         ptr.Deref(cfg.DisableTLS, false),
		AccessRoleARN:                      cfg.AccessRoleARN,
		DefaultAfterSuspended:              ptr.Deref(cfg.AfterSuspended, metav1.Duration{}).Duration,
		DefaultAfterSuspendedSet:           cfg.AfterSuspended != nil,
		SessionDuration:                    ptr.Deref(cfg.SessionDuration, metav1.Duration{}).Duration,
		BlockArchiveImage:                  cfg.BlockArchiveImage,
		HoldImage:                          cfg.HoldImage,
		Format:                             cfg.Format,
		RestoreParallel:                    ptr.Deref(cfg.RestoreParallel, 0),
		RestoreMode:                        cfg.RestoreMode,
		VolumeSnapshotClassName:            volSnap.SnapshotClassName,
		VolumeSnapshotKeepLatest:           ptr.Deref(volSnap.KeepLatest, 0),
		VolumeSnapshotRestoreStorageClass:  volSnap.RestoreStorageClassName,
		VolumeSnapshotFallbackStorageClass: volSnap.FallbackStorageClassName,

		KopiaImage:           cfg.ResolveKopiaImage(),
		KopiaResources:       kopia.Resources.DeepCopy(),
		KopiaContentCacheMB:  ptr.Deref(kopia.ContentCacheMB, 0),
		KopiaMetadataCacheMB: ptr.Deref(kopia.MetadataCacheMB, 0),
		KopiaTmpfsSize:       kopia.TmpfsSize,
	}

	if cfg.KopiaResources != nil {
		out.KopiaCPURequest = cfg.KopiaResources.CPURequest
		out.KopiaMemoryRequest = cfg.KopiaResources.MemoryRequest
		out.KopiaCPULimit = cfg.KopiaResources.CPULimit
		out.KopiaMemoryLimit = cfg.KopiaResources.MemoryLimit
	}

	if len(kopia.ExtraArgs) > 0 {
		out.KopiaExtraArgs = kopia.ExtraArgs
	}
	if len(kopia.ExtraEnvs) > 0 {
		out.KopiaExtraEnvs = kopia.ExtraEnvs
	}

	return out
}

// NewClient builds the configured archive Client, or returns (nil, nil) when no
// archive credential source is configured.
func (c Config) NewClient(ctx context.Context) (Client, error) {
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

	return NewAWSClient(ctx, opts...)
}

// NormalizedEndpoint strips any scheme and trailing slash from Endpoint and
// returns whether TLS should be disabled.
func (t Target) NormalizedEndpoint() (string, bool) {
	tlsDisabled := t.DisableTLS
	if t.Endpoint == "" {
		return "", tlsDisabled
	}

	ep := t.Endpoint
	if trimmed, ok := strings.CutPrefix(ep, "http://"); ok {
		ep = trimmed
		tlsDisabled = true
	} else {
		ep = strings.TrimPrefix(ep, "https://")
	}

	return strings.TrimRight(ep, "/"), tlsDisabled
}

// EndpointURL returns the normalized scheme + host endpoint URL, or "" when
// targeting standard AWS S3 endpoints.
func (t Target) EndpointURL() string {
	host, tlsDisabled := t.NormalizedEndpoint()
	if host == "" {
		return ""
	}

	if tlsDisabled {
		return "http://" + host
	}

	return "https://" + host
}

// ValidateTarget checks that target contains the minimum required object-store
// coordinates for an archive or restore operation.
func ValidateTarget(target Target) error {
	if strings.TrimSpace(target.Bucket) == "" {
		return errors.New("storage archive bucket is not configured")
	}

	return nil
}

// ResolveTarget resolves the effective bucket, region, prefix, endpoint, and
// snapshot ID for workspace.
func (c Config) ResolveTarget(workspace *workspacesv1alpha1.Workspace) Target {
	storage := ptr.Deref(workspace.Spec.Storage, workspacesv1alpha1.PersistentStorageSpec{})
	spec := ptr.Deref(storage.Archive, workspacesv1alpha1.StorageArchiveSpec{})
	s3 := ptr.Deref(spec.S3, workspacesv1alpha1.S3ArchiveTarget{})
	prefix := strings.Trim(spec.Prefix, "/")
	if prefix == "" {
		prefix = fmt.Sprintf("%s/%s/%s", cmp.Or(c.ClusterName, "default"), workspace.Namespace, workspace.Name)
	}

	return Target{
		Bucket:     cmp.Or(s3.Bucket, c.DefaultBucket),
		Region:     cmp.Or(s3.Region, c.DefaultRegion),
		Prefix:     prefix,
		Endpoint:   c.Endpoint,
		DisableTLS: c.DisableTLS,
		SnapshotID: ptr.Deref(workspace.Status.StorageArchive, workspacesv1alpha1.WorkspaceStorageArchiveStatus{}).SnapshotID,
	}
}

// DeriveRepoPassword derives a per-Workspace Kopia repository password via
// HMAC-SHA256 using RepoPasswordSecret.
func (c Config) DeriveRepoPassword(workspace *workspacesv1alpha1.Workspace) (string, error) {
	if strings.TrimSpace(c.RepoPasswordSecret) == "" {
		return "", errors.New("storage archive repository password secret (RC_ARCHIVE_REPO_PASSWORD_SECRET) is not configured")
	}

	mac := hmac.New(sha256.New, []byte(c.RepoPasswordSecret))
	_, _ = mac.Write([]byte(workspace.Namespace + "/" + workspace.Name + "/" + string(workspace.UID)))

	return hex.EncodeToString(mac.Sum(nil)), nil
}

// AfterSuspended returns the effective warm-suspend delay before archiving.
func (c Config) AfterSuspended(spec *workspacesv1alpha1.StorageArchiveSpec) time.Duration {
	if spec != nil && spec.AfterSuspended != nil {
		return spec.AfterSuspended.Duration
	}

	if c.DefaultAfterSuspendedSet || c.DefaultAfterSuspended > 0 {
		return c.DefaultAfterSuspended
	}

	return defaultAfterSuspended
}

// UseVolumeSnapshot reports whether workspace should archive via CSI
// VolumeSnapshots rather than S3 push Jobs.
func (c Config) UseVolumeSnapshot(workspace *workspacesv1alpha1.Workspace) bool {
	if workspace != nil &&
		workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot != nil {
		return true
	}

	return c.Format == FormatVolumeSnapshot
}

// ResolveVolumeSnapshotClass returns the effective VolumeSnapshotClassName for
// workspace, or empty string to use the cluster default class.
func (c Config) ResolveVolumeSnapshotClass(workspace *workspacesv1alpha1.Workspace) string {
	if workspace != nil &&
		workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot.SnapshotClassName != "" {
		return workspace.Spec.Storage.Archive.VolumeSnapshot.SnapshotClassName
	}

	return c.VolumeSnapshotClassName
}

// ResolveVolumeSnapshotKeepLatest returns how many ready VolumeSnapshots to
// retain per Workspace after archiving completes.
func (c Config) ResolveVolumeSnapshotKeepLatest(workspace *workspacesv1alpha1.Workspace) int {
	if workspace != nil &&
		workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot.KeepLatest != nil &&
		*workspace.Spec.Storage.Archive.VolumeSnapshot.KeepLatest > 0 {
		return int(*workspace.Spec.Storage.Archive.VolumeSnapshot.KeepLatest)
	}

	if c.VolumeSnapshotKeepLatest > 0 {
		return c.VolumeSnapshotKeepLatest
	}

	return DefaultVolumeSnapshotKeepLatest
}

// ResolveVolumeSnapshotRestoreStorageClass returns the optional StorageClass
// override applied only when provisioning a Home PVC from a VolumeSnapshot.
func (c Config) ResolveVolumeSnapshotRestoreStorageClass(workspace *workspacesv1alpha1.Workspace) string {
	if workspace != nil &&
		workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot.RestoreStorageClassName != "" {
		return workspace.Spec.Storage.Archive.VolumeSnapshot.RestoreStorageClassName
	}

	return c.VolumeSnapshotRestoreStorageClass
}

// ResolveVolumeSnapshotFallbackStorageClass returns the fallback StorageClass
// used if restoring a PVC from a VolumeSnapshot fails provisioning.
func (c Config) ResolveVolumeSnapshotFallbackStorageClass(workspace *workspacesv1alpha1.Workspace) string {
	if workspace != nil &&
		workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot != nil &&
		workspace.Spec.Storage.Archive.VolumeSnapshot.FallbackStorageClassName != "" {
		return workspace.Spec.Storage.Archive.VolumeSnapshot.FallbackStorageClassName
	}

	return c.VolumeSnapshotFallbackStorageClass
}

// SessionDurationOrDefault returns the configured STS session duration or the
// default archive session duration.
func (c Config) SessionDurationOrDefault() time.Duration {
	if c.SessionDuration > 0 {
		return c.SessionDuration
	}

	return pkgaws.DefaultArchiveSessionDuration
}

// KopiaImageOrDefault returns the configured Kopia image or the built-in default.
func (c Config) KopiaImageOrDefault() string {
	return cmp.Or(c.KopiaImage, DefaultKopiaImage)
}

// BlockArchiveImageOrDefault returns the configured ext4-block archive image or
// the built-in default.
func (c Config) BlockArchiveImageOrDefault() string {
	if c.BlockArchiveImage != "" {
		return c.BlockArchiveImage
	}

	return version.DefaultBlockArchiveImage()
}

// HoldImageOrDefault returns the configured warm-suspend hold image or the
// built-in default.
func (c Config) HoldImageOrDefault() string {
	return cmp.Or(c.HoldImage, defaultHoldImage)
}

// UseRestoreJob reports whether cluster config selects standalone restore Jobs.
func (c Config) UseRestoreJob() bool {
	return c.RestoreMode == managerconfig.ArchiveRestoreModeJob
}

// UseExt4BlockPush reports whether a push Job should use ext4-block streaming.
//
// NOTICE: Block-level persistence ("ext4-block") follows the architecture used
// by E2B, Sandbox0, and Fly Sprites: streaming only allocated ext4 blocks via
// partclone.ext4 + multi-core zstd makes archive/restore O(allocated ext4
// blocks) instead of O(inode count), eliminating the 100k-1M small-file
// restore cliff (e.g. node_modules) without needing a mount-home sidecar.
func (c Config) UseExt4BlockPush(homeBlockVolume bool) bool {
	return homeBlockVolume && c.Format == FormatExt4Block
}

func (c Config) restoreParallel() int {
	if c.RestoreParallel > 0 {
		return c.RestoreParallel
	}

	return defaultRestoreParallel
}

func (c Config) kopiaContentCacheMB() int {
	if c.KopiaContentCacheMB > 0 {
		return c.KopiaContentCacheMB
	}

	return defaultKopiaContentCache
}

func (c Config) kopiaMetadataCacheMB() int {
	if c.KopiaMetadataCacheMB > 0 {
		return c.KopiaMetadataCacheMB
	}

	return defaultKopiaMetadataCache
}

func (c Config) kopiaTmpfsSize() resource.Quantity {
	if c.KopiaTmpfsSize != nil && c.KopiaTmpfsSize.Sign() > 0 {
		return c.KopiaTmpfsSize.DeepCopy()
	}

	return resource.MustParse(DefaultKopiaTmpfsSize)
}

// IsExt4BlockSnapshot reports whether snapshotID identifies an ext4-block snapshot.
func IsExt4BlockSnapshot(snapshotID string) bool {
	return strings.HasPrefix(snapshotID, Ext4BlockSnapshotPrefix)
}

// IsVolumeSnapshot reports whether snapshotID identifies a CSI VolumeSnapshot.
func IsVolumeSnapshot(snapshotID string) bool {
	return strings.HasPrefix(snapshotID, VolumeSnapshotPrefix)
}

// VolumeSnapshotNameFromID extracts the Kubernetes VolumeSnapshot name from
// snapshotID when it carries VolumeSnapshotPrefix.
func VolumeSnapshotNameFromID(snapshotID string) (string, bool) {
	name, ok := strings.CutPrefix(snapshotID, VolumeSnapshotPrefix)
	if !ok || strings.TrimSpace(name) == "" {
		return "", false
	}

	return name, true
}

// UseExt4BlockRestore reports whether restoring snapshotID onto homeBlockVolume
// should use the ext4-block restore Job.
func UseExt4BlockRestore(snapshotID string, homeBlockVolume bool) bool {
	return homeBlockVolume && IsExt4BlockSnapshot(snapshotID)
}

// IsValidSnapshotID restricts persisted SnapshotID values to safe Kopia,
// ext4-block, or VolumeSnapshot identifiers so unexpected container termination
// output (which could include secret-derived text) is never echoed into
// Workspace.Status.
func IsValidSnapshotID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}

	body := strings.TrimPrefix(id, Ext4BlockSnapshotPrefix)
	body = strings.TrimPrefix(body, VolumeSnapshotPrefix)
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

// Enabled reports whether storage archiving is enabled on workspace.
func Enabled(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Spec.Storage != nil &&
		workspace.Spec.Storage.Archive != nil &&
		workspace.Spec.Storage.Archive.Enabled
}

// IsArchived reports whether workspace's home volume is currently archived.
func IsArchived(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchived
}

// IsArchiving reports whether workspace's home volume is currently archiving.
func IsArchiving(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateArchiving
}

// IsRestoring reports whether workspace's home volume is currently restoring.
func IsRestoring(workspace *workspacesv1alpha1.Workspace) bool {
	return workspace.Status.StorageArchive != nil &&
		workspace.Status.StorageArchive.State == workspacesv1alpha1.WorkspaceStorageArchiveStateRestoring
}

// IsBlockPushJob reports whether job runs the ext4-block push container.
func IsBlockPushJob(job *batchv1.Job) bool {
	if job == nil {
		return false
	}

	for i := range job.Spec.Template.Spec.Containers {
		if job.Spec.Template.Spec.Containers[i].Name == BlockPushContainerName {
			return true
		}
	}

	return false
}

// IsNodePinnedHoldPod reports whether pod is a warm-suspend hold Pod pinned
// directly to a node via HoldNodeAnnotation without mounting homeClaimName.
func IsNodePinnedHoldPod(pod *corev1.Pod, homeClaimName string) bool {
	if pod == nil || strings.TrimSpace(pod.Annotations[HoldNodeAnnotation]) == "" {
		return false
	}
	if homeClaimName != "" {
		for _, vol := range pod.Spec.Volumes {
			if vol.PersistentVolumeClaim != nil && vol.PersistentVolumeClaim.ClaimName == homeClaimName {
				return false
			}
		}
	}

	return true
}

// HoldPodName returns the warm-suspend hold Pod name for workspace.
func HoldPodName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, HoldPodSuffix)
}

// PushJobName returns the archive push Job name for workspace.
func PushJobName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, PushJobSuffix)
}

// RestoreJobName returns the archive restore Job name for workspace.
func RestoreJobName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, RestoreJobSuffix)
}

// CredsSecretName returns the scoped archive credentials Secret name for workspace.
func CredsSecretName(workspace *workspacesv1alpha1.Workspace) string {
	return k8sutils.FormatDNS1123LabelWithHash(workspace.Name, CredsSecretSuffix)
}

// PodHasRestoreInitContainer reports whether pod includes the Kopia restore initContainer.
func PodHasRestoreInitContainer(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	for i := range pod.Spec.InitContainers {
		if pod.Spec.InitContainers[i].Name == RestoreInitName {
			return true
		}
	}

	return false
}

// RestoreInitSucceeded reports whether pod's Kopia restore initContainer exited 0.
func RestoreInitSucceeded(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}

	for i := range pod.Status.InitContainerStatuses {
		status := &pod.Status.InitContainerStatuses[i]
		if status.Name == RestoreInitName {
			return status.State.Terminated != nil && status.State.Terminated.ExitCode == 0
		}
	}

	return false
}

// ApplyToSecret encodes credentials, an optional Kopia repository password,
// and the STS expiry annotation onto secret, clearing any stale StringData or
// expiry annotation when static credentials are used. When SessionToken is
// non-empty and Expiration is zero, fallbackExpiry is recorded as the expiry
// timestamp. It returns the effective UTC expiry timestamp (or zero when no
// session token is present).
func (c Credentials) ApplyToSecret(secret *corev1.Secret, repoPassword string, fallbackExpiry time.Time) time.Time {
	data := map[string][]byte{
		SecretKeyAccessKey: []byte(c.AccessKeyID),
		SecretKeySecretKey: []byte(c.SecretAccessKey),
	}
	if repoPassword != "" {
		data[SecretKeyRepoPassword] = []byte(repoPassword)
	}

	var expiresAt time.Time
	if c.SessionToken != "" {
		data[SecretKeySessionToken] = []byte(c.SessionToken)

		expiresAt = c.Expiration.UTC()
		if expiresAt.IsZero() && !fallbackExpiry.IsZero() {
			expiresAt = fallbackExpiry.UTC()
		}
	}

	if secret == nil {
		return expiresAt
	}

	if secret.Type == "" {
		secret.Type = corev1.SecretTypeOpaque
	}

	secret.Data = data
	secret.StringData = nil

	if expiresAt.IsZero() {
		delete(secret.Annotations, CredsExpiresAtAnnotation)
		return expiresAt
	}

	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}

	secret.Annotations[CredsExpiresAtAnnotation] = expiresAt.Format(time.RFC3339)

	return expiresAt
}

// CredsExpiresAt parses the STS expiry timestamp annotation from secret.
func CredsExpiresAt(secret *corev1.Secret) (time.Time, bool) {
	if secret == nil || secret.Annotations == nil {
		return time.Time{}, false
	}

	raw := strings.TrimSpace(secret.Annotations[CredsExpiresAtAnnotation])
	if raw == "" {
		return time.Time{}, false
	}

	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, false
	}

	return parsed.UTC(), true
}

// SecretHasSessionToken reports whether secret stores an STS session token.
func SecretHasSessionToken(secret *corev1.Secret) bool {
	if secret == nil {
		return false
	}

	return len(secret.Data[SecretKeySessionToken]) > 0 || secret.StringData[SecretKeySessionToken] != ""
}

// JobSucceeded reports whether job completed successfully.
func JobSucceeded(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobComplete && cond.Status == corev1.ConditionTrue {
			return true
		}
	}

	return job.Status.Succeeded > 0
}

// JobFailed reports whether job has failed.
func JobFailed(job *batchv1.Job) bool {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
			return true
		}
	}

	return false
}
