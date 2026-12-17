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

package nvidia

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"
	"tags.cncf.io/container-device-interface/specs-go"
)

func TestEnsureSpec(t *testing.T) {
	t.Parallel()

	t.Run("skips when no NVIDIA GPU device exists", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		out := filepath.Join(root, "etc/cdi/nvidia.yaml")

		written, err := EnsureSpec(root, out, nil)
		require.NoError(t, err)
		assert.False(t, written)

		_, statErr := os.Stat(out)
		assert.True(t, os.IsNotExist(statErr))
	})

	t.Run("generates valid CDI spec for non-zero GPU index, filters directories, and propagates HAMi rw+rbind", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()

		files := []string{
			"dev/nvidia1",
			"dev/nvidiactl",
			"dev/dri/renderD128",
			"usr/bin/nvidia-smi",
			"usr/lib/aarch64-linux-gnu/libcuda.so.1",
			"usr/share/glvnd/egl_vendor.d/10_nvidia.json",
			"etc/vulkan/icd.d/nvidia_icd.json",
			"usr/local/vgpu/libvgpu.so",
			"etc/ld.so.preload",
		}
		for _, rel := range files {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte("stub"), 0o644))
		}

		// Directories inside /dev/dri and /dev/nvidia-caps must be filtered out.
		require.NoError(t, os.MkdirAll(filepath.Join(root, "dev/dri/by-path"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "dev/nvidia-caps"), 0o755))

		out := filepath.Join(root, "etc/cdi/nvidia.yaml")
		// An existing 0-byte file must be overwritten.
		require.NoError(t, os.MkdirAll(filepath.Dir(out), 0o755))
		require.NoError(t, os.WriteFile(out, nil, 0o644))

		env := []string{
			"PATH=/usr/bin",
			"CUDA_DEVICE_MEMORY_LIMIT_0=2048m",
			"CUDA_DEVICE_SM_LIMIT_0=25",
			"NVIDIA_VISIBLE_DEVICES=GPU-abc",
		}

		written, err := EnsureSpec(root, out, env)
		require.NoError(t, err)
		assert.True(t, written)

		raw, err := os.ReadFile(out)
		require.NoError(t, err)

		var spec specs.Spec
		require.NoError(t, yaml.UnmarshalStrict(raw, &spec))
		assert.Equal(t, specs.CurrentVersion, spec.Version)
		assert.Equal(t, "nvidia.com/gpu", spec.Kind)
		require.Len(t, spec.Devices, 1)

		edits := spec.Devices[0].ContainerEdits
		assert.Equal(t, []string{
			"CUDA_DEVICE_MEMORY_LIMIT_0=2048m",
			"CUDA_DEVICE_SM_LIMIT_0=25",
			"NVIDIA_VISIBLE_DEVICES=GPU-abc",
		}, edits.Env)

		devicePaths := make([]string, 0, len(edits.DeviceNodes))
		for _, node := range edits.DeviceNodes {
			devicePaths = append(devicePaths, node.Path)
			assert.Equal(t, "rw", node.Permissions)
		}

		assert.Equal(t, []string{"/dev/nvidia1", "/dev/nvidiactl", "/dev/dri/renderD128"}, devicePaths)

		mountsByPath := make(map[string][]string, len(edits.Mounts))
		for _, m := range edits.Mounts {
			mountsByPath[m.ContainerPath] = m.Options
		}

		assert.Equal(t, roBindMountOptions, mountsByPath["/usr/bin/nvidia-smi"])
		assert.Equal(t, roBindMountOptions, mountsByPath["/usr/lib/aarch64-linux-gnu/libcuda.so.1"])
		assert.Equal(t, roBindMountOptions, mountsByPath["/usr/share/glvnd/egl_vendor.d/10_nvidia.json"])
		assert.Equal(t, roBindMountOptions, mountsByPath["/etc/vulkan/icd.d/nvidia_icd.json"])
		assert.Equal(t, rwRecursiveBindMountOptions, mountsByPath["/usr/local/vgpu"])
		assert.Equal(t, roBindMountOptions, mountsByPath["/etc/ld.so.preload"])

		// Second call must not overwrite an existing non-empty file.
		writtenAgain, err := EnsureSpec(root, out, env)
		require.NoError(t, err)
		assert.False(t, writtenAgain)
	})

	t.Run("excludes KMS card nodes and omits HAMi preload when vgpu dir is absent", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		for _, rel := range []string{
			"dev/nvidia0",
			"dev/dri/card0",
			"dev/dri/renderD128",
			"etc/ld.so.preload",
		} {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte("x"), 0o644))
		}

		spec, ok := Discover(root, nil)
		require.True(t, ok)
		require.Len(t, spec.Devices, 1)

		edits := spec.Devices[0].ContainerEdits

		devicePaths := make([]string, 0, len(edits.DeviceNodes))
		for _, node := range edits.DeviceNodes {
			devicePaths = append(devicePaths, node.Path)
		}

		assert.Contains(t, devicePaths, "/dev/nvidia0")
		assert.Contains(t, devicePaths, "/dev/dri/renderD128")
		assert.NotContains(t, devicePaths, "/dev/dri/card0", "host KMS card node must not be exposed")
		assert.Empty(t, edits.Mounts, "ld.so.preload must not be mounted without /usr/local/vgpu")
	})

	t.Run("mounts HAMi vgpu dir without ld.so.preload when preload file is absent", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		for _, rel := range []string{
			"dev/nvidia0",
			"usr/local/vgpu/libvgpu.so",
		} {
			full := filepath.Join(root, rel)
			require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
			require.NoError(t, os.WriteFile(full, []byte("x"), 0o644))
		}

		mounts := appendHAMiMounts(root, nil)
		require.Len(t, mounts, 1)
		assert.Equal(t, hamiVGPUDir, mounts[0].ContainerPath)
		assert.Equal(t, rwRecursiveBindMountOptions, mounts[0].Options)
	})

	t.Run("skips broken symlinks in driver library directories", func(t *testing.T) {
		t.Parallel()

		if runtime.GOOS == "windows" {
			t.Skip("symlink creation requires elevated privileges on Windows")
		}

		root := t.TempDir()
		libDir := filepath.Join(root, "usr/lib/x86_64-linux-gnu")
		require.NoError(t, os.MkdirAll(libDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(libDir, "libcuda.so.1"), []byte("ok"), 0o644))
		require.NoError(t, os.Symlink("/nonexistent/libcuda.so.999", filepath.Join(libDir, "libcuda.so.broken")))

		libs := collectMatchingPaths(root, driverLibMountPatterns())
		assert.Equal(t, []string{"/usr/lib/x86_64-linux-gnu/libcuda.so.1"}, libs)
	})

	t.Run("filters and sorts GPU env variables deterministically", func(t *testing.T) {
		t.Parallel()

		got := collectGPUEnv([]string{
			"CUDA_HOME=/usr/local/cuda",
			"NVIDIA_VISIBLE_DEVICES=0",
			"CUDA_DEVICE_SM_LIMIT_0=50",
			"CUDA_DEVICE_MEMORY_LIMIT_0=4096m",
			"NVIDIA_DRIVER_CAPABILITIES=compute",
			"",
		})
		assert.Equal(t, []string{
			"CUDA_DEVICE_MEMORY_LIMIT_0=4096m",
			"CUDA_DEVICE_SM_LIMIT_0=50",
			"NVIDIA_VISIBLE_DEVICES=0",
		}, got)
	})

	t.Run("returns error when output path parent is a regular file", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		gpuNode := filepath.Join(root, "dev", "nvidia0")
		require.NoError(t, os.MkdirAll(filepath.Dir(gpuNode), 0o755))
		require.NoError(t, os.WriteFile(gpuNode, nil, 0o644))

		blockingFile := filepath.Join(root, "not-a-dir")
		require.NoError(t, os.WriteFile(blockingFile, []byte("x"), 0o644))

		written, err := EnsureSpec(root, filepath.Join(blockingFile, "nvidia.yaml"), nil)
		require.Error(t, err)
		assert.False(t, written)
	})
}
