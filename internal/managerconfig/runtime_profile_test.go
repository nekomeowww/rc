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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveRuntimeProfile(t *testing.T) {
	t.Parallel()

	t.Run("built-in defaults for kata, sysbox, gvisor, and runc", func(t *testing.T) {
		t.Parallel()

		kata := ResolveRuntimeProfile("kata-clh-runtime-rs", nil)
		assert.Equal(t, RuntimeDinDModePrivileged, kata.DinD)
		assert.True(t, kata.BlockVolumes)
		assert.False(t, kata.InPlaceResize)
		assert.Equal(t, RuntimeGPUModeVFIO, kata.GPU)
		assert.Equal(t, RuntimeSPIFFETransportPCROnly, kata.SPIFFETransport)
		assert.False(t, kata.LXCFS)

		sysbox := ResolveRuntimeProfile("sysbox-runc", nil)
		require.NotNil(t, sysbox.HostUsers)
		assert.False(t, *sysbox.HostUsers)
		assert.Equal(t, RuntimeDinDModeUnprivileged, sysbox.DinD)
		assert.False(t, sysbox.BlockVolumes)
		assert.True(t, sysbox.InPlaceResize)
		assert.Equal(t, RuntimeGPUModeHostDevice, sysbox.GPU)
		assert.Equal(t, RuntimeSPIFFETransportCSIOrPCR, sysbox.SPIFFETransport)
		assert.False(t, sysbox.LXCFS)

		gvisor := ResolveRuntimeProfile("gvisor", nil)
		assert.Equal(t, RuntimeDinDModeNone, gvisor.DinD)
		assert.True(t, gvisor.InPlaceResize)
		assert.Equal(t, RuntimeGPUModeNVProxy, gvisor.GPU)

		runc := ResolveRuntimeProfile("", nil)
		assert.Equal(t, RuntimeDinDModeUnsafePrivileged, runc.DinD)
		assert.True(t, runc.LXCFS)
	})

	t.Run("applies exact and glob overrides from managerConfig", func(t *testing.T) {
		t.Parallel()

		overrides := map[string]RuntimeProfileOverride{
			"gvisor*": {
				GPU: RuntimeGPUModeNone,
			},
			"custom-microvm": {
				DinD:            RuntimeDinDModePrivileged,
				SPIFFETransport: RuntimeSPIFFETransportPCROnly,
			},
		}

		gv := ResolveRuntimeProfile("gvisor-spike", overrides)
		assert.Equal(t, RuntimeGPUModeNone, gv.GPU)

		custom := ResolveRuntimeProfile("custom-microvm", overrides)
		assert.Equal(t, RuntimeDinDModePrivileged, custom.DinD)
		assert.Equal(t, RuntimeSPIFFETransportPCROnly, custom.SPIFFETransport)
	})
}

func TestValidateGPUAndCELWorkspaceFlags(t *testing.T) {
	t.Parallel()

	t.Run("accepts valid DRA GPU config and CEL workspace.hasGPU routing", func(t *testing.T) {
		t.Parallel()

		raw := `
apiVersion: config.rc.ayaka.io/v1alpha1
gpu:
  mode: dra
  dra:
    deviceClassName: hami-core-gpu.project-hami.io
    driverType: host-device
defaults:
  rules:
    - name: route-gpu-to-sysbox
      when: "workspace.hasGPU || workspace.hasResourceClaims"
      workspace:
        runtimeClassName: sysbox-runc
        storage:
          volumeMode: Filesystem
`
		decoded, err := DecodeYAML([]byte(raw))
		require.NoError(t, err)

		cfg := Merge(DefaultConfig(), decoded)
		require.Empty(t, cfg.Validate())
		assert.Equal(t, GPUModeDRA, cfg.GPU.Mode)
		require.NotNil(t, cfg.GPU.DRA)
		assert.Equal(t, "hami-core-gpu.project-hami.io", cfg.GPU.DRA.DeviceClassName)

		wsDefaults, _ := cfg.Defaults.ResolveWorkspace(EvalContext{
			Namespace: "dev",
			Name:      "gpu-ws",
			HasGPU:    true,
		})
		assert.Equal(t, "sysbox-runc", wsDefaults.RuntimeClassName)
		assert.Equal(t, "Filesystem", wsDefaults.Storage.VolumeMode)
	})

	t.Run("rejects gpu.mode=dra without deviceClassName", func(t *testing.T) {
		t.Parallel()

		raw := `
apiVersion: config.rc.ayaka.io/v1alpha1
gpu:
  mode: dra
`
		decoded, err := DecodeYAML([]byte(raw))
		require.NoError(t, err)

		cfg := Merge(DefaultConfig(), decoded)
		require.NotEmpty(t, cfg.Validate())
	})
}
