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

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnsureDockerGPUCDISpec(t *testing.T) {
	t.Parallel()

	t.Run("skips when /dev/nvidia0 is absent", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		out := filepath.Join(root, "etc/cdi/nvidia.yaml")

		wrote, err := ensureDockerGPUCDISpec(root, out, nil)
		require.NoError(t, err)
		assert.False(t, wrote)

		_, statErr := os.Stat(out)
		assert.True(t, os.IsNotExist(statErr))
	})

	t.Run("generates CDI spec with HAMi enforcement when /usr/local/vgpu exists", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		for _, rel := range []string{
			"dev/nvidia0",
			"dev/nvidiactl",
			"dev/dri/renderD128",
			"usr/bin/nvidia-smi",
			"usr/lib/x86_64-linux-gnu/libcuda.so.1",
			"usr/local/vgpu/libvgpu.so",
			"etc/ld.so.preload",
		} {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte("stub"), 0o644))
		}

		out := filepath.Join(root, "etc/cdi/nvidia.yaml")
		wrote, err := ensureDockerGPUCDISpec(root, out, []string{
			"PATH=/usr/bin",
			"CUDA_DEVICE_MEMORY_LIMIT_0=2048m",
			"CUDA_DEVICE_SM_LIMIT_0=25",
		})
		require.NoError(t, err)
		assert.True(t, wrote)

		raw, err := os.ReadFile(out)
		require.NoError(t, err)

		content := string(raw)
		assert.Contains(t, content, "kind: nvidia.com/gpu")
		assert.Contains(t, content, "/dev/nvidia0")
		assert.Contains(t, content, "/dev/dri/renderD128")
		assert.Contains(t, content, "/usr/local/vgpu")
		assert.Contains(t, content, "/etc/ld.so.preload")
		assert.Contains(t, content, "CUDA_DEVICE_MEMORY_LIMIT_0=2048m")
		assert.Contains(t, content, "CUDA_DEVICE_SM_LIMIT_0=25")
		assert.NotContains(t, content, "PATH=/usr/bin")
	})

	t.Run("preserves existing non-empty CDI spec", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "dev"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "dev/nvidia0"), []byte("dev"), 0o644))

		out := filepath.Join(root, "etc/cdi/nvidia.yaml")
		require.NoError(t, os.MkdirAll(filepath.Dir(out), 0o755))
		require.NoError(t, os.WriteFile(out, []byte("custom-cdi"), 0o644))

		wrote, err := ensureDockerGPUCDISpec(root, out, nil)
		require.NoError(t, err)
		assert.False(t, wrote)

		raw, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Equal(t, "custom-cdi", string(raw))
	})
}
