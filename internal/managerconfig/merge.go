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

import (
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

// Origin identifies a manager input. The order is declared when publishing a snapshot.
type Origin string

const (
	Builtin     Origin = "builtin"
	Document    Origin = "document"
	Environment Origin = "environment"
	Explicit    Origin = "explicit"
)

// Sources returns assignments in low-to-high order for manager and domain default
// leaves. The defaults.rules list, each rollouts.<key> and rollouts.features.<name>
// are replaced atomically. Matching those rules is a separate per-target decision.
func (s *Snapshot) Sources(path string) []Origin {
	return slices.Clone(s.sources[path])
}

type overlay struct {
	origin  Origin
	sources map[string][]Origin
}

// Merge overlays supplied v1alpha1 values and returns an independent configuration.
func Merge(base, higher ManagerConfig) ManagerConfig {
	out := cloneConfig(base)
	overlay{}.apply(&out, higher)

	return out
}

func cloneConfig(in ManagerConfig) ManagerConfig {
	var out ManagerConfig
	overlay{}.apply(&out, in)

	return out
}

func (o overlay) record(path string) {
	if o.sources != nil {
		o.sources[path] = append(o.sources[path], o.origin)
	}
}

// The v1alpha1 document does not distinguish absent strings from empty ones.
// Pointer leaves and collections preserve explicit zeros and empty containers.
func (o overlay) text[T ~string](path string, dst *T, src T) {
	if src != "" {
		*dst = src

		o.record(path)
	}
}

func (o overlay) pointer[T any](path string, dst **T, src *T) {
	if src != nil {
		*dst = new(*src)

		o.record(path)
	}
}

func (o overlay) quantity(path string, dst **resource.Quantity, src *resource.Quantity) {
	if src != nil {
		*dst = new(src.DeepCopy())

		o.record(path)
	}
}

func (o overlay) apply(dst *ManagerConfig, src ManagerConfig) {
	o.text("apiVersion", &dst.APIVersion, src.APIVersion)
	o.applyRuntime(&dst.Runtime, src.Runtime)
	o.applyLifecycle(&dst.Lifecycle, src.Lifecycle)
	o.applyDocker(&dst.Docker, src.Docker)
	o.applyNeedy(&dst.Needy, src.Needy)
	o.applyGPU(&dst.GPU, src.GPU)
	o.applyDataPlane(&dst.DataPlane, src.DataPlane)
	o.applyStorageArchive(&dst.StorageArchive, src.StorageArchive)
	o.applyDefaults(&dst.Defaults, src.Defaults)
	o.applyRollouts(&dst.Rollouts, src.Rollouts)
}

func (o overlay) applyRuntime(dst *RuntimeConfig, src RuntimeConfig) {
	o.text("runtime.runnerImage", &dst.RunnerImage, src.RunnerImage)
	o.text("runtime.windowsRunnerImage", &dst.WindowsRunnerImage, src.WindowsRunnerImage)
	o.text("runtime.darwinRunnerImage", &dst.DarwinRunnerImage, src.DarwinRunnerImage)
	o.text("runtime.darwinWorkspaceRoot", &dst.DarwinWorkspaceRoot, src.DarwinWorkspaceRoot)
	o.text("runtime.lxcfsDir", &dst.LXCFSDir, src.LXCFSDir)
	o.text("runtime.rcKubeImage", &dst.RCKubeImage, src.RCKubeImage)
	o.text("runtime.envToolsImage", &dst.EnvToolsImage, src.EnvToolsImage)
	o.pointer("runtime.podLevelResources", &dst.PodLevelResources, src.PodLevelResources)
}

func (o overlay) applyLifecycle(dst *LifecycleConfig, src LifecycleConfig) {
	o.pointer("lifecycle.workspaceStartTimeout", &dst.WorkspaceStartTimeout, src.WorkspaceStartTimeout)
	o.pointer("lifecycle.temporaryWorkspaceStartTimeout", &dst.TemporaryWorkspaceStartTimeout, src.TemporaryWorkspaceStartTimeout)
	o.pointer("lifecycle.temporaryWorkspaceCleanupDelay", &dst.TemporaryWorkspaceCleanupDelay, src.TemporaryWorkspaceCleanupDelay)
}

func (o overlay) applyDocker(dst *DockerConfig, src DockerConfig) {
	o.text("docker.runtimeClass", &dst.RuntimeClass, src.RuntimeClass)
	o.pointer("docker.allowUnsafeDefaultRuntime", &dst.AllowUnsafeDefaultRuntime, src.AllowUnsafeDefaultRuntime)
	o.text("docker.dindImage", &dst.DinDImage, src.DinDImage)
	if src.NodeSelector != nil {
		dst.NodeSelector = maps.Clone(src.NodeSelector)

		o.record("docker.nodeSelector")
	}
	if src.Tolerations != nil {
		dst.Tolerations = append([]corev1.Toleration{}, k8sutils.DeepCopySlice(src.Tolerations)...)

		o.record("docker.tolerations")
	}

	o.text("docker.storageClass", &dst.StorageClass, src.StorageClass)
	o.text("docker.storageVolumeMode", &dst.StorageVolumeMode, src.StorageVolumeMode)
	o.quantity("docker.defaultStorage", &dst.DefaultStorage, src.DefaultStorage)
	o.text("docker.registryMirror", &dst.RegistryMirror, src.RegistryMirror)
	o.pointer("docker.lazy", &dst.Lazy, src.Lazy)
}

func (o overlay) applyNeedy(dst *NeedyConfig, src NeedyConfig) {
	o.pointer("needy.kvmGroup", &dst.KVMGroup, src.KVMGroup)
	o.text("needy.controllerNamespace", &dst.ControllerNamespace, src.ControllerNamespace)
	o.text("needy.image", &dst.Image, src.Image)
	o.text("needy.kvmResource", &dst.KVMResource, src.KVMResource)
	if src.KVMNodeSelector != nil {
		dst.KVMNodeSelector = maps.Clone(src.KVMNodeSelector)

		o.record("needy.kvmNodeSelector")
	}
	if src.KVMTolerations != nil {
		dst.KVMTolerations = append([]corev1.Toleration{}, k8sutils.DeepCopySlice(src.KVMTolerations)...)

		o.record("needy.kvmTolerations")
	}

	o.pointer("needy.daemonKvm", &dst.DaemonKVM, src.DaemonKVM)
	o.text("needy.daemonStorageClass", &dst.DaemonStorageClass, src.DaemonStorageClass)
	if src.GatewayBlockCIDRs != nil {
		dst.GatewayBlockCIDRs = slices.Clone(src.GatewayBlockCIDRs)

		o.record("needy.gatewayBlockCIDRs")
	}

	o.pointer("needy.networkPolicies", &dst.NetworkPolicies, src.NetworkPolicies)
}

func (o overlay) applyGPU(dst *GPUConfig, src GPUConfig) {
	o.text("gpu.mode", &dst.Mode, src.Mode)
	o.text("gpu.resource", &dst.Resource, src.Resource)
	o.text("gpu.memoryResource", &dst.MemoryResource, src.MemoryResource)
	o.text("gpu.coresResource", &dst.CoresResource, src.CoresResource)
	if src.DRA != nil {
		if dst.DRA == nil {
			dst.DRA = new(GPUDRAConfig)
		}

		o.applyGPUDRA(dst.DRA, *src.DRA)
	}
}

func (o overlay) applyDataPlane(dst *DataPlaneConfig, src DataPlaneConfig) {
	o.text("dataPlane.gatewaySPIFFEID", &dst.GatewaySPIFFEID, src.GatewaySPIFFEID)
	o.text("dataPlane.spiffeSocketDir", &dst.SPIFFESocketDir, src.SPIFFESocketDir)
	o.text("dataPlane.podCertificateSigner", &dst.PodCertificateSigner, src.PodCertificateSigner)
}

func (o overlay) applyStorageArchive(dst *StorageArchiveConfig, src StorageArchiveConfig) {
	o.text("storageArchive.clusterName", &dst.ClusterName, src.ClusterName)
	o.text("storageArchive.bucket", &dst.Bucket, src.Bucket)
	o.text("storageArchive.region", &dst.Region, src.Region)
	o.text("storageArchive.endpoint", &dst.Endpoint, src.Endpoint)
	o.pointer("storageArchive.disableTLS", &dst.DisableTLS, src.DisableTLS)
	o.text("storageArchive.accessRoleARN", &dst.AccessRoleARN, src.AccessRoleARN)
	o.pointer("storageArchive.afterSuspended", &dst.AfterSuspended, src.AfterSuspended)
	o.pointer("storageArchive.sessionDuration", &dst.SessionDuration, src.SessionDuration)
	if src.Kopia != nil {
		if dst.Kopia == nil {
			dst.Kopia = new(KopiaConfig)
		}

		o.applyKopia(dst.Kopia, *src.Kopia)
	}

	o.text("storageArchive.kopiaImage", &dst.KopiaImage, src.KopiaImage)
	o.text("storageArchive.blockArchiveImage", &dst.BlockArchiveImage, src.BlockArchiveImage)
	o.text("storageArchive.holdImage", &dst.HoldImage, src.HoldImage)
	o.text("storageArchive.format", &dst.Format, src.Format)
	o.pointer("storageArchive.restoreParallel", &dst.RestoreParallel, src.RestoreParallel)
	o.text("storageArchive.restoreMode", &dst.RestoreMode, src.RestoreMode)
	if src.KopiaResources != nil {
		if dst.KopiaResources == nil {
			dst.KopiaResources = new(KopiaResourceQuantities)
		}

		o.applyKopiaResourceQuantities(dst.KopiaResources, *src.KopiaResources)
	}
}

func (o overlay) applyGPUDRA(dst *GPUDRAConfig, src GPUDRAConfig) {
	o.text("gpu.dra.deviceClassName", &dst.DeviceClassName, src.DeviceClassName)
	o.text("gpu.dra.driverType", &dst.DriverType, src.DriverType)
	o.text("gpu.dra.memoryCapacityKey", &dst.MemoryCapacityKey, src.MemoryCapacityKey)
	o.text("gpu.dra.coresCapacityKey", &dst.CoresCapacityKey, src.CoresCapacityKey)
}

func (o overlay) applyKopia(dst *KopiaConfig, src KopiaConfig) {
	o.text("storageArchive.kopia.image", &dst.Image, src.Image)
	if src.Resources != nil {
		if dst.Resources == nil {
			dst.Resources = new(corev1.ResourceRequirements)
		}
		if src.Resources.Claims != nil {
			dst.Resources.Claims = slices.Clone(src.Resources.Claims)

			o.record("storageArchive.kopia.resources.claims")
		}

		o.resources("storageArchive.kopia.resources.requests.", &dst.Resources.Requests, src.Resources.Requests)
		o.resources("storageArchive.kopia.resources.limits.", &dst.Resources.Limits, src.Resources.Limits)
	}

	o.pointer("storageArchive.kopia.contentCacheMB", &dst.ContentCacheMB, src.ContentCacheMB)
	o.pointer("storageArchive.kopia.metadataCacheMB", &dst.MetadataCacheMB, src.MetadataCacheMB)
	o.quantity("storageArchive.kopia.tmpfsSize", &dst.TmpfsSize, src.TmpfsSize)
	if src.ExtraArgs != nil {
		dst.ExtraArgs = slices.Clone(src.ExtraArgs)

		o.record("storageArchive.kopia.extraArgs")
	}
	if src.ExtraEnvs != nil {
		dst.ExtraEnvs = append([]corev1.EnvVar{}, k8sutils.DeepCopySlice(src.ExtraEnvs)...)

		o.record("storageArchive.kopia.extraEnvs")
	}
}

func (o overlay) applyKopiaResourceQuantities(dst *KopiaResourceQuantities, src KopiaResourceQuantities) {
	o.quantity("storageArchive.kopiaResources.cpuRequest", &dst.CPURequest, src.CPURequest)
	o.quantity("storageArchive.kopiaResources.memoryRequest", &dst.MemoryRequest, src.MemoryRequest)
	o.quantity("storageArchive.kopiaResources.cpuLimit", &dst.CPULimit, src.CPULimit)
	o.quantity("storageArchive.kopiaResources.memoryLimit", &dst.MemoryLimit, src.MemoryLimit)
}

func (o overlay) resources(prefix string, dst *corev1.ResourceList, src corev1.ResourceList) {
	if *dst == nil && src != nil {
		*dst = make(corev1.ResourceList, len(src))
	}

	for key, value := range src {
		(*dst)[key] = value.DeepCopy()
		o.record(prefix + string(key))
	}
}

func clonePtr[T any](value *T) *T {
	return cfval.PatchFromPtr(value).ToPtr()
}
