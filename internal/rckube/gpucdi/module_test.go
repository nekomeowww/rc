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

package gpucdi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/rckube/module/moduletest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestModule(t *testing.T) {
	t.Parallel()

	newModule := func(t *testing.T, mode runtimedef.GPUMode) (*Module, string) {
		t.Helper()

		output := filepath.Join(t.TempDir(), "cdi", "nvidia.yaml")
		m, err := NewModule()(NewModuleParams{Mode: mode, OutputPath: output})
		require.NoError(t, err)

		return m, output
	}

	t.Run("writes the spec for the probed GPU nodes", func(t *testing.T) {
		t.Parallel()

		m, output := newModule(t, runtimedef.GPUModeHostDevice)
		pod := moduletest.NewPod(t).NVIDIA()

		_, err := m.Probe(t.Context(), pod.Host())
		require.NoError(t, err)
		require.NoError(t, m.Start(t.Context()))

		spec, err := os.ReadFile(output)
		require.NoError(t, err)
		assert.Contains(t, string(spec), "/dev/nvidia0")
	})

	t.Run("reports the GPU claim missing without device nodes", func(t *testing.T) {
		t.Parallel()

		m, output := newModule(t, runtimedef.GPUModeNVProxy)

		_, err := m.Probe(t.Context(), moduletest.NewPod(t).Host())

		var missingErr *module.CapabilityMissingError
		require.ErrorAs(t, err, &missingErr)
		assert.Equal(t, "capabilities.resources.gpu.nvproxy: no /dev/nvidia[0-9]* device node", err.Error())
		assert.NoFileExists(t, output)
	})

	t.Run("fails the start when the device nodes went away", func(t *testing.T) {
		t.Parallel()

		m, output := newModule(t, runtimedef.GPUModeHostDevice)
		pod := moduletest.NewPod(t).NVIDIA()

		_, err := m.Probe(t.Context(), pod.Host())
		require.NoError(t, err)
		require.NoError(t, os.Remove(filepath.Join(pod.Root, "dev", "nvidia0")))

		require.ErrorContains(t, m.Start(t.Context()), "no /dev/nvidia[0-9]* device node")
		assert.NoFileExists(t, output)
	})

	t.Run("rejects a mode without a capability path", func(t *testing.T) {
		t.Parallel()

		_, err := NewModule()(NewModuleParams{Mode: runtimedef.GPUModeDisabled})
		require.ErrorContains(t, err, `GPU mode "Disabled"`)
	})
}
