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
	"k8s.io/apimachinery/pkg/labels"

	"github.com/nekomeowww/rc/internal/managerconfig"
)

const (
	// DefaultDockerDinDImage is the default Docker-in-Docker sidecar image.
	DefaultDockerDinDImage = managerconfig.DefaultDockerDinDImage
	// DefaultDockerStorageSize is the default /var/lib/docker ephemeral size.
	DefaultDockerStorageSize = "20Gi"
	// DockerStorageVolumeModeFilesystem mounts ephemeral /var/lib/docker as a
	// Kubernetes Filesystem PVC.
	DockerStorageVolumeModeFilesystem = "filesystem"
	// DockerStorageVolumeModeBlock attaches ephemeral /var/lib/docker as a raw
	// Kubernetes Block PVC formatted as ext4 inside the guest microVM so
	// overlay2 works natively under Kata.
	DockerStorageVolumeModeBlock = "block"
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

// EffectiveDinDImage returns DinDImage, or DefaultDockerDinDImage when empty.
func (config DockerConfig) EffectiveDinDImage() string {
	if config.DinDImage != "" {
		return config.DinDImage
	}

	return DefaultDockerDinDImage
}

// EffectiveDefaultStorage returns DefaultStorage, or DefaultDockerStorageSize when zero.
func (config DockerConfig) EffectiveDefaultStorage() resource.Quantity {
	if !config.DefaultStorage.IsZero() {
		return config.DefaultStorage.DeepCopy()
	}

	return resource.MustParse(DefaultDockerStorageSize)
}
