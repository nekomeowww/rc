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

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const gvisorClass = "gvisor"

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

		for _, class := range []string{gvisorClass, "runsc-nvproxy"} {
			def := runtimedef.ResolveDefault(class)
			assert.False(t, def.SupportsVolumeMode(corev1.PersistentVolumeBlock), class)
			assert.True(t, def.SupportsVolumeMode(corev1.PersistentVolumeFilesystem), class)
		}
	})

	t.Run("gvisor and runsc default to disabled DinD and nvproxy GPU", func(t *testing.T) {
		t.Parallel()

		for _, className := range []string{gvisorClass, "runsc-nvproxy"} {
			def := runtimedef.ResolveDefault(className)
			assert.NotNil(t, def.Capabilities.Docker.Disabled)
			assert.NotNil(t, def.Capabilities.Resources.GPU.NVProxy)
			assert.False(t, def.SupportsInPlaceResize())
		}
	})

	t.Run("every preset supports Worktree hot mounts", func(t *testing.T) {
		t.Parallel()

		for _, className := range []string{"", "sysbox-runc", "kata-qemu", gvisorClass, "runsc"} {
			def := runtimedef.ResolveDefault(className)
			assert.True(t, def.HotMountSupported(), className)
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

func BenchmarkResolveDefault(b *testing.B) {
	for b.Loop() {
		_ = runtimedef.ResolveDefault("sysbox-runc")
	}
}
