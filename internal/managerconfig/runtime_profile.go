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
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
)

// RuntimeDinDMode describes how Docker-in-Docker runs under a RuntimeClass.
type RuntimeDinDMode string

const (
	// RuntimeDinDModeNone indicates Docker-in-Docker is unsupported (e.g. gVisor).
	RuntimeDinDModeNone RuntimeDinDMode = "none"
	// RuntimeDinDModeUnprivileged runs DinD without privileged: true (e.g. Sysbox).
	RuntimeDinDModeUnprivileged RuntimeDinDMode = "unprivileged"
	// RuntimeDinDModePrivileged runs DinD with privileged: true inside an isolated VM (e.g. Kata).
	RuntimeDinDModePrivileged RuntimeDinDMode = "privileged"
	// RuntimeDinDModeUnsafePrivileged runs privileged DinD on shared host kernel (runc)
	// and requires docker.allowUnsafeDefaultRuntime=true.
	RuntimeDinDModeUnsafePrivileged RuntimeDinDMode = "unsafe-privileged"
)

// RuntimeGPUMode describes how GPUs are exposed to Pods under a RuntimeClass.
type RuntimeGPUMode string

const (
	// RuntimeGPUModeNone indicates GPU passthrough is unsupported.
	RuntimeGPUModeNone RuntimeGPUMode = "none"
	// RuntimeGPUModeHostDevice injects host /dev/nvidia* and /dev/dri/* directly (runc, Sysbox).
	RuntimeGPUModeHostDevice RuntimeGPUMode = "host-device"
	// RuntimeGPUModeNVProxy proxies NVIDIA CUDA ioctls via gVisor Sentry (--nvproxy).
	RuntimeGPUModeNVProxy RuntimeGPUMode = "nvproxy"
	// RuntimeGPUModeVFIO passes a PCIe VFIO/mdev GPU into a microVM (Kata).
	RuntimeGPUModeVFIO RuntimeGPUMode = "vfio"
)

// RuntimeSPIFFETransport describes supported SPIFFE credential transports.
type RuntimeSPIFFETransport string

const (
	// RuntimeSPIFFETransportCSIOrPCR supports both csi.spiffe.io and PodCertificateRequest.
	RuntimeSPIFFETransportCSIOrPCR RuntimeSPIFFETransport = "csi-or-pcr"
	// RuntimeSPIFFETransportPCROnly requires PodCertificateRequest (microVMs cannot proxy host sockets).
	RuntimeSPIFFETransportPCROnly RuntimeSPIFFETransport = "pcr-only"
)

const (
	// GPUModeExtended requests GPUs via Kubernetes extended resources (default).
	GPUModeExtended = "extended"
	// GPUModeDRA requests GPUs via Kubernetes Dynamic Resource Allocation (ResourceClaimTemplate).
	GPUModeDRA = "dra"

	// DRADriverTypeHostDevice marks DRA drivers injecting host /dev/nvidia* devices (e.g. hami-dra).
	DRADriverTypeHostDevice = "host-device"
	// DRADriverTypeVFIO marks DRA drivers exposing VFIO/mdev PCIe devices for microVMs.
	DRADriverTypeVFIO = "vfio"
)

// GPUDRAConfig configures Kubernetes DRA GPU allocation when gpu.mode is "dra".
type GPUDRAConfig struct {
	DeviceClassName   string `json:"deviceClassName,omitempty"`
	DriverType        string `json:"driverType,omitempty"`
	MemoryCapacityKey string `json:"memoryCapacityKey,omitempty"`
	CoresCapacityKey  string `json:"coresCapacityKey,omitempty"`
}

// RuntimeProfileOverride allows operators to declare or override RuntimeClass
// capabilities and placement in rc-manager-config.
type RuntimeProfileOverride struct {
	HostUsers       *bool                  `json:"hostUsers,omitempty"`
	DinD            RuntimeDinDMode        `json:"dind,omitempty"`
	BlockVolumes    *bool                  `json:"blockVolumes,omitempty"`
	InPlaceResize   *bool                  `json:"inPlaceResize,omitempty"`
	GPU             RuntimeGPUMode         `json:"gpu,omitempty"`
	SPIFFETransport RuntimeSPIFFETransport `json:"spiffeTransport,omitempty"`
	LXCFS           *bool                  `json:"lxcfs,omitempty"`
	NodeSelector    map[string]string      `json:"nodeSelector,omitempty"`
	Tolerations     []corev1.Toleration    `json:"tolerations,omitempty"`
}

// RuntimeProfile is the fully resolved capability descriptor for one RuntimeClass.
type RuntimeProfile struct {
	HostUsers       *bool
	DinD            RuntimeDinDMode
	BlockVolumes    bool
	InPlaceResize   bool
	GPU             RuntimeGPUMode
	SPIFFETransport RuntimeSPIFFETransport
	LXCFS           bool
	NodeSelector    map[string]string
	Tolerations     []corev1.Toleration
}

// ResolveRuntimeProfile resolves the effective RuntimeProfile for runtimeClassName
// by combining built-in defaults with any matching overrides in managerConfig.RuntimeProfiles.
func ResolveRuntimeProfile(runtimeClassName string, overrides map[string]RuntimeProfileOverride) RuntimeProfile {
	name := strings.TrimSpace(runtimeClassName)
	profile := defaultRuntimeProfile(name)

	if len(overrides) == 0 {
		return profile
	}

	// Exact match takes precedence over glob patterns.
	if override, ok := overrides[name]; ok {
		return applyRuntimeProfileOverride(profile, override)
	}

	// Deterministic lexicographical order for glob patterns.
	patterns := make([]string, 0, len(overrides))
	for pattern := range overrides {
		patterns = append(patterns, pattern)
	}

	slices.Sort(patterns)

	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}

		matched, err := path.Match(pattern, name)
		if err == nil && matched {
			return applyRuntimeProfileOverride(profile, overrides[pattern])
		}
	}

	return profile
}

func defaultRuntimeProfile(runtimeClassName string) RuntimeProfile {
	lower := strings.ToLower(strings.TrimSpace(runtimeClassName))

	switch {
	case strings.HasPrefix(lower, "kata"):
		return RuntimeProfile{
			DinD:            RuntimeDinDModePrivileged,
			BlockVolumes:    true,
			InPlaceResize:   false,
			GPU:             RuntimeGPUModeVFIO,
			SPIFFETransport: RuntimeSPIFFETransportPCROnly,
			LXCFS:           false,
		}
	case strings.HasPrefix(lower, "sysbox"):
		return RuntimeProfile{
			HostUsers:       ptr.To(false),
			DinD:            RuntimeDinDModeUnprivileged,
			BlockVolumes:    false,
			InPlaceResize:   true,
			GPU:             RuntimeGPUModeHostDevice,
			SPIFFETransport: RuntimeSPIFFETransportCSIOrPCR,
			LXCFS:           false,
		}
	case strings.HasPrefix(lower, "gvisor"):
		return RuntimeProfile{
			DinD:            RuntimeDinDModeNone,
			BlockVolumes:    true,
			InPlaceResize:   true,
			GPU:             RuntimeGPUModeNVProxy,
			SPIFFETransport: RuntimeSPIFFETransportCSIOrPCR,
			LXCFS:           false,
		}
	default:
		return RuntimeProfile{
			DinD:            RuntimeDinDModeUnsafePrivileged,
			BlockVolumes:    true,
			InPlaceResize:   true,
			GPU:             RuntimeGPUModeHostDevice,
			SPIFFETransport: RuntimeSPIFFETransportCSIOrPCR,
			LXCFS:           true,
		}
	}
}

func applyRuntimeProfileOverride(base RuntimeProfile, override RuntimeProfileOverride) RuntimeProfile {
	if override.HostUsers != nil {
		base.HostUsers = ptr.To(*override.HostUsers)
	}

	if override.DinD != "" {
		base.DinD = override.DinD
	}

	if override.BlockVolumes != nil {
		base.BlockVolumes = *override.BlockVolumes
	}

	if override.InPlaceResize != nil {
		base.InPlaceResize = *override.InPlaceResize
	}

	if override.GPU != "" {
		base.GPU = override.GPU
	}

	if override.SPIFFETransport != "" {
		base.SPIFFETransport = override.SPIFFETransport
	}

	if override.LXCFS != nil {
		base.LXCFS = *override.LXCFS
	}

	if len(override.NodeSelector) > 0 {
		base.NodeSelector = maps.Clone(override.NodeSelector)
	}

	if len(override.Tolerations) > 0 {
		base.Tolerations = slices.Clone(override.Tolerations)
	}

	return base
}

func validateGPU(cfg GPUConfig, p *field.Path) field.ErrorList {
	var errs field.ErrorList

	mode := strings.TrimSpace(cfg.Mode)
	if mode != "" && mode != GPUModeExtended && mode != GPUModeDRA {
		errs = append(errs, field.NotSupported(p.Child("mode"), cfg.Mode, []string{GPUModeExtended, GPUModeDRA}))
	}

	if mode == GPUModeDRA {
		if cfg.DRA == nil || strings.TrimSpace(cfg.DRA.DeviceClassName) == "" {
			errs = append(errs, field.Required(p.Child("dra", "deviceClassName"), "must be set when gpu.mode is dra"))
		} else if dt := strings.TrimSpace(cfg.DRA.DriverType); dt != "" && dt != DRADriverTypeHostDevice && dt != DRADriverTypeVFIO {
			errs = append(errs, field.NotSupported(
				p.Child("dra", "driverType"),
				cfg.DRA.DriverType,
				[]string{DRADriverTypeHostDevice, DRADriverTypeVFIO},
			))
		}
	}

	return errs
}

func validateRuntimeProfiles(profiles map[string]RuntimeProfileOverride, p *field.Path) field.ErrorList {
	var errs field.ErrorList

	for pattern, override := range profiles {
		fld := p.Key(pattern)
		if pattern != "" {
			_, err := path.Match(pattern, "sample")
			if err != nil {
				errs = append(errs, field.Invalid(fld, pattern, fmt.Sprintf("invalid glob pattern: %v", err)))
			}
		}

		if override.DinD != "" {
			switch override.DinD {
			case RuntimeDinDModeNone, RuntimeDinDModeUnprivileged, RuntimeDinDModePrivileged, RuntimeDinDModeUnsafePrivileged:
			default:
				errs = append(errs, field.NotSupported(fld.Child("dind"), string(override.DinD), []string{
					string(RuntimeDinDModeNone),
					string(RuntimeDinDModeUnprivileged),
					string(RuntimeDinDModePrivileged),
					string(RuntimeDinDModeUnsafePrivileged),
				}))
			}
		}

		if override.GPU != "" {
			switch override.GPU {
			case RuntimeGPUModeNone, RuntimeGPUModeHostDevice, RuntimeGPUModeNVProxy, RuntimeGPUModeVFIO:
			default:
				errs = append(errs, field.NotSupported(fld.Child("gpu"), string(override.GPU), []string{
					string(RuntimeGPUModeNone),
					string(RuntimeGPUModeHostDevice),
					string(RuntimeGPUModeNVProxy),
					string(RuntimeGPUModeVFIO),
				}))
			}
		}

		if override.SPIFFETransport != "" {
			switch override.SPIFFETransport {
			case RuntimeSPIFFETransportCSIOrPCR, RuntimeSPIFFETransportPCROnly:
			default:
				errs = append(errs, field.NotSupported(fld.Child("spiffeTransport"), string(override.SPIFFETransport), []string{
					string(RuntimeSPIFFETransportCSIOrPCR),
					string(RuntimeSPIFFETransportPCROnly),
				}))
			}
		}
	}

	return errs
}

func cloneRuntimeProfiles(in map[string]RuntimeProfileOverride) map[string]RuntimeProfileOverride {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]RuntimeProfileOverride, len(in))
	for k, v := range in {
		out[k] = RuntimeProfileOverride{
			HostUsers:       clonePtr(v.HostUsers),
			DinD:            v.DinD,
			BlockVolumes:    clonePtr(v.BlockVolumes),
			InPlaceResize:   clonePtr(v.InPlaceResize),
			GPU:             v.GPU,
			SPIFFETransport: v.SPIFFETransport,
			LXCFS:           clonePtr(v.LXCFS),
			NodeSelector:    maps.Clone(v.NodeSelector),
			Tolerations:     slices.Clone(v.Tolerations),
		}
	}

	return out
}

func mergeRuntimeProfiles(dst *map[string]RuntimeProfileOverride, src map[string]RuntimeProfileOverride) {
	if len(src) == 0 {
		return
	}

	if *dst == nil {
		*dst = make(map[string]RuntimeProfileOverride, len(src))
	}

	for k, v := range src {
		(*dst)[k] = RuntimeProfileOverride{
			HostUsers:       clonePtr(v.HostUsers),
			DinD:            v.DinD,
			BlockVolumes:    clonePtr(v.BlockVolumes),
			InPlaceResize:   clonePtr(v.InPlaceResize),
			GPU:             v.GPU,
			SPIFFETransport: v.SPIFFETransport,
			LXCFS:           clonePtr(v.LXCFS),
			NodeSelector:    maps.Clone(v.NodeSelector),
			Tolerations:     slices.Clone(v.Tolerations),
		}
	}
}
