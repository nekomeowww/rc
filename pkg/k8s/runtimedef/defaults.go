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

package runtimedef

import (
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
)

// +kubebuilder:object:generate=false
type runtimePreset struct {
	prefixes []string
	build    func() Definition
}

// Built-in runtime presets ordered by specificity.
//
// Reference:
//   - Sysbox user-namespace unprivileged DinD & hostUsers=false:
//     https://github.com/nestybox/sysbox/blob/v0.6.7/docs/user-guide/k8s.md
//   - Kata Containers VM isolation & VFIO GPU passthrough:
//     https://github.com/kata-containers/kata-containers/blob/3.16.0/docs/how-to/how-to-use-k8s-with-kata-containers.md
//   - gVisor nvproxy GPU support:
//     https://github.com/google/gvisor/blob/release-20250407.0/g3doc/user_guide/gpu.md
//   - Worktree hot mounts on runc, Sysbox, gVisor, and Kata (HotMount):
//     docs/adr/0018-hot-mount-worktrees-through-a-node-plugin.md, "Runtimes"
var defaultRuntimePresets = []runtimePreset{
	{
		prefixes: []string{"sysbox"},
		build: func() Definition {
			return Definition{
				Pod: &PodRequirements{
					HostUsers: lo.ToPtr(false),
				},
				Capabilities: &Capabilities{
					Docker: NewDockerCapabilityUnprivileged(),
					Trust: &TrustCapability{
						SPIFFE: NewSPIFFECapability(SPIFFEModeCSI, SPIFFEModePodCertificate),
					},
					Resources: &ResourcesCapability{
						GPU:    NewGPUCapabilityHostDevice(),
						CPU:    &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorRebuild()},
						Memory: &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorRebuild()},
					},
					Storage: &StorageCapability{
						Volume:   NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem),
						LXCFS:    NewToggleCapability(false),
						HotMount: NewToggleCapability(true),
					},
				},
			}
		},
	},
	{
		prefixes: []string{"kata"},
		build: func() Definition {
			return Definition{
				Capabilities: &Capabilities{
					Docker: NewDockerCapabilityPrivileged(),
					Trust: &TrustCapability{
						SPIFFE: NewSPIFFECapability(SPIFFEModePodCertificate),
					},
					Resources: &ResourcesCapability{
						GPU:    NewGPUCapabilityVFIO(),
						CPU:    &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorRebuild()},
						Memory: &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorRebuild()},
					},
					Storage: &StorageCapability{
						Volume:   NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem, corev1.PersistentVolumeBlock),
						LXCFS:    NewToggleCapability(false),
						HotMount: NewToggleCapability(true),
					},
				},
			}
		},
	},
	{
		prefixes: []string{"gvisor", "runsc"},
		build: func() Definition {
			return Definition{
				Capabilities: &Capabilities{
					Docker: NewDockerCapabilityDisabled(),
					Trust: &TrustCapability{
						SPIFFE: NewSPIFFECapability(SPIFFEModeCSI, SPIFFEModePodCertificate),
					},
					Resources: &ResourcesCapability{
						GPU:    NewGPUCapabilityNVProxy(),
						CPU:    &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorRebuild()},
						Memory: &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorRebuild()},
					},
					Storage: &StorageCapability{
						Volume:   NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem),
						LXCFS:    NewToggleCapability(false),
						HotMount: NewToggleCapability(true),
					},
				},
			}
		},
	},
}

// ResolveDefault infers the built-in capability Definition for runtimeClassName.
func ResolveDefault(runtimeClassName string) Definition {
	className := strings.ToLower(strings.TrimSpace(runtimeClassName))

	for _, preset := range defaultRuntimePresets {
		for _, prefix := range preset.prefixes {
			if strings.HasPrefix(className, prefix) {
				return preset.build()
			}
		}
	}

	return Definition{
		Capabilities: &Capabilities{
			Docker: NewDockerCapabilityUnsafePrivileged(),
			Trust: &TrustCapability{
				SPIFFE: NewSPIFFECapability(SPIFFEModeCSI, SPIFFEModePodCertificate),
			},
			Resources: &ResourcesCapability{
				GPU:    NewGPUCapabilityHostDevice(),
				CPU:    &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorInPlace()},
				Memory: &ResourceResizeCapability{ResizeBehavior: NewResourceResizeBehaviorInPlace()},
			},
			Storage: &StorageCapability{
				Volume:   NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem, corev1.PersistentVolumeBlock),
				LXCFS:    NewToggleCapability(true),
				HotMount: NewToggleCapability(true),
			},
		},
	}
}
