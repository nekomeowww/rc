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

package runtimedef_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestResolveDefault(t *testing.T) {
	t.Parallel()

	t.Run("sysbox defaults to unprivileged DinD, hostUsers=false, and host-device GPU", func(t *testing.T) {
		t.Parallel()

		def := runtimedef.ResolveDefault("sysbox-runc")
		require.NotNil(t, def.Pod)
		require.NotNil(t, def.Pod.HostUsers)
		assert.False(t, *def.Pod.HostUsers)
		assert.Equal(t, runtimedef.DockerModeUnprivileged, def.DockerMode())
		assert.Equal(t, runtimedef.GPUModeHostDevice, def.GPUMode())
		assert.Equal(t, runtimedef.ResizeModeRebuild, def.Capabilities.Resources.CPU.ResizeBehavior.Mode())
		assert.True(t, def.SupportsVolumeMode(corev1.PersistentVolumeFilesystem))
		assert.False(t, def.SupportsVolumeMode(corev1.PersistentVolumeBlock))
		assert.False(t, def.SupportsInPlaceResize())
		assert.NotNil(t, def.Capabilities.Resources.GPU.HostDevice)
		assert.True(t, def.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI))
		assert.True(t, def.SupportsSPIFFEMode(runtimedef.SPIFFEModePodCertificate))
		assert.False(t, def.LXCFSSupported())
	})

	t.Run("kata defaults to privileged DinD, block volumes, VFIO GPU, and PodCertificate-only SPIFFE", func(t *testing.T) {
		t.Parallel()

		def := runtimedef.ResolveDefault("kata-clh-runtime-rs")
		assert.Nil(t, def.Pod)
		assert.NotNil(t, def.Capabilities.Docker.Privileged)
		assert.True(t, def.SupportsVolumeMode(corev1.PersistentVolumeBlock))
		assert.False(t, def.SupportsInPlaceResize())
		assert.NotNil(t, def.Capabilities.Resources.GPU.VFIO)
		assert.False(t, def.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI))
		assert.True(t, def.SupportsSPIFFEMode(runtimedef.SPIFFEModePodCertificate))
		assert.False(t, def.LXCFSSupported())
	})

	// ROOT CAUSE:
	// The Block home sidecar needs bidirectional mount propagation. runsc
	// rejects rshared before the sidecar starts. Only offer Filesystem.
	t.Run("rejects Block homes on gVisor and runsc", func(t *testing.T) {
		t.Parallel()

		for _, class := range []string{"gvisor", "runsc-nvproxy"} {
			def := runtimedef.ResolveDefault(class)
			assert.False(t, def.SupportsVolumeMode(corev1.PersistentVolumeBlock), class)
			assert.True(t, def.SupportsVolumeMode(corev1.PersistentVolumeFilesystem), class)
		}
	})

	t.Run("gvisor and runsc default to disabled DinD and nvproxy GPU", func(t *testing.T) {
		t.Parallel()

		for _, className := range []string{"gvisor", "runsc-nvproxy"} {
			def := runtimedef.ResolveDefault(className)
			assert.NotNil(t, def.Capabilities.Docker.Disabled)
			assert.NotNil(t, def.Capabilities.Resources.GPU.NVProxy)
			assert.False(t, def.SupportsInPlaceResize())
		}
	})

	t.Run("default runc supports in-place resize and LXCFS", func(t *testing.T) {
		t.Parallel()

		def := runtimedef.ResolveDefault("")
		assert.NotNil(t, def.Capabilities.Docker.UnsafePrivileged)
		assert.True(t, def.SupportsInPlaceResize())
		assert.True(t, def.LXCFSSupported())
	})
}

const (
	testSysboxRuntimeKey     = "sysbox-runtime"
	testSysboxRuntimeRunning = "running"
)

func TestApplyOverride(t *testing.T) {
	t.Parallel()

	t.Run("replaces oneof unions cleanly and deep-copies Pod scheduling fields", func(t *testing.T) {
		t.Parallel()

		affinity := &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "runtime.example.com/sysbox",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"true"},
								},
							},
						},
					},
				},
			},
		}

		override := runtimedef.Definition{
			Pod: &runtimedef.PodRequirements{
				NodeSelector: map[string]string{testSysboxRuntimeKey: testSysboxRuntimeRunning},
				Affinity:     affinity,
				Tolerations:  []corev1.Toleration{{Key: "gpu", Operator: corev1.TolerationOpExists}},
			},
			Capabilities: &runtimedef.Capabilities{
				Resources: &runtimedef.ResourcesCapability{
					GPU:    runtimedef.NewGPUCapabilityDisabled(),
					CPU:    &runtimedef.ResourceResizeCapability{ResizeBehavior: runtimedef.NewResourceResizeBehaviorInPlace()},
					Memory: &runtimedef.ResourceResizeCapability{ResizeBehavior: runtimedef.NewResourceResizeBehaviorInPlace()},
				},
				Storage: &runtimedef.StorageCapability{
					Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem, corev1.PersistentVolumeBlock),
				},
			},
		}

		base := runtimedef.ResolveDefault("sysbox-runc")
		def := base.ApplyOverride(override)
		assert.NotNil(t, def.Capabilities.Docker.Unprivileged)
		assert.NotNil(t, def.Capabilities.Resources.GPU.Disabled)
		assert.Nil(t, def.Capabilities.Resources.GPU.HostDevice, "replacing oneof union must clear previous branch")
		assert.True(t, def.SupportsInPlaceResize())
		assert.True(t, def.SupportsVolumeMode(corev1.PersistentVolumeBlock))
		assert.Equal(t, map[string]string{testSysboxRuntimeKey: testSysboxRuntimeRunning}, def.Pod.NodeSelector)
		require.NotNil(t, def.Pod.Affinity)
		assert.Equal(t, affinity, def.Pod.Affinity)
		assert.NotSame(t, affinity, def.Pod.Affinity)
		require.Len(t, def.Pod.Tolerations, 1)

		def.Pod.NodeSelector[testSysboxRuntimeKey] = "mutated"
		assert.Equal(t, testSysboxRuntimeRunning, override.Pod.NodeSelector[testSysboxRuntimeKey])
	})

	t.Run("overrides bool pointer true with false and replaces SPIFFE mode list", func(t *testing.T) {
		t.Parallel()

		base := runtimedef.ResolveDefault("")
		assert.True(t, base.LXCFSSupported())
		assert.True(t, base.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI))

		def := base.ApplyOverride(runtimedef.Definition{
			Capabilities: &runtimedef.Capabilities{
				Trust: &runtimedef.TrustCapability{
					SPIFFE: runtimedef.NewSPIFFECapability(runtimedef.SPIFFEModePodCertificate),
				},
				Storage: &runtimedef.StorageCapability{
					LXCFS: runtimedef.NewToggleCapability(false),
				},
			},
		})
		assert.False(t, def.LXCFSSupported())
		assert.False(t, def.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI))
		assert.True(t, def.SupportsSPIFFEMode(runtimedef.SPIFFEModePodCertificate))
	})
}

func TestDefinitionValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts valid oneof and mode lists", func(t *testing.T) {
		t.Parallel()

		def := runtimedef.ResolveDefault("sysbox-runc")
		errs := def.Validate(field.NewPath("definition"))
		assert.Empty(t, errs)
	})

	t.Run("rejects multiple set oneof branches and invalid or duplicate modes", func(t *testing.T) {
		t.Parallel()

		def := runtimedef.Definition{
			Capabilities: &runtimedef.Capabilities{
				Docker: &runtimedef.DockerCapability{
					Disabled:     &runtimedef.DockerCapabilityDisabled{},
					Unprivileged: &runtimedef.DockerCapabilityUnprivileged{},
				},
				Trust: &runtimedef.TrustCapability{
					SPIFFE: &runtimedef.SPIFFECapability{
						Modes: []runtimedef.SPIFFEMode{
							runtimedef.SPIFFEModeCSI,
							runtimedef.SPIFFEModeCSI,
							"bogus",
						},
					},
				},
				Resources: &runtimedef.ResourcesCapability{
					GPU: &runtimedef.GPUCapability{
						HostDevice: &runtimedef.GPUCapabilityHostDevice{},
						VFIO:       &runtimedef.GPUCapabilityVFIO{},
					},
					CPU: &runtimedef.ResourceResizeCapability{
						ResizeBehavior: &runtimedef.ResourceResizeBehavior{
							InPlace: &runtimedef.ResourceResizeBehaviorInPlace{},
							Rebuild: &runtimedef.ResourceResizeBehaviorRebuild{},
						},
					},
				},
				Storage: &runtimedef.StorageCapability{
					Volume: &runtimedef.StorageVolumeCapability{
						Modes: []corev1.PersistentVolumeMode{
							corev1.PersistentVolumeFilesystem,
							corev1.PersistentVolumeFilesystem,
							"invalid-mode",
						},
					},
				},
			},
		}

		errs := def.Validate(field.NewPath("definition"))
		require.Len(t, errs, 7)
		assert.Equal(t, "definition.capabilities.docker", errs[0].Field)
		assert.Equal(t, field.ErrorTypeInvalid, errs[0].Type)
		assert.Equal(t, "definition.capabilities.trust.spiffe.modes[1]", errs[1].Field)
		assert.Equal(t, field.ErrorTypeDuplicate, errs[1].Type)
		assert.Equal(t, "definition.capabilities.trust.spiffe.modes[2]", errs[2].Field)
		assert.Equal(t, field.ErrorTypeNotSupported, errs[2].Type)
		assert.Equal(t, "definition.capabilities.resources.gpu", errs[3].Field)
		assert.Equal(t, field.ErrorTypeInvalid, errs[3].Type)
		assert.Equal(t, "definition.capabilities.resources.cpu.resizeBehavior", errs[4].Field)
		assert.Equal(t, field.ErrorTypeInvalid, errs[4].Type)
		assert.Equal(t, "definition.capabilities.storage.volume.modes[1]", errs[5].Field)
		assert.Equal(t, field.ErrorTypeDuplicate, errs[5].Type)
		assert.Equal(t, "definition.capabilities.storage.volume.modes[2]", errs[6].Field)
		assert.Equal(t, field.ErrorTypeNotSupported, errs[6].Type)
	})

	t.Run("nil receivers and empty overrides are safe no-ops", func(t *testing.T) {
		t.Parallel()

		var nilDef *runtimedef.Definition
		assert.Equal(t, runtimedef.DockerModeUnset, nilDef.DockerMode())
		assert.Equal(t, runtimedef.GPUModeUnset, nilDef.GPUMode())
		assert.Empty(t, nilDef.Validate(field.NewPath("definition")))
		assert.False(t, nilDef.SupportsVolumeMode(corev1.PersistentVolumeBlock))
		_, ok := nilDef.SelectFallbackVolumeMode()
		assert.False(t, ok)
		assert.False(t, nilDef.SupportsSPIFFEMode(runtimedef.SPIFFEModeCSI))
		assert.False(t, nilDef.SupportsInPlaceResize())
		assert.False(t, nilDef.LXCFSSupported())

		base := runtimedef.ResolveDefault("  Sysbox-Runc  ")
		same := base.ApplyOverride(runtimedef.Definition{
			Pod: new(runtimedef.PodRequirements),
			Capabilities: &runtimedef.Capabilities{
				Docker: new(runtimedef.DockerCapability),
				Resources: &runtimedef.ResourcesCapability{
					CPU:    new(runtimedef.ResourceResizeCapability),
					Memory: &runtimedef.ResourceResizeCapability{ResizeBehavior: new(runtimedef.ResourceResizeBehavior)},
				},
			},
		})
		assert.Equal(t, base, same)
	})

	t.Run("selects Filesystem fallback when supported, otherwise first advertised mode", func(t *testing.T) {
		t.Parallel()

		both := &runtimedef.Definition{
			Capabilities: &runtimedef.Capabilities{
				Storage: &runtimedef.StorageCapability{
					Volume: runtimedef.NewStorageVolumeCapability(
						corev1.PersistentVolumeBlock,
						corev1.PersistentVolumeFilesystem,
					),
				},
			},
		}
		mode, ok := both.SelectFallbackVolumeMode()
		assert.True(t, ok)
		assert.Equal(t, corev1.PersistentVolumeFilesystem, mode)

		blockOnly := &runtimedef.Definition{
			Capabilities: &runtimedef.Capabilities{
				Storage: &runtimedef.StorageCapability{
					Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeBlock),
				},
			},
		}
		mode, ok = blockOnly.SelectFallbackVolumeMode()
		assert.True(t, ok)
		assert.Equal(t, corev1.PersistentVolumeBlock, mode)

		empty := &runtimedef.Definition{
			Capabilities: &runtimedef.Capabilities{
				Storage: &runtimedef.StorageCapability{
					Volume: runtimedef.NewStorageVolumeCapability(),
				},
			},
		}
		mode, ok = empty.SelectFallbackVolumeMode()
		assert.False(t, ok)
		assert.Empty(t, mode)
	})
}

func BenchmarkResolveDefault(b *testing.B) {
	for b.Loop() {
		_ = runtimedef.ResolveDefault("sysbox-runc")
	}
}

func BenchmarkApplyOverride(b *testing.B) {
	base := runtimedef.ResolveDefault("sysbox-runc")
	override := runtimedef.Definition{
		Pod: &runtimedef.PodRequirements{
			NodeSelector: map[string]string{testSysboxRuntimeKey: testSysboxRuntimeRunning},
		},
		Capabilities: &runtimedef.Capabilities{
			Resources: &runtimedef.ResourcesCapability{
				CPU:    &runtimedef.ResourceResizeCapability{ResizeBehavior: runtimedef.NewResourceResizeBehaviorInPlace()},
				Memory: &runtimedef.ResourceResizeCapability{ResizeBehavior: runtimedef.NewResourceResizeBehaviorInPlace()},
			},
		},
	}

	for b.Loop() {
		_ = base.ApplyOverride(override)
	}
}
