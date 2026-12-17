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
	"fmt"
	"maps"
	"net/netip"
	"path"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/yaml"
)

// ExtractConfigYAML returns the raw YAML bytes stored under key (defaulting to
// DefaultConfigMapKey when key is empty) from configMap.
func ExtractConfigYAML(configMap *corev1.ConfigMap, key string) []byte {
	if configMap == nil {
		return nil
	}

	if key == "" {
		key = DefaultConfigMapKey
	}

	return []byte(configMap.Data[key])
}

// DecodeYAML strictly unmarshals a ManagerConfig YAML document. Unknown fields
// are rejected so typos cannot silently fall back to defaults.
func DecodeYAML(raw []byte) (ManagerConfig, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return ManagerConfig{}, nil
	}

	var cfg ManagerConfig

	err := yaml.UnmarshalStrict(raw, &cfg)
	if err != nil {
		return ManagerConfig{}, fmt.Errorf("decode manager config YAML: %w", err)
	}

	return cfg, nil
}

// Merge overlays non-zero fields from overlay onto base and returns a new copy.
func Merge(base, overlay ManagerConfig) ManagerConfig {
	out := cloneConfig(base)

	if overlay.APIVersion != "" {
		out.APIVersion = overlay.APIVersion
	}

	mergeRuntime(&out.Runtime, overlay.Runtime)
	mergeLifecycle(&out.Lifecycle, overlay.Lifecycle)
	mergeDocker(&out.Docker, overlay.Docker)
	mergeNeedy(&out.Needy, overlay.Needy)
	mergeStorageArchive(&out.StorageArchive, overlay.StorageArchive)
	mergeGPU(&out.GPU, overlay.GPU)
	mergeDataPlane(&out.DataPlane, overlay.DataPlane)

	mergeDefaults(&out.Defaults, overlay.Defaults)
	mergeRollouts(&out.Rollouts, overlay.Rollouts)

	return out
}

// Validate checks structural and semantic invariants on a fully resolved ManagerConfig.
func (c ManagerConfig) Validate() field.ErrorList {
	var errs field.ErrorList

	if c.APIVersion != "" && c.APIVersion != APIVersionV1Alpha1 {
		errs = append(errs, field.NotSupported(field.NewPath("apiVersion"), c.APIVersion, []string{APIVersionV1Alpha1}))
	}

	errs = append(errs, validateRuntime(c.Runtime, field.NewPath("runtime"))...)
	errs = append(errs, validateLifecycle(c.Lifecycle, field.NewPath("lifecycle"))...)
	errs = append(errs, validateDocker(c.Docker, field.NewPath("docker"))...)
	errs = append(errs, validateNeedy(c.Needy, field.NewPath("needy"))...)
	errs = append(errs, validateStorageArchive(c.StorageArchive, field.NewPath("storageArchive"))...)
	errs = append(errs, c.GPU.validate(field.NewPath("gpu"))...)
	errs = append(errs, c.Defaults.validate(field.NewPath("defaults"), c.Docker)...)
	errs = append(errs, validateRollouts(c.Rollouts, field.NewPath("rollouts"))...)

	return errs
}

func validateRuntime(cfg RuntimeConfig, p *field.Path) field.ErrorList {
	var errs field.ErrorList

	if strings.TrimSpace(cfg.RunnerImage) == "" {
		errs = append(errs, field.Required(p.Child("runnerImage"), "must not be empty"))
	}

	if cfg.DarwinWorkspaceRoot != "" && !path.IsAbs(cfg.DarwinWorkspaceRoot) {
		errs = append(errs, field.Invalid(p.Child("darwinWorkspaceRoot"), cfg.DarwinWorkspaceRoot, "must be an absolute path"))
	}

	if cfg.LXCFSDir != "" && !path.IsAbs(cfg.LXCFSDir) {
		errs = append(errs, field.Invalid(p.Child("lxcfsDir"), cfg.LXCFSDir, "must be an absolute path"))
	}

	return errs
}

func validateLifecycle(cfg LifecycleConfig, p *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.WorkspaceStartTimeout != nil && cfg.WorkspaceStartTimeout.Duration <= 0 {
		errs = append(errs, field.Invalid(p.Child("workspaceStartTimeout"), cfg.WorkspaceStartTimeout.Duration.String(), "must be positive"))
	}

	if cfg.TemporaryWorkspaceStartTimeout != nil && cfg.TemporaryWorkspaceStartTimeout.Duration <= 0 {
		errs = append(errs, field.Invalid(p.Child("temporaryWorkspaceStartTimeout"), cfg.TemporaryWorkspaceStartTimeout.Duration.String(), "must be positive"))
	}

	if cfg.TemporaryWorkspaceCleanupDelay != nil && cfg.TemporaryWorkspaceCleanupDelay.Duration <= 0 {
		errs = append(errs, field.Invalid(p.Child("temporaryWorkspaceCleanupDelay"), cfg.TemporaryWorkspaceCleanupDelay.Duration.String(), "must be positive"))
	}

	return errs
}

func validateDocker(cfg DockerConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.StorageVolumeMode != "" &&
		cfg.StorageVolumeMode != DockerStorageVolumeModeFilesystem &&
		cfg.StorageVolumeMode != DockerStorageVolumeModeBlock {
		errs = append(errs, field.NotSupported(
			fldPath.Child("storageVolumeMode"),
			cfg.StorageVolumeMode,
			[]string{DockerStorageVolumeModeFilesystem, DockerStorageVolumeModeBlock},
		))
	}

	if cfg.DefaultStorage != nil && cfg.DefaultStorage.Sign() <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("defaultStorage"), cfg.DefaultStorage.String(), "must be a positive Kubernetes quantity"))
	}

	return errs
}

func validateNeedy(cfg NeedyConfig, p *field.Path) field.ErrorList {
	var errs field.ErrorList
	if cfg.DaemonKVM != nil && *cfg.DaemonKVM && cfg.KVMResource == "" {
		errs = append(errs, field.Required(p.Child("kvmResource"), "required when daemonKvm is true"))
	}

	if cfg.KVMGroup != nil && *cfg.KVMGroup < 0 {
		errs = append(errs, field.Invalid(p.Child("kvmGroup"), *cfg.KVMGroup, "must be non-negative"))
	}

	for i, raw := range cfg.GatewayBlockCIDRs {
		_, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			errs = append(errs, field.Invalid(p.Child("gatewayBlockCIDRs").Index(i), raw, "must be a valid CIDR prefix"))
		}
	}

	return errs
}

func validateStorageArchive(cfg StorageArchiveConfig, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if cfg.AfterSuspended != nil && cfg.AfterSuspended.Duration < 0 {
		errs = append(errs, field.Invalid(fldPath.Child("afterSuspended"), cfg.AfterSuspended.Duration.String(), "must be non-negative"))
	}

	if cfg.SessionDuration != nil {
		dur := cfg.SessionDuration.Duration
		if dur < MinArchiveSessionDuration || dur > MaxArchiveSessionDuration {
			errs = append(errs, field.Invalid(fldPath.Child("sessionDuration"), dur.String(), "must be between 15m and 12h"))
		} else if dur%time.Second != 0 {
			errs = append(errs, field.Invalid(fldPath.Child("sessionDuration"), dur.String(), "must be a whole number of seconds"))
		}
	}

	if cfg.RestoreParallel != nil && *cfg.RestoreParallel <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("restoreParallel"), *cfg.RestoreParallel, "must be positive"))
	}

	errs = append(errs, validateArchiveFormatValue(fldPath.Child("format"), cfg.Format)...)
	errs = append(errs, validateArchiveRestoreModeValue(fldPath.Child("restoreMode"), cfg.RestoreMode)...)

	errs = append(errs, validateKopiaResources(cfg.KopiaResources, fldPath.Child("kopiaResources"))...)

	if cfg.Kopia != nil {
		kopiaPath := fldPath.Child("kopia")
		errs = append(errs, validateResourceRequirements(cfg.Kopia.Resources, kopiaPath.Child("resources"))...)

		if cfg.Kopia.ContentCacheMB != nil && *cfg.Kopia.ContentCacheMB <= 0 {
			errs = append(errs, field.Invalid(kopiaPath.Child("contentCacheMB"), *cfg.Kopia.ContentCacheMB, "must be positive"))
		}

		if cfg.Kopia.MetadataCacheMB != nil && *cfg.Kopia.MetadataCacheMB <= 0 {
			errs = append(errs, field.Invalid(kopiaPath.Child("metadataCacheMB"), *cfg.Kopia.MetadataCacheMB, "must be positive"))
		}

		if cfg.Kopia.TmpfsSize != nil && cfg.Kopia.TmpfsSize.Sign() <= 0 {
			errs = append(errs, field.Invalid(kopiaPath.Child("tmpfsSize"), cfg.Kopia.TmpfsSize.String(), "must be positive"))
		}

		for i, arg := range cfg.Kopia.ExtraArgs {
			if arg == "" {
				errs = append(errs, field.Invalid(kopiaPath.Child("extraArgs").Index(i), arg, "must be non-empty"))
			}
		}

		for i, env := range cfg.Kopia.ExtraEnvs {
			if strings.TrimSpace(env.Name) == "" {
				errs = append(errs, field.Required(kopiaPath.Child("extraEnvs").Index(i).Child("name"), "env var name is required"))
			}
		}
	}

	return errs
}

func validateResourceRequirements(res *corev1.ResourceRequirements, fldPath *field.Path) field.ErrorList {
	if res == nil {
		return nil
	}

	var errs field.ErrorList

	for name, qty := range res.Requests {
		if qty.Sign() <= 0 {
			errs = append(errs, field.Invalid(fldPath.Child("requests").Key(string(name)), qty.String(), "must be positive"))
		}
	}

	for name, qty := range res.Limits {
		if qty.Sign() <= 0 {
			errs = append(errs, field.Invalid(fldPath.Child("limits").Key(string(name)), qty.String(), "must be positive"))
		}
	}

	return errs
}

func validateKopiaResources(res *KopiaResourceQuantities, fldPath *field.Path) field.ErrorList {
	if res == nil {
		return nil
	}

	var errs field.ErrorList

	if res.CPURequest != nil && res.CPURequest.Sign() <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("cpuRequest"), res.CPURequest.String(), "must be positive"))
	}

	if res.MemoryRequest != nil && res.MemoryRequest.Sign() <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("memoryRequest"), res.MemoryRequest.String(), "must be positive"))
	}

	if res.CPULimit != nil && res.CPULimit.Sign() <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("cpuLimit"), res.CPULimit.String(), "must be positive"))
	}

	if res.MemoryLimit != nil && res.MemoryLimit.Sign() <= 0 {
		errs = append(errs, field.Invalid(fldPath.Child("memoryLimit"), res.MemoryLimit.String(), "must be positive"))
	}

	return errs
}

func cloneConfig(in ManagerConfig) ManagerConfig {
	out := in
	out.Runtime.PodLevelResources = clonePtr(in.Runtime.PodLevelResources)
	out.Lifecycle = LifecycleConfig{
		WorkspaceStartTimeout:          clonePtr(in.Lifecycle.WorkspaceStartTimeout),
		TemporaryWorkspaceStartTimeout: clonePtr(in.Lifecycle.TemporaryWorkspaceStartTimeout),
		TemporaryWorkspaceCleanupDelay: clonePtr(in.Lifecycle.TemporaryWorkspaceCleanupDelay),
	}
	out.Docker.AllowUnsafeDefaultRuntime = clonePtr(in.Docker.AllowUnsafeDefaultRuntime)
	out.Docker.Lazy = clonePtr(in.Docker.Lazy)
	out.Docker.DefaultStorage = cloneQuantity(in.Docker.DefaultStorage)
	out.Docker.NodeSelector = maps.Clone(in.Docker.NodeSelector)
	out.Docker.Tolerations = slices.Clone(in.Docker.Tolerations)

	out.Needy.KVMGroup = clonePtr(in.Needy.KVMGroup)
	out.Needy.DaemonKVM = clonePtr(in.Needy.DaemonKVM)
	out.Needy.NetworkPolicies = clonePtr(in.Needy.NetworkPolicies)
	out.Needy.KVMNodeSelector = maps.Clone(in.Needy.KVMNodeSelector)
	out.Needy.KVMTolerations = slices.Clone(in.Needy.KVMTolerations)
	out.Needy.GatewayBlockCIDRs = slices.Clone(in.Needy.GatewayBlockCIDRs)

	out.StorageArchive.DisableTLS = clonePtr(in.StorageArchive.DisableTLS)
	out.StorageArchive.AfterSuspended = clonePtr(in.StorageArchive.AfterSuspended)
	out.StorageArchive.SessionDuration = clonePtr(in.StorageArchive.SessionDuration)
	out.StorageArchive.RestoreParallel = clonePtr(in.StorageArchive.RestoreParallel)
	out.StorageArchive.KopiaResources = cloneKopiaResources(in.StorageArchive.KopiaResources)

	if in.StorageArchive.Kopia != nil {
		out.StorageArchive.Kopia = &KopiaConfig{
			Image:           in.StorageArchive.Kopia.Image,
			Resources:       cloneResourceRequirements(in.StorageArchive.Kopia.Resources),
			ContentCacheMB:  clonePtr(in.StorageArchive.Kopia.ContentCacheMB),
			MetadataCacheMB: clonePtr(in.StorageArchive.Kopia.MetadataCacheMB),
			TmpfsSize:       cloneQuantity(in.StorageArchive.Kopia.TmpfsSize),
			ExtraArgs:       slices.Clone(in.StorageArchive.Kopia.ExtraArgs),
			ExtraEnvs:       cloneEnvVars(in.StorageArchive.Kopia.ExtraEnvs),
		}
	}

	out.GPU = in.GPU.clone()
	out.Defaults = cloneDefaults(in.Defaults)
	out.Rollouts = cloneRollouts(in.Rollouts)

	return out
}

func mergeRuntime(dst *RuntimeConfig, src RuntimeConfig) {
	if src.RunnerImage != "" {
		dst.RunnerImage = src.RunnerImage
	}

	if src.WindowsRunnerImage != "" {
		dst.WindowsRunnerImage = src.WindowsRunnerImage
	}

	if src.DarwinRunnerImage != "" {
		dst.DarwinRunnerImage = src.DarwinRunnerImage
	}

	if src.DarwinWorkspaceRoot != "" {
		dst.DarwinWorkspaceRoot = src.DarwinWorkspaceRoot
	}

	if src.LXCFSDir != "" {
		dst.LXCFSDir = src.LXCFSDir
	}

	if src.RCKubeImage != "" {
		dst.RCKubeImage = src.RCKubeImage
	}

	if src.EnvToolsImage != "" {
		dst.EnvToolsImage = src.EnvToolsImage
	}

	if src.PodLevelResources != nil {
		dst.PodLevelResources = clonePtr(src.PodLevelResources)
	}
}

func mergeLifecycle(dst *LifecycleConfig, src LifecycleConfig) {
	if src.WorkspaceStartTimeout != nil {
		dst.WorkspaceStartTimeout = clonePtr(src.WorkspaceStartTimeout)
	}

	if src.TemporaryWorkspaceStartTimeout != nil {
		dst.TemporaryWorkspaceStartTimeout = clonePtr(src.TemporaryWorkspaceStartTimeout)
	}

	if src.TemporaryWorkspaceCleanupDelay != nil {
		dst.TemporaryWorkspaceCleanupDelay = clonePtr(src.TemporaryWorkspaceCleanupDelay)
	}
}

func mergeDocker(dst *DockerConfig, src DockerConfig) {
	if src.RuntimeClass != "" {
		dst.RuntimeClass = src.RuntimeClass
	}

	if src.AllowUnsafeDefaultRuntime != nil {
		dst.AllowUnsafeDefaultRuntime = clonePtr(src.AllowUnsafeDefaultRuntime)
	}

	if src.DinDImage != "" {
		dst.DinDImage = src.DinDImage
	}

	if src.NodeSelector != nil {
		dst.NodeSelector = maps.Clone(src.NodeSelector)
	}

	if src.Tolerations != nil {
		dst.Tolerations = slices.Clone(src.Tolerations)
	}

	if src.StorageClass != "" {
		dst.StorageClass = src.StorageClass
	}

	if src.StorageVolumeMode != "" {
		dst.StorageVolumeMode = src.StorageVolumeMode
	}

	if src.DefaultStorage != nil {
		dst.DefaultStorage = cloneQuantity(src.DefaultStorage)
	}

	if src.RegistryMirror != "" {
		dst.RegistryMirror = src.RegistryMirror
	}

	if src.Lazy != nil {
		dst.Lazy = clonePtr(src.Lazy)
	}
}

func mergeNeedy(dst *NeedyConfig, src NeedyConfig) {
	if src.KVMGroup != nil {
		dst.KVMGroup = clonePtr(src.KVMGroup)
	}

	if src.ControllerNamespace != "" {
		dst.ControllerNamespace = src.ControllerNamespace
	}

	if src.Image != "" {
		dst.Image = src.Image
	}

	if src.KVMResource != "" {
		dst.KVMResource = src.KVMResource
	}

	if src.KVMNodeSelector != nil {
		dst.KVMNodeSelector = maps.Clone(src.KVMNodeSelector)
	}

	if src.KVMTolerations != nil {
		dst.KVMTolerations = slices.Clone(src.KVMTolerations)
	}

	if src.DaemonKVM != nil {
		dst.DaemonKVM = clonePtr(src.DaemonKVM)
	}

	if src.DaemonStorageClass != "" {
		dst.DaemonStorageClass = src.DaemonStorageClass
	}

	if src.GatewayBlockCIDRs != nil {
		dst.GatewayBlockCIDRs = slices.Clone(src.GatewayBlockCIDRs)
	}

	if src.NetworkPolicies != nil {
		dst.NetworkPolicies = clonePtr(src.NetworkPolicies)
	}
}

func mergeStorageArchive(dst *StorageArchiveConfig, src StorageArchiveConfig) {
	if src.ClusterName != "" {
		dst.ClusterName = src.ClusterName
	}

	if src.Bucket != "" {
		dst.Bucket = src.Bucket
	}

	if src.Region != "" {
		dst.Region = src.Region
	}

	if src.Endpoint != "" {
		dst.Endpoint = src.Endpoint
	}

	if src.DisableTLS != nil {
		dst.DisableTLS = clonePtr(src.DisableTLS)
	}

	if src.AccessRoleARN != "" {
		dst.AccessRoleARN = src.AccessRoleARN
	}

	if src.AfterSuspended != nil {
		dst.AfterSuspended = clonePtr(src.AfterSuspended)
	}

	if src.SessionDuration != nil {
		dst.SessionDuration = clonePtr(src.SessionDuration)
	}

	if src.KopiaImage != "" {
		dst.KopiaImage = src.KopiaImage
	}

	if src.BlockArchiveImage != "" {
		dst.BlockArchiveImage = src.BlockArchiveImage
	}

	if src.HoldImage != "" {
		dst.HoldImage = src.HoldImage
	}

	if src.Format != "" {
		dst.Format = src.Format
	}

	if src.RestoreParallel != nil {
		dst.RestoreParallel = clonePtr(src.RestoreParallel)
	}

	if src.RestoreMode != "" {
		dst.RestoreMode = src.RestoreMode
	}

	mergeKopiaResources(&dst.KopiaResources, src.KopiaResources)

	if src.Kopia != nil {
		if dst.Kopia == nil {
			dst.Kopia = &KopiaConfig{}
		}

		if src.Kopia.Image != "" {
			dst.Kopia.Image = src.Kopia.Image
		}

		mergeResourceRequirements(&dst.Kopia.Resources, src.Kopia.Resources)

		if src.Kopia.ContentCacheMB != nil {
			dst.Kopia.ContentCacheMB = clonePtr(src.Kopia.ContentCacheMB)
		}

		if src.Kopia.MetadataCacheMB != nil {
			dst.Kopia.MetadataCacheMB = clonePtr(src.Kopia.MetadataCacheMB)
		}

		if src.Kopia.TmpfsSize != nil {
			dst.Kopia.TmpfsSize = cloneQuantity(src.Kopia.TmpfsSize)
		}

		if src.Kopia.ExtraArgs != nil {
			dst.Kopia.ExtraArgs = slices.Clone(src.Kopia.ExtraArgs)
		}

		if src.Kopia.ExtraEnvs != nil {
			dst.Kopia.ExtraEnvs = cloneEnvVars(src.Kopia.ExtraEnvs)
		}
	}
}

func cloneEnvVars(in []corev1.EnvVar) []corev1.EnvVar {
	if in == nil {
		return nil
	}

	out := make([]corev1.EnvVar, len(in))
	for i := range in {
		out[i] = *in[i].DeepCopy()
	}

	return out
}

func cloneResourceRequirements(in *corev1.ResourceRequirements) *corev1.ResourceRequirements {
	if in == nil {
		return nil
	}

	return in.DeepCopy()
}

func mergeResourceRequirements(dst **corev1.ResourceRequirements, src *corev1.ResourceRequirements) {
	if src == nil {
		return
	}

	if *dst == nil {
		*dst = &corev1.ResourceRequirements{}
	}

	if len(src.Requests) > 0 {
		if (*dst).Requests == nil {
			(*dst).Requests = corev1.ResourceList{}
		}

		for k, v := range src.Requests {
			(*dst).Requests[k] = v.DeepCopy()
		}
	}

	if len(src.Limits) > 0 {
		if (*dst).Limits == nil {
			(*dst).Limits = corev1.ResourceList{}
		}

		for k, v := range src.Limits {
			(*dst).Limits[k] = v.DeepCopy()
		}
	}
}

func cloneKopiaResources(in *KopiaResourceQuantities) *KopiaResourceQuantities {
	if in == nil {
		return nil
	}

	return &KopiaResourceQuantities{
		CPURequest:    cloneQuantity(in.CPURequest),
		MemoryRequest: cloneQuantity(in.MemoryRequest),
		CPULimit:      cloneQuantity(in.CPULimit),
		MemoryLimit:   cloneQuantity(in.MemoryLimit),
	}
}

func mergeKopiaResources(dst **KopiaResourceQuantities, src *KopiaResourceQuantities) {
	if src == nil {
		return
	}

	if *dst == nil {
		*dst = &KopiaResourceQuantities{}
	}

	if src.CPURequest != nil {
		(*dst).CPURequest = cloneQuantity(src.CPURequest)
	}

	if src.MemoryRequest != nil {
		(*dst).MemoryRequest = cloneQuantity(src.MemoryRequest)
	}

	if src.CPULimit != nil {
		(*dst).CPULimit = cloneQuantity(src.CPULimit)
	}

	if src.MemoryLimit != nil {
		(*dst).MemoryLimit = cloneQuantity(src.MemoryLimit)
	}
}

func mergeGPU(dst *GPUConfig, src GPUConfig) {
	if src.Mode != "" {
		dst.Mode = src.Mode
	}

	if src.Resource != "" {
		dst.Resource = src.Resource
	}

	if src.MemoryResource != "" {
		dst.MemoryResource = src.MemoryResource
	}

	if src.CoresResource != "" {
		dst.CoresResource = src.CoresResource
	}

	if src.DRA != nil {
		if dst.DRA == nil {
			dst.DRA = new(GPUDRAConfig)
		}

		if src.DRA.DeviceClassName != "" {
			dst.DRA.DeviceClassName = src.DRA.DeviceClassName
		}

		if src.DRA.DriverType != "" {
			dst.DRA.DriverType = src.DRA.DriverType
		}

		if src.DRA.MemoryCapacityKey != "" {
			dst.DRA.MemoryCapacityKey = src.DRA.MemoryCapacityKey
		}

		if src.DRA.CoresCapacityKey != "" {
			dst.DRA.CoresCapacityKey = src.DRA.CoresCapacityKey
		}
	}
}

func mergeDataPlane(dst *DataPlaneConfig, src DataPlaneConfig) {
	if src.GatewaySPIFFEID != "" {
		dst.GatewaySPIFFEID = src.GatewaySPIFFEID
	}

	if src.SPIFFESocketDir != "" {
		dst.SPIFFESocketDir = src.SPIFFESocketDir
	}

	if src.PodCertificateSigner != "" {
		dst.PodCertificateSigner = src.PodCertificateSigner
	}
}

func clonePtr[T any](value *T) *T {
	if value == nil {
		return nil
	}

	cp := *value

	return &cp
}

func cloneQuantity(q *resource.Quantity) *resource.Quantity {
	if q == nil {
		return nil
	}

	cp := q.DeepCopy()

	return &cp
}
