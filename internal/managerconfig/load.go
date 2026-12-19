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
	"errors"
	"fmt"
	"net/netip"
	"path"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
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

// ValidateWorkspaceDefaults checks legacy static Workspace settings before
// controller registration. The live store validates the whole ManagerConfig.
func (cfg RuntimeConfig) ValidateWorkspaceDefaults() error {
	if cfg.RunnerImage == "" {
		return errors.New("workspace runner image must not be empty")
	}

	if cfg.DarwinWorkspaceRoot != "" && !path.IsAbs(cfg.DarwinWorkspaceRoot) {
		return errors.New("darwin Workspace root must be absolute")
	}

	if cfg.LXCFSDir != "" && !path.IsAbs(cfg.LXCFSDir) {
		return errors.New("LXCFS directory must be absolute")
	}

	return nil
}
