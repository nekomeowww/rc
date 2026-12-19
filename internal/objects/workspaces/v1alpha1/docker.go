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
	"slices"

	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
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
	// DefaultEnabled enables Docker-in-Docker automatically for Linux Workspaces
	// and WorkspaceWarmPools that omit spec.docker. Setting spec.docker.enabled
	// to false explicitly opts out of the cluster default.
	DefaultEnabled bool
	// RuntimeClass is the VM-isolated RuntimeClass (for example
	// kata-runtime) forced onto Workspaces that enable spec.docker.
	RuntimeClass string
	// AllowUnsafeDefaultRuntime allows spec.docker without a VM RuntimeClass.
	// Intended only for local development clusters such as kind.
	AllowUnsafeDefaultRuntime bool
	// DinDImage is the container image used by the docker native sidecar.
	DinDImage string
	// NodeSelector and Tolerations place Docker-enabled Workspaces on the
	// cluster's VM/KVM node pool.
	NodeSelector labels.Set
	Tolerations  []corev1.Toleration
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
	// Lazy defers starting dockerd (and formatting any Block volume) until the
	// first client connects to /run/rc/docker/docker.sock via rc-kube docker-lazy.
	Lazy bool
}

// UseBlockVolume reports whether ephemeral /var/lib/docker volumes should use
// Kubernetes Block volumeMode.
func (config DockerConfig) UseBlockVolume() bool {
	return config.StorageVolumeMode == DockerStorageVolumeModeBlock
}

// IsEnabled reports whether the controller allows Workspaces to enable spec.docker.
func (config DockerConfig) IsEnabled() bool {
	return config.RuntimeClass != "" || config.AllowUnsafeDefaultRuntime
}

// UnavailableReason explains why spec.docker cannot be admitted, or returns
// empty when Docker Workspaces are allowed.
func (config DockerConfig) UnavailableReason() string {
	if !config.IsEnabled() {
		return "the manager has no Docker RuntimeClass (--docker-runtime-class)"
	}

	return ""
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
	WorkspaceVolumeRoleLabel           = "workspaces.rc.ayaka.io/volume-role"
	WorkspaceVolumeRoleEphemeralDocker = "ephemeral-docker"
)

func WorkspaceDockerClaimName(workspaceName string) string {
	return workspaceName + "-docker"
}

func WorkspaceDockerEphemeralClaimName(workspaceName string) string {
	return workspaceName + "-docker-ephemeral"
}

// PlanDocker builds independent Pod settings and a desired data PVC using
// the runtime already admitted for this Workspace. No PVC means guest storage.
func (cfg ReconciledManagerConfig) PlanDocker(
	workspace *workspacesv1alpha1.Workspace,
	os corev1.OSName,
	runtime *PlannedRuntimeDefinition,
) (*rcplatform.WorkspaceDockerPodConfig, *corev1.PersistentVolumeClaim, *PlanRejection) {
	// Cluster defaults only enable Docker on Linux. An explicit non-Linux
	// request still receives an actionable rejection.
	if !cfg.DockerEnabled().ToValue() || (workspace.Spec.Docker == nil && os != corev1.Linux) {
		return nil, nil, nil
	}
	docker := cfg.Docker
	if reason := docker.UnavailableReason(); reason != "" && !runtime.AllowsDockerWithoutFlag() {
		return nil, nil, PermanentRejection(ReasonDockerUnavailable, "Docker is disabled on this controller: "+reason)
	}
	if os != corev1.Linux {
		return nil, nil, PermanentRejection(ReasonDockerUnavailable, "Docker is supported only on Linux Workspaces")
	}

	pod := &rcplatform.WorkspaceDockerPodConfig{
		Image:          docker.DinDImage,
		RegistryMirror: docker.RegistryMirror,
		Lazy:           docker.Lazy,
		Unprivileged:   runtime.DockerUnprivileged,
	}
	claim := &corev1.PersistentVolumeClaim{
		Namespace: workspace.Namespace,
		Labels:    map[string]string{WorkspaceManagedByLabel: workspace.Name},
	}
	class := docker.StorageClass
	size := docker.DefaultStorage.DeepCopy()
	switch {
	case workspace.Spec.Docker != nil && workspace.Spec.Docker.Volume != nil:
		volume := workspace.Spec.Docker.Volume
		claim.Name = workspace.Status.DockerVolumeClaimName
		if claim.Name == "" {
			claim.Name = WorkspaceDockerClaimName(workspace.Name)
		}
		if volume.StorageClassName != "" {
			class = volume.StorageClassName
		}
		if !volume.Size.IsZero() {
			size = volume.Size.DeepCopy()
		}
		claim.Spec.AccessModes = slices.Clone(volume.AccessModes)
	case class != "":
		claim.Name = WorkspaceDockerEphemeralClaimName(workspace.Name)
		claim.Labels[WorkspaceVolumeRoleLabel] = WorkspaceVolumeRoleEphemeralDocker
		if runtime.UseBlockDocker {
			claim.Spec.VolumeMode = new(corev1.PersistentVolumeBlock)
		}
	default:
		pod.EphemeralStorage = &size
		return pod, nil, nil
	}
	if class != "" {
		claim.Spec.StorageClassName = &class
	}
	if len(claim.Spec.AccessModes) == 0 {
		claim.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
	}
	claim.Spec.Resources.Requests = corev1.ResourceList{corev1.ResourceStorage: size}
	return pod, claim, nil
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
