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

package workspaces

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	// DefaultDockerDinDImage is the default Docker-in-Docker sidecar image.
	DefaultDockerDinDImage = managerconfig.DefaultDockerDinDImage
	// DefaultDockerStorageSize is the default /var/lib/docker ephemeral size.
	DefaultDockerStorageSize = managerconfig.DefaultDockerStorageSize
	// DockerStorageVolumeModeFilesystem mounts ephemeral /var/lib/docker as a
	// Kubernetes Filesystem PVC.
	DockerStorageVolumeModeFilesystem = managerconfig.DockerStorageVolumeModeFilesystem
	// DockerStorageVolumeModeBlock attaches ephemeral /var/lib/docker as a raw
	// Kubernetes Block PVC formatted as ext4 inside the guest microVM so
	// overlay2 works natively under Kata.
	DockerStorageVolumeModeBlock = managerconfig.DockerStorageVolumeModeBlock
)

// DockerConfig holds the cluster-level settings for Workspaces that enable
// spec.docker. Docker support is off until RuntimeClass is set (or
// AllowUnsafeDefaultRuntime is explicitly enabled for local development).
type DockerConfig struct {
	// RuntimeClass is the VM-isolated RuntimeClass (for example
	// kata-runtime) forced onto Workspaces that enable spec.docker.
	RuntimeClass string
	// AllowUnsafeDefaultRuntime allows spec.docker without a VM RuntimeClass.
	// Intended only for local development clusters such as kind.
	AllowUnsafeDefaultRuntime bool
	// DinDImage is the container image used by the docker native sidecar.
	DinDImage string
	// StorageClass backs ephemeral /var/lib/docker Generic Ephemeral Volumes
	// when spec.docker.volume is omitted. Empty falls back to guest tmpfs.
	StorageClass string
	// StorageVolumeMode controls whether ephemeral /var/lib/docker PVCs use
	// Filesystem ("filesystem", default) or Block ("block").
	StorageVolumeMode string
	// DefaultStorage sizes ephemeral /var/lib/docker volumes when
	// spec.docker.volume is omitted.
	DefaultStorage resource.Quantity
	// RegistryMirror is passed to dockerd as --registry-mirror when set.
	RegistryMirror string
	// Lazy defers starting dockerd until the first client connects to
	// /run/rc/docker/docker.sock; the docker Module of the Docker sidecar
	// listens there.
	Lazy bool
}

// UseBlockVolume reports whether ephemeral /var/lib/docker volumes should use
// Kubernetes Block volumeMode.
func (config DockerConfig) UseBlockVolume() bool {
	return config.StorageVolumeMode == DockerStorageVolumeModeBlock
}

// Resolve image and volume defaults once for both Pod rendering and hashing.
func (config DockerConfig) WithDefaults() DockerConfig {
	if config.DinDImage == "" {
		config.DinDImage = DefaultDockerDinDImage
	}
	if config.DefaultStorage.IsZero() {
		config.DefaultStorage = resource.MustParse(DefaultDockerStorageSize)
	}

	return config
}

const (
	ReasonDockerUnavailable            = "DockerUnavailable"
	WorkspaceVolumeRoleLabel           = workspacesv1alpha1.WorkspaceVolumeRoleLabel
	WorkspaceVolumeRoleEphemeralDocker = workspacesv1alpha1.WorkspaceVolumeRoleEphemeralDocker
)

func WorkspaceDockerClaimName(workspaceName string) string {
	return workspaceName + "-docker"
}

func WorkspaceDockerEphemeralClaimName(workspaceName string) string {
	return workspaceName + "-docker-ephemeral"
}

func ClaimIsBlockVolume(claim *corev1.PersistentVolumeClaim) bool {
	return claim != nil && claim.Spec.VolumeMode != nil && *claim.Spec.VolumeMode == corev1.PersistentVolumeBlock
}

func ApplyDockerStatus(current *workspacesv1alpha1.Workspace, resolved *ResolvedWorkspace) {
	if resolved.DockerClaimName != "" {
		current.Status.DockerVolumeClaimName = resolved.DockerClaimName
		return
	}

	if current.Spec.Docker == nil || !current.Spec.Docker.Enabled || current.Spec.Docker.Volume == nil {
		current.Status.DockerVolumeClaimName = ""
	}
}

// NewDockerPodConfig returns the Docker sidecar config that config and the
// runtime plan decide, before any data volume is chosen: the image, the
// registry mirror, lazy start, the decided Docker mode, and the GPU mode of
// DockerGPUMode. gpu is the planned GPU of a Workspace; warm pools pass the
// zero value, as they have no GPU.
func NewDockerPodConfig(config DockerConfig, plan *PlannedRuntimeDefinition, gpu PlannedWorkspaceGPU) *podspec.WorkspaceDockerPodConfig {
	return &podspec.WorkspaceDockerPodConfig{
		Image:          config.DinDImage,
		RegistryMirror: config.RegistryMirror,
		Lazy:           config.Lazy,
		Mode:           plan.DockerMode,
		GPU:            DockerGPUMode(plan.DecidedGPUMode(), gpu),
	}
}

// DockerGPUMode returns the GPU mode the Docker sidecar writes a CDI spec
// for, or GPUModeUnset. The sidecar writes one only when it receives the
// GPU, and only for the modes that expose NVIDIA device nodes.
//
// NOTICE: the GPU reaches the sidecar only as the synthesized DRA claim,
// which the renderer attaches to the sidecar as well as to the runtime
// container. Extended resources (HAMi, device plugins) reach only the
// runtime container that requests them, so the sidecar has no device nodes
// and a CDI spec would claim a GPU it does not have.
func DockerGPUMode(mode runtimedef.GPUMode, gpu PlannedWorkspaceGPU) runtimedef.GPUMode {
	if gpu.DesiredTemplate == nil {
		return runtimedef.GPUModeUnset
	}

	switch mode {
	case runtimedef.GPUModeHostDevice, runtimedef.GPUModeNVProxy:
		return mode
	default:
		return runtimedef.GPUModeUnset
	}
}
