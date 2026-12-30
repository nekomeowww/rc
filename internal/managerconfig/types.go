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

package managerconfig

//go:generate go run generate.go

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/internal/version"
)

const (
	// DefaultGPUResource is the default GPU count extended resource name.
	DefaultGPUResource = "nvidia.com/gpu"
	// DefaultGPUMemoryResource is the default GPU memory extended resource name.
	DefaultGPUMemoryResource = "nvidia.com/gpumem"
	// DefaultGPUCoresResource is the default GPU cores extended resource name.
	DefaultGPUCoresResource = "nvidia.com/gpucores"
	// APIVersionV1Alpha1 is the supported ManagerConfig schema version.
	APIVersionV1Alpha1 = "config.rc.ayaka.io/v1alpha1"

	// DefaultConfigMapName is the default ConfigMap name watched by rc-manager.
	DefaultConfigMapName = "rc-manager-config"
	// DefaultConfigMapKey is the default data key inside the ConfigMap.
	DefaultConfigMapKey = "config.yaml"

	// DefaultWorkspaceStartTimeout is the minimum idle grace period before a
	// starting Workspace becomes Ready.
	DefaultWorkspaceStartTimeout = time.Hour
	// DefaultTemporaryWorkspaceStartTimeout bounds how long a temporary
	// Workspace may remain without executions before cleanup.
	DefaultTemporaryWorkspaceStartTimeout = 15 * time.Minute
	// DefaultTemporaryWorkspaceCleanupDelay is the post-completion grace period
	// before a temporary Workspace is deleted.
	DefaultTemporaryWorkspaceCleanupDelay = 5 * time.Minute

	// DefaultArchiveSessionDuration is the default AWS STS AssumeRole session
	// lifetime for scoped archive/restore credentials.
	DefaultArchiveSessionDuration = time.Hour
	// MinArchiveSessionDuration and MaxArchiveSessionDuration match AWS STS
	// AssumeRole DurationSeconds limits (900s to 43200s).
	MinArchiveSessionDuration = 15 * time.Minute
	MaxArchiveSessionDuration = 12 * time.Hour

	// ArchiveRestoreModePod injects restore-home as an initContainer on the
	// waking Workspace runtime Pod (default).
	ArchiveRestoreModePod = "pod"
	// ArchiveRestoreModeJob runs restore-home in a standalone native runc
	// batch/v1 Job before creating the Workspace runtime Pod.
	ArchiveRestoreModeJob = "job"

	// ArchiveFormatKopia uses file-level incremental Kopia snapshots (default).
	ArchiveFormatKopia = "kopia"
	// ArchiveFormatExt4Block streams allocated ext4 blocks via partclone.ext4 + zstd
	// directly from/to raw Block PVCs, achieving O(allocated blocks) restore time
	// independent of inode count.
	ArchiveFormatExt4Block = "ext4-block"
	// ArchiveFormatVolumeSnapshot archives suspended home volumes via CSI
	// VolumeSnapshots (such as AWS EBS incremental snapshots) and restores via
	// PVC DataSource lazy-loading without S3 transfer Jobs or hold Pods.
	ArchiveFormatVolumeSnapshot = "volume-snapshot"

	// DefaultDockerDinDImage is the default Docker-in-Docker sidecar image.
	DefaultDockerDinDImage = "docker:28-dind"
	// DefaultDockerStorageSize is the default ephemeral Docker volume size.
	DefaultDockerStorageSize = "20Gi"
	// DockerStorageVolumeModeFilesystem mounts Docker storage as a filesystem.
	DockerStorageVolumeModeFilesystem = "filesystem"
	// DockerStorageVolumeModeBlock attaches Docker storage as a raw block device.
	DockerStorageVolumeModeBlock = "block"
)

// ManagerConfig is the structured cluster-level configuration for rc-controller-manager.
// Secret credentials are intentionally excluded and always sourced from Secret env vars.
type ManagerConfig struct {
	APIVersion     string               `json:"apiVersion,omitempty"`
	Runtime        RuntimeConfig        `json:"runtime,omitempty"`
	Lifecycle      LifecycleConfig      `json:"lifecycle,omitempty"`
	Docker         DockerConfig         `json:"docker,omitempty"`
	Needy          NeedyConfig          `json:"needy,omitempty"`
	StorageArchive StorageArchiveConfig `json:"storageArchive,omitempty"`
	GPU            GPUConfig            `json:"gpu,omitempty"`
	DataPlane      DataPlaneConfig      `json:"dataPlane,omitempty"`
	Defaults       DefaultsConfig       `json:"defaults,omitempty"`
	Rollouts       RolloutsConfig       `cfval:"resolve=resolveRollouts" json:"rollouts,omitempty"`
}

// RuntimeConfig configures default images and host runtime directories.
type RuntimeConfig struct {
	RunnerImage         string `json:"runnerImage,omitempty"`
	WindowsRunnerImage  string `json:"windowsRunnerImage,omitempty"`
	DarwinRunnerImage   string `json:"darwinRunnerImage,omitempty"`
	DarwinWorkspaceRoot string `json:"darwinWorkspaceRoot,omitempty"`
	LXCFSDir            string `json:"lxcfsDir,omitempty"`
	RCKubeImage         string `json:"rcKubeImage,omitempty"`
	EnvToolsImage       string `json:"envToolsImage,omitempty"`
	PodLevelResources   *bool  `json:"podLevelResources,omitempty"`
	// HotMounts adds the hot-mount bus of the rc-node CSI driver to Linux
	// Workspace Pods whose runtime supports hot mounts (ADR 0018). Unset
	// means off: kubelet cannot start a Pod with the bus on a node where
	// rc-node does not run.
	HotMounts *bool `json:"hotMounts,omitempty"`
}

// LifecycleConfig configures automatic Workspace retention deadlines.
type LifecycleConfig struct {
	WorkspaceStartTimeout          *metav1.Duration `cfval:"atomic" json:"workspaceStartTimeout,omitempty"`
	TemporaryWorkspaceStartTimeout *metav1.Duration `cfval:"atomic" json:"temporaryWorkspaceStartTimeout,omitempty"`
	TemporaryWorkspaceCleanupDelay *metav1.Duration `cfval:"atomic" json:"temporaryWorkspaceCleanupDelay,omitempty"`
}

// DockerConfig configures cluster-level Docker-in-Docker sidecar behavior.
type DockerConfig struct {
	RuntimeClass              string             `json:"runtimeClass,omitempty"`
	AllowUnsafeDefaultRuntime *bool              `json:"allowUnsafeDefaultRuntime,omitempty"`
	DinDImage                 string             `json:"dindImage,omitempty"`
	StorageClass              string             `json:"storageClass,omitempty"`
	StorageVolumeMode         string             `json:"storageVolumeMode,omitempty"`
	DefaultStorage            *resource.Quantity `cfval:"atomic"                             json:"defaultStorage,omitempty"`
	RegistryMirror            string             `json:"registryMirror,omitempty"`
	Lazy                      *bool              `json:"lazy,omitempty"`
}

func (c DockerConfig) allowsDefaultEnabled() bool {
	return c.RuntimeClass != "" || (c.AllowUnsafeDefaultRuntime != nil && *c.AllowUnsafeDefaultRuntime)
}

// NeedyConfig configures Needy executor Workspaces and Actors.
type NeedyConfig struct {
	KVMGroup            *int64              `json:"kvmGroup,omitempty"`
	ControllerNamespace string              `json:"controllerNamespace,omitempty"`
	Image               string              `json:"image,omitempty"`
	KVMResource         string              `json:"kvmResource,omitempty"`
	KVMNodeSelector     map[string]string   `cfval:"atomic"                       json:"kvmNodeSelector,omitempty"`
	KVMTolerations      []corev1.Toleration `cfval:"clone=cloneObjects"           json:"kvmTolerations,omitempty"`
	DaemonKVM           *bool               `json:"daemonKvm,omitempty"`
	DaemonStorageClass  string              `json:"daemonStorageClass,omitempty"`
	GatewayBlockCIDRs   []string            `cfval:"atomic"                       json:"gatewayBlockCIDRs,omitempty"` //nolint:tagliatelle // Kubernetes acronym casing
	NetworkPolicies     *bool               `json:"networkPolicies,omitempty"`
}

// StorageArchiveConfig configures non-secret Workspace home-volume archiving
// settings across S3 (Kopia / ext4-block) and CSI VolumeSnapshot backends.
type StorageArchiveConfig struct {
	ClusterName       string                   `json:"clusterName,omitempty"`
	Bucket            string                   `json:"bucket,omitempty"`
	Region            string                   `json:"region,omitempty"`
	Endpoint          string                   `json:"endpoint,omitempty"`
	DisableTLS        *bool                    `json:"disableTLS,omitempty"`
	AccessRoleARN     string                   `json:"accessRoleARN,omitempty"` //nolint:tagliatelle // AWS ARN acronym casing
	AfterSuspended    *metav1.Duration         `cfval:"atomic"                     json:"afterSuspended,omitempty"`
	SessionDuration   *metav1.Duration         `cfval:"atomic"                     json:"sessionDuration,omitempty"`
	Kopia             *KopiaConfig             `json:"kopia,omitempty"`
	KopiaImage        string                   `json:"kopiaImage,omitempty"` // Deprecated: use Kopia.Image.
	BlockArchiveImage string                   `json:"blockArchiveImage,omitempty"`
	HoldImage         string                   `json:"holdImage,omitempty"`
	Format            string                   `json:"format,omitempty"`
	RestoreParallel   *int                     `json:"restoreParallel,omitempty"`
	RestoreMode       string                   `json:"restoreMode,omitempty"`
	VolumeSnapshot    *VolumeSnapshotConfig    `json:"volumeSnapshot,omitempty"`
	KopiaResources    *KopiaResourceQuantities `json:"kopiaResources,omitempty"` // Deprecated: use Kopia.Resources.
}

// VolumeSnapshotConfig configures cluster-level defaults for CSI
// VolumeSnapshot home-volume archiving.
type VolumeSnapshotConfig struct {
	SnapshotClassName        string `json:"snapshotClassName,omitempty"`
	KeepLatest               *int   `json:"keepLatest,omitempty"`
	RestoreStorageClassName  string `json:"restoreStorageClassName,omitempty"`
	FallbackStorageClassName string `json:"fallbackStorageClassName,omitempty"`
}

// KopiaConfig configures Kopia-specific image, resource, cache, tmpfs, and
// extra CLI/environment settings.
type KopiaConfig struct {
	Image           string                       `json:"image,omitempty"`
	Resources       *corev1.ResourceRequirements `cfval:"resolve=resolveResources" json:"resources,omitempty"`
	ContentCacheMB  *int                         `json:"contentCacheMB,omitempty"`  //nolint:tagliatelle // MB unit acronym casing
	MetadataCacheMB *int                         `json:"metadataCacheMB,omitempty"` //nolint:tagliatelle // MB unit acronym casing
	TmpfsSize       *resource.Quantity           `cfval:"atomic"                   json:"tmpfsSize,omitempty"`
	ExtraArgs       []string                     `cfval:"atomic"                   json:"extraArgs,omitempty"`
	ExtraEnvs       []corev1.EnvVar              `cfval:"clone=cloneObjects"       json:"extraEnvs,omitempty"`
}

// KopiaResourceQuantities configures resource requests and limits for Kopia jobs.
//
// Deprecated: use KopiaConfig.Resources (*corev1.ResourceRequirements).
type KopiaResourceQuantities struct {
	CPURequest    *resource.Quantity `cfval:"atomic" json:"cpuRequest,omitempty"`
	MemoryRequest *resource.Quantity `cfval:"atomic" json:"memoryRequest,omitempty"`
	CPULimit      *resource.Quantity `cfval:"atomic" json:"cpuLimit,omitempty"`
	MemoryLimit   *resource.Quantity `cfval:"atomic" json:"memoryLimit,omitempty"`
}

// GPUMode selects how Workspace spec.gpu is translated into Kubernetes Pod specs.
type GPUMode string

const (
	// GPUModeExtended uses Kubernetes extended resource requests/limits (default).
	GPUModeExtended GPUMode = "Extended"
	// GPUModeDRA synthesizes Kubernetes Dynamic Resource Allocation ResourceClaimTemplates.
	GPUModeDRA GPUMode = "DRA"
)

func (m GPUMode) validate(fldPath *field.Path) field.ErrorList {
	if m == "" {
		return nil
	}

	switch m {
	case GPUModeExtended, GPUModeDRA:
		return nil
	default:
		return field.ErrorList{
			field.NotSupported(fldPath, string(m), []string{
				string(GPUModeExtended),
				string(GPUModeDRA),
			}),
		}
	}
}

// DRADriverType describes how the cluster's DRA GPU driver exposes devices.
type DRADriverType string

const (
	// DRADriverTypeHostDevice exposes host GPU device nodes/CDI (e.g. NVIDIA/HAMi DRA).
	DRADriverTypeHostDevice DRADriverType = "HostDevice"
	// DRADriverTypeVFIO binds PCIe GPUs via VFIO for VM-isolated runtimes.
	DRADriverTypeVFIO DRADriverType = "VFIO"
)

func (t DRADriverType) validate(fldPath *field.Path) field.ErrorList {
	if t == "" {
		return nil
	}

	switch t {
	case DRADriverTypeHostDevice, DRADriverTypeVFIO:
		return nil
	default:
		return field.ErrorList{
			field.NotSupported(fldPath, string(t), []string{
				string(DRADriverTypeHostDevice),
				string(DRADriverTypeVFIO),
			}),
		}
	}
}

// GPUDRAConfig configures DRA-backed GPU allocation when gpu.mode is "DRA".
type GPUDRAConfig struct {
	DeviceClassName   string        `json:"deviceClassName,omitempty"`
	DriverType        DRADriverType `json:"driverType,omitempty"`
	MemoryCapacityKey string        `json:"memoryCapacityKey,omitempty"`
	CoresCapacityKey  string        `json:"coresCapacityKey,omitempty"`
}

// GPUConfig configures GPU resource allocation for Workspace spec.gpu.
type GPUConfig struct {
	Mode           GPUMode       `json:"mode,omitempty"`
	Resource       string        `json:"resource,omitempty"`
	MemoryResource string        `json:"memoryResource,omitempty"`
	CoresResource  string        `json:"coresResource,omitempty"`
	DRA            *GPUDRAConfig `json:"dra,omitempty"`
}

func (c GPUConfig) validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	errs = append(errs, c.Mode.validate(fldPath.Child("mode"))...)

	if c.DRA != nil {
		errs = append(errs, c.DRA.DriverType.validate(fldPath.Child("dra", "driverType"))...)
	}

	if c.Mode == GPUModeDRA && (c.DRA == nil || strings.TrimSpace(c.DRA.DeviceClassName) == "") {
		errs = append(errs, field.Required(fldPath.Child("dra", "deviceClassName"), "must be set when gpu.mode is DRA"))
	}

	return errs
}

// DataPlaneConfig configures in-Pod mTLS Data Plane identity delivery.
type DataPlaneConfig struct {
	GatewaySPIFFEID      string `json:"gatewaySPIFFEID,omitempty"` //nolint:tagliatelle // SPIFFE ID acronym casing
	SPIFFESocketDir      string `json:"spiffeSocketDir,omitempty"`
	PodCertificateSigner string `json:"podCertificateSigner,omitempty"`
}

// DefaultRuntimeConfig supplies the manager and its flag defaults before overlays.
func DefaultRuntimeConfig() RuntimeConfig {
	return RuntimeConfig{
		RunnerImage:         "ghcr.io/nekomeowww/rc/runner:latest",
		WindowsRunnerImage:  "",
		DarwinRunnerImage:   "",
		DarwinWorkspaceRoot: "",
		LXCFSDir:            "",
		RCKubeImage:         version.DefaultRCKubeImage(),
		EnvToolsImage:       version.DefaultEnvToolsImage(),
	}
}

// DefaultConfig returns a ManagerConfig populated with built-in defaults.
func DefaultConfig() ManagerConfig {
	return ManagerConfig{
		APIVersion: APIVersionV1Alpha1,
		Runtime:    DefaultRuntimeConfig(),
		Lifecycle: LifecycleConfig{
			WorkspaceStartTimeout:          &metav1.Duration{Duration: DefaultWorkspaceStartTimeout},
			TemporaryWorkspaceStartTimeout: &metav1.Duration{Duration: DefaultTemporaryWorkspaceStartTimeout},
			TemporaryWorkspaceCleanupDelay: &metav1.Duration{Duration: DefaultTemporaryWorkspaceCleanupDelay},
		},
		Docker: DockerConfig{
			AllowUnsafeDefaultRuntime: new(false),
			DinDImage:                 DefaultDockerDinDImage,
			StorageVolumeMode:         DockerStorageVolumeModeFilesystem,
			DefaultStorage:            new(resource.MustParse(DefaultDockerStorageSize)),
			Lazy:                      new(false),
		},
		Needy: NeedyConfig{
			ControllerNamespace: os.Getenv("POD_NAMESPACE"),
			DaemonKVM:           new(false),
			GatewayBlockCIDRs:   []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"},
			NetworkPolicies:     new(false),
		},
		StorageArchive: StorageArchiveConfig{
			DisableTLS:      new(false),
			SessionDuration: &metav1.Duration{Duration: DefaultArchiveSessionDuration},
			Format:          ArchiveFormatKopia,
			RestoreMode:     ArchiveRestoreModePod,
		},
		GPU: GPUConfig{
			Resource:       DefaultGPUResource,
			MemoryResource: DefaultGPUMemoryResource,
			CoresResource:  DefaultGPUCoresResource,
		},
	}
}

// RuntimeConfigHash returns a short deterministic hash of fields that affect
// newly constructed Workspace Pods. A hot reload that changes it enqueues the
// Workspaces; a running Workspace is not Outdated for it, and the new
// settings apply to its next runtime Pod.
func (c ManagerConfig) RuntimeConfigHash() string {
	type hashInput struct {
		Runtime   RuntimeConfig   `json:"runtime"`
		Docker    DockerConfig    `json:"docker"`
		DataPlane DataPlaneConfig `json:"dataPlane"`
		GPU       GPUConfig       `json:"gpu"`
		NeedyImg  string          `json:"needyImage"`
		Defaults  DefaultsConfig  `json:"defaults"`
	}

	return shortJSONHash(hashInput{
		Runtime:   c.Runtime,
		Docker:    c.Docker,
		DataPlane: c.DataPlane,
		GPU:       c.GPU,
		NeedyImg:  c.Needy.Image,
		Defaults:  c.Defaults,
	})
}

func shortJSONHash(v any) string {
	payload, err := json.Marshal(v)
	if err != nil {
		return ""
	}

	sum := sha256.Sum256(payload)

	return hex.EncodeToString(sum[:8])
}
