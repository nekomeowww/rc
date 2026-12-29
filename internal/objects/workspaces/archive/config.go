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

package archive

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

const (
	// FormatKopia selects file-level Kopia snapshots.
	FormatKopia = managerconfig.ArchiveFormatKopia
	// FormatExt4Block selects partclone.ext4 + zstd block-level snapshots.
	FormatExt4Block = managerconfig.ArchiveFormatExt4Block
	// FormatVolumeSnapshot selects CSI VolumeSnapshot archiving and lazy restores.
	FormatVolumeSnapshot = managerconfig.ArchiveFormatVolumeSnapshot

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

	// Source: https://github.com/kubernetes-sigs/karpenter/blob/v1.0.0/pkg/apis/v1/labels.go#L47
	// KarpenterDoNotDisruptKey protects archive Pods and Jobs from Karpenter eviction.
	KarpenterDoNotDisruptKey = "karpenter.sh/do-not-disrupt"
	// Source: https://github.com/kubernetes-sigs/karpenter/blob/v1.0.0/pkg/apis/v1/taints.go#L28
	// KarpenterDisruptedKey is the taint Karpenter applies to nodes marked for disruption.
	KarpenterDisruptedKey = "karpenter.sh/disrupted"

	// DefaultKopiaImage is the built-in Kopia container image.
	DefaultKopiaImage = "kopia/kopia:0.22.3"
	// DefaultKopiaTmpfsSize is the default tmpfs size limit for Kopia cache/config.
	// Sized above content+metadata caches so parallel restores do not thrash S3 GetObject.
	DefaultKopiaTmpfsSize = "2Gi"
	// KopiaTmpVolumeName is the volume name for the Kopia tmpfs EmptyDir.
	KopiaTmpVolumeName = "kopia-tmp"
	// KopiaTmpMountPath is the mount path for the Kopia tmpfs EmptyDir.
	KopiaTmpMountPath = "/tmp/kopia"
	// JobActiveDeadlineSeconds is the default activeDeadlineSeconds on archive Jobs.
	JobActiveDeadlineSeconds = int64(1800)

	kopiaPushContainerName = "kopia-archive"

	defaultAfterSuspended     = time.Hour
	defaultHoldImage          = "registry.k8s.io/pause:3.10"
	defaultKopiaCPURequest    = "100m"
	defaultKopiaMemoryRequest = "256Mi"
	defaultKopiaCPULimit      = "2"
	defaultKopiaMemoryLimit   = "2Gi"
	defaultRestoreParallel    = 8
	defaultKopiaContentCache  = 512
	defaultKopiaMetadataCache = 256

	archiveShell      = "/bin/sh"
	archiveTrueString = "true"
)

var (
	defaultKopiaCPURequestQty    = resource.MustParse(defaultKopiaCPURequest)
	defaultKopiaMemoryRequestQty = resource.MustParse(defaultKopiaMemoryRequest)
	defaultKopiaCPULimitQty      = resource.MustParse(defaultKopiaCPULimit)
	defaultKopiaMemoryLimitQty   = resource.MustParse(defaultKopiaMemoryLimit)
	defaultKopiaTmpfsSizeQty     = resource.MustParse(DefaultKopiaTmpfsSize)

	defaultHoldCPURequestQty    = resource.MustParse("1m")
	defaultHoldMemoryRequestQty = resource.MustParse("4Mi")
	defaultHoldCPULimitQty      = resource.MustParse("10m")
	defaultHoldMemoryLimitQty   = resource.MustParse("16Mi")
)

// AuthMode identifies which credential source a storage archive client uses.
type AuthMode string

const (
	// AuthModeRole indicates AWS STS AssumeRole credentials.
	AuthModeRole AuthMode = "role"
	// AuthModeStatic indicates static S3 access/secret key credentials.
	AuthModeStatic AuthMode = "static"
)

// AuthConfig holds the validated credential source and transport settings
// resolved from Config for constructing an archive Client.
type AuthConfig struct {
	Mode            AuthMode
	Region          string
	Endpoint        string
	EndpointURL     string
	DisableTLS      bool
	AccessRoleARN   string
	SessionDuration time.Duration
	AccessKeyID     string
	SecretAccessKey string
}

// Config holds cluster-level defaults for Workspace home-volume archiving.
type Config struct {
	ClusterName              string
	DefaultBucket            string
	DefaultRegion            string
	Endpoint                 string
	DisableTLS               bool
	AccessRoleARN            string
	StaticAccessKeyID        string
	StaticSecretAccessKey    string
	KopiaImage               string
	BlockArchiveImage        string
	HoldImage                string
	Format                   string
	RepoPasswordSecret       string
	DefaultAfterSuspended    time.Duration
	DefaultAfterSuspendedSet bool
	VolumeSnapshot           VolumeSnapshotConfig
	KopiaCPURequest          *resource.Quantity
	KopiaMemoryRequest       *resource.Quantity
	KopiaCPULimit            *resource.Quantity
	KopiaMemoryLimit         *resource.Quantity
	KopiaResources           *corev1.ResourceRequirements
	KopiaContentCacheMB      int
	KopiaMetadataCacheMB     int
	KopiaTmpfsSize           *resource.Quantity
	KopiaExtraArgs           []string
	KopiaExtraEnvs           []corev1.EnvVar
	RestoreParallel          int
	RestoreMode              string
	SessionDuration          time.Duration
}

// VolumeSnapshotConfig holds cluster-level defaults for CSI VolumeSnapshot
// home-volume archiving.
type VolumeSnapshotConfig struct {
	SnapshotClassName        string
	KeepLatest               int
	RestoreStorageClassName  string
	FallbackStorageClassName string
}

// VolumeSnapshotPolicy holds the resolved CSI VolumeSnapshot settings for a
// single Workspace after merging cluster defaults and per-Workspace overrides.
type VolumeSnapshotPolicy struct {
	Enabled                  bool
	SnapshotClassName        string
	KeepLatest               int
	RestoreStorageClassName  string
	FallbackStorageClassName string
}

// LoadConfigFromEnv parses RC_ARCHIVE_* environment variables and fails fast if
// any duration, quantity, integer, format, or restore-mode value is malformed.
func LoadConfigFromEnv() (*Config, error) {
	cfg := &Config{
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

	err := loadDurationEnvFields(cfg)
	if err != nil {
		return nil, err
	}

	err = loadQuantityEnvFields(cfg)
	if err != nil {
		return nil, err
	}

	err = loadPositiveIntEnvFields(cfg)
	if err != nil {
		return nil, err
	}

	err = loadEnumEnvFields(cfg)
	if err != nil {
		return nil, err
	}

	return cfg, nil
}

func loadDurationEnvFields(cfg *Config) error {
	if raw := os.Getenv("RC_ARCHIVE_AFTER_SUSPENDED"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			return fmt.Errorf("parse RC_ARCHIVE_AFTER_SUSPENDED %q: must be a non-negative duration", raw)
		}

		cfg.DefaultAfterSuspended = d
		cfg.DefaultAfterSuspendedSet = true
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_SESSION_DURATION")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("parse RC_ARCHIVE_SESSION_DURATION %q: %w", raw, err)
		}

		err = managerconfig.ValidateArchiveSessionDuration(d)
		if err != nil {
			return fmt.Errorf("parse RC_ARCHIVE_SESSION_DURATION %q: %w", raw, err)
		}

		cfg.SessionDuration = d
	}

	return nil
}

func loadQuantityEnvFields(cfg *Config) error {
	fields := []struct {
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

	for _, field := range fields {
		raw := strings.TrimSpace(os.Getenv(field.env))
		if raw == "" {
			continue
		}

		qty, err := resource.ParseQuantity(raw)
		if err != nil || qty.Sign() <= 0 {
			return fmt.Errorf("parse %s %q: must be a positive Kubernetes quantity", field.env, raw)
		}

		*field.dest = &qty
	}

	return nil
}

func loadPositiveIntEnvFields(cfg *Config) error {
	fields := []struct {
		env  string
		dest *int
	}{
		{
			env:  "RC_ARCHIVE_RESTORE_PARALLEL",
			dest: &cfg.RestoreParallel,
		},
		{
			env:  "RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB",
			dest: &cfg.KopiaContentCacheMB,
		},
		{
			env:  "RC_ARCHIVE_KOPIA_METADATA_CACHE_MB",
			dest: &cfg.KopiaMetadataCacheMB,
		},
	}

	for _, field := range fields {
		raw := strings.TrimSpace(os.Getenv(field.env))
		if raw == "" {
			continue
		}

		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return fmt.Errorf("parse %s %q: must be a positive integer", field.env, raw)
		}

		*field.dest = n
	}

	return nil
}

func loadEnumEnvFields(cfg *Config) error {
	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_RESTORE_MODE")); raw != "" {
		err := managerconfig.ValidateArchiveRestoreMode(raw)
		if err != nil {
			return fmt.Errorf("parse RC_ARCHIVE_RESTORE_MODE %q: %w", raw, err)
		}

		cfg.RestoreMode = raw
	}

	if raw := strings.TrimSpace(os.Getenv("RC_ARCHIVE_FORMAT")); raw != "" {
		err := managerconfig.ValidateArchiveFormat(raw)
		if err != nil {
			return fmt.Errorf("parse RC_ARCHIVE_FORMAT %q: %w", raw, err)
		}

		cfg.Format = raw
	}

	return nil
}

func cloneQuantity(q *resource.Quantity) *resource.Quantity {
	if q == nil {
		return nil
	}

	cp := q.DeepCopy()

	return &cp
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

		ClusterName:              cfg.ClusterName,
		DefaultBucket:            cfg.Bucket,
		DefaultRegion:            cfg.Region,
		Endpoint:                 cfg.Endpoint,
		DisableTLS:               ptr.Deref(cfg.DisableTLS, false),
		AccessRoleARN:            cfg.AccessRoleARN,
		DefaultAfterSuspended:    ptr.Deref(cfg.AfterSuspended, metav1.Duration{}).Duration,
		DefaultAfterSuspendedSet: cfg.AfterSuspended != nil,
		SessionDuration:          ptr.Deref(cfg.SessionDuration, metav1.Duration{}).Duration,
		BlockArchiveImage:        cfg.BlockArchiveImage,
		HoldImage:                cfg.HoldImage,
		Format:                   cfg.Format,
		RestoreParallel:          ptr.Deref(cfg.RestoreParallel, 0),
		RestoreMode:              cfg.RestoreMode,
		VolumeSnapshot: VolumeSnapshotConfig{
			SnapshotClassName:        volSnap.SnapshotClassName,
			KeepLatest:               ptr.Deref(volSnap.KeepLatest, 0),
			RestoreStorageClassName:  volSnap.RestoreStorageClassName,
			FallbackStorageClassName: volSnap.FallbackStorageClassName,
		},

		KopiaImage:           cfg.ResolveKopiaImage(),
		KopiaResources:       kopia.Resources.DeepCopy(),
		KopiaContentCacheMB:  ptr.Deref(kopia.ContentCacheMB, 0),
		KopiaMetadataCacheMB: ptr.Deref(kopia.MetadataCacheMB, 0),
		KopiaTmpfsSize:       cloneQuantity(kopia.TmpfsSize),
	}

	if cfg.KopiaResources != nil {
		out.KopiaCPURequest = cloneQuantity(cfg.KopiaResources.CPURequest)
		out.KopiaMemoryRequest = cloneQuantity(cfg.KopiaResources.MemoryRequest)
		out.KopiaCPULimit = cloneQuantity(cfg.KopiaResources.CPULimit)
		out.KopiaMemoryLimit = cloneQuantity(cfg.KopiaResources.MemoryLimit)
	}

	if len(kopia.ExtraArgs) > 0 {
		out.KopiaExtraArgs = slices.Clone(kopia.ExtraArgs)
	}

	if len(kopia.ExtraEnvs) > 0 {
		out.KopiaExtraEnvs = k8sutils.DeepCopySlice(kopia.ExtraEnvs)
	}

	return out
}

// ResolveAuth validates the S3/STS credential source configured on c and
// returns the resolved AuthConfig, or (nil, nil) when no credential source is
// configured. It rejects partial static credentials and mutually exclusive
// role + static configurations.
func (c Config) ResolveAuth() (*AuthConfig, error) {
	hasRole := c.AccessRoleARN != ""
	hasAccessKey := c.StaticAccessKeyID != ""
	hasSecretKey := c.StaticSecretAccessKey != ""

	if hasAccessKey != hasSecretKey {
		return nil, errors.New("configure both static S3 access key ID and static secret access key together")
	}

	hasStatic := hasAccessKey && hasSecretKey
	if hasRole && hasStatic {
		return nil, errors.New("configure either access role ARN or static S3 credentials, not both")
	}

	if !hasRole && !hasStatic {
		return nil, nil
	}

	auth := &AuthConfig{
		Region:   c.DefaultRegion,
		Endpoint: c.Endpoint,
		EndpointURL: Target{
			Endpoint:   c.Endpoint,
			DisableTLS: c.DisableTLS,
		}.EndpointURL(),
		DisableTLS: c.DisableTLS,
	}

	if hasRole {
		auth.Mode = AuthModeRole
		auth.AccessRoleARN = c.AccessRoleARN
		auth.SessionDuration = c.SessionDuration
	} else {
		auth.Mode = AuthModeStatic
		auth.AccessKeyID = c.StaticAccessKeyID
		auth.SecretAccessKey = c.StaticSecretAccessKey
	}

	return auth, nil
}

// ResolveAfterSuspended returns the effective warm-suspend delay before archiving.
func (c Config) ResolveAfterSuspended(spec *workspacesv1alpha1.StorageArchiveSpec) time.Duration {
	if spec != nil && spec.AfterSuspended != nil {
		return spec.AfterSuspended.Duration
	}

	if c.DefaultAfterSuspendedSet || c.DefaultAfterSuspended > 0 {
		return c.DefaultAfterSuspended
	}

	return defaultAfterSuspended
}

// ResolveVolumeSnapshot resolves the effective CSI VolumeSnapshot archiving
// policy for workspace by merging cluster defaults with per-Workspace overrides.
// Explicit spec.storage.archive.volumeSnapshot opts in; explicit spec.storage.archive.s3
// without volumeSnapshot keeps S3 archiving even when cluster format is volume-snapshot.
func (c Config) ResolveVolumeSnapshot(workspace *workspacesv1alpha1.Workspace) VolumeSnapshotPolicy {
	archiveSpec := workspaceArchiveSpec(workspace)
	override := (*workspacesv1alpha1.VolumeSnapshotArchiveTarget)(nil)

	if archiveSpec != nil {
		override = archiveSpec.VolumeSnapshot
	}

	enabled := override != nil || (c.Format == FormatVolumeSnapshot && (archiveSpec == nil || archiveSpec.S3 == nil))

	policy := VolumeSnapshotPolicy{
		Enabled:                  enabled,
		SnapshotClassName:        c.VolumeSnapshot.SnapshotClassName,
		KeepLatest:               c.VolumeSnapshot.KeepLatest,
		RestoreStorageClassName:  c.VolumeSnapshot.RestoreStorageClassName,
		FallbackStorageClassName: c.VolumeSnapshot.FallbackStorageClassName,
	}

	if override != nil {
		if override.KeepLatest != nil && *override.KeepLatest > 0 {
			policy.KeepLatest = int(*override.KeepLatest)
		}

		policy.SnapshotClassName = cmp.Or(override.SnapshotClassName, policy.SnapshotClassName)
		policy.RestoreStorageClassName = cmp.Or(override.RestoreStorageClassName, policy.RestoreStorageClassName)
		policy.FallbackStorageClassName = cmp.Or(override.FallbackStorageClassName, policy.FallbackStorageClassName)
	}

	if policy.KeepLatest <= 0 {
		policy.KeepLatest = DefaultVolumeSnapshotKeepLatest
	}

	return policy
}

// UseVolumeSnapshot reports whether workspace should archive via CSI
// VolumeSnapshots rather than S3 push Jobs.
func (c Config) UseVolumeSnapshot(workspace *workspacesv1alpha1.Workspace) bool {
	return c.ResolveVolumeSnapshot(workspace).Enabled
}

// SessionDurationOrDefault returns the configured STS session duration or the
// default archive session duration.
func (c Config) SessionDurationOrDefault() time.Duration {
	if c.SessionDuration > 0 {
		return c.SessionDuration
	}

	return managerconfig.DefaultArchiveSessionDuration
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

	return defaultKopiaTmpfsSizeQty.DeepCopy()
}

func workspaceArchiveSpec(workspace *workspacesv1alpha1.Workspace) *workspacesv1alpha1.StorageArchiveSpec {
	if workspace == nil || workspace.Spec.Storage == nil {
		return nil
	}

	return workspace.Spec.Storage.Archive
}
