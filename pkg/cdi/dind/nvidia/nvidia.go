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

// Package nvidia discovers NVIDIA GPU devices, driver libraries, and HAMi vGPU
// enforcement files inside a Docker-in-Docker sidecar and renders a CNCF
// Container Device Interface (CDI) specification for nested containers.
package nvidia

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/renameio/v2/maybe"
	"github.com/samber/lo"
	"sigs.k8s.io/yaml"
	"tags.cncf.io/container-device-interface/specs-go"
)

// DefaultOutputPath is the standard CDI spec directory read by Docker/containerd.
// Reference: https://github.com/cncf-tags/container-device-interface/blob/v1.1.1/SPEC.md#spec-generation
const DefaultOutputPath = "/etc/cdi/nvidia.yaml"

const (
	// Reference: https://github.com/cncf-tags/container-device-interface/blob/v1.1.1/SPEC.md
	cdiSpecVersion = specs.CurrentVersion
	nvidiaKind     = "nvidia.com/gpu"
	allDeviceName  = "all"

	// Source: https://github.com/Project-HAMi/HAMi-core/blob/v2.6.0/src/multiprocess/multiprocess_memory_limit.c
	// NOTICE: HAMi DRA injects libvgpu.so and the shared claim cache as
	// sub-mounts beneath /usr/local/vgpu, and libvgpu.so writes to the shared
	// cache file across processes. Use rw+rbind so sub-mounts propagate into
	// nested containers instead of empty placeholder files.
	hamiVGPUDir         = "/usr/local/vgpu"
	hamiPreloadFile     = "/etc/ld.so.preload"
	hamiEnvPrefix       = "CUDA_DEVICE_"
	nvidiaVisibleEnvKey = "NVIDIA_VISIBLE_DEVICES="
)

// Sources:
//   - NVIDIA device nodes & compute libs/CLI:
//     https://github.com/NVIDIA/nvidia-container-toolkit/blob/v1.17.5/internal/discover/char_devices.go
//     https://github.com/NVIDIA/nvidia-container-toolkit/blob/v1.17.5/internal/discover/mounts.go
//   - EGL/Vulkan/GLVND graphics libs & ICD manifests:
//     https://github.com/NVIDIA/nvidia-container-toolkit/blob/v1.17.5/internal/discover/graphics.go
var (
	deviceNodePatterns = []string{
		"dev/nvidia*",
		"dev/dri/renderD*",
	}

	driverLibDirs = []string{
		"usr/lib/x86_64-linux-gnu",
		"usr/lib/aarch64-linux-gnu",
		"usr/lib64",
	}

	driverLibGlobs = []string{
		"libcuda.so*",
		"libnvidia-ml.so*",
		"libnvidia-ptxjitcompiler.so*",
		"libnvidia-nvvm.so*",
		"libnvidia-opencl.so*",
		"libGLX_nvidia.so*",
		"libEGL_nvidia.so*",
		"libGLESv2_nvidia.so*",
	}

	cliMountPatterns = []string{
		"usr/bin/nvidia-smi",
	}

	icdMountPatterns = []string{
		"usr/share/glvnd/egl_vendor.d/10_nvidia.json",
		"etc/vulkan/icd.d/nvidia_icd.json",
	}

	roBindMountOptions          = []string{"ro", "nosuid", "nodev", "bind"}
	rwRecursiveBindMountOptions = []string{"rw", "nosuid", "nodev", "rbind"}
)

// EnsureSpec discovers GPU devices under rootDir and atomically writes a CDI
// spec to outputPath when at least one NVIDIA GPU device node is present and
// outputPath does not already contain a non-empty file.
func EnsureSpec(rootDir, outputPath string, environ []string) (bool, error) {
	info, err := os.Stat(outputPath)
	if err == nil && info.Size() > 0 {
		return false, nil
	}

	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("stat CDI spec %s: %w", outputPath, err)
	}

	spec, ok := Discover(rootDir, environ)
	if !ok {
		return false, nil
	}

	data, err := yaml.Marshal(spec)
	if err != nil {
		return false, fmt.Errorf("marshal CDI spec: %w", err)
	}

	dir := filepath.Dir(outputPath)

	err = os.MkdirAll(dir, 0o755)
	if err != nil {
		return false, fmt.Errorf("create CDI directory %s: %w", dir, err)
	}

	err = maybe.WriteFile(outputPath, data, 0o644)
	if err != nil {
		return false, fmt.Errorf("write CDI spec %s: %w", outputPath, err)
	}

	return true, nil
}

// Discover inspects rootDir and environ and returns a CNCF CDI Spec describing
// all discovered NVIDIA GPU device nodes, driver mounts, and HAMi vGPU bindings.
// It returns (nil, false) when no /dev/nvidia[0-9]* device node is present.
func Discover(rootDir string, environ []string) (*specs.Spec, bool) {
	gpuNodes, _ := filepath.Glob(filepath.Join(rootDir, "dev/nvidia[0-9]*"))
	if len(gpuNodes) == 0 {
		return nil, false
	}

	devicePaths := collectMatchingPaths(rootDir, deviceNodePatterns)
	devices := lo.Map(devicePaths, func(path string, _ int) *specs.DeviceNode {
		return &specs.DeviceNode{
			Path:        path,
			Permissions: "rw",
		}
	})

	mountPatterns := slices.Concat(cliMountPatterns, driverLibMountPatterns(), icdMountPatterns)
	mountPaths := collectMatchingPaths(rootDir, mountPatterns)
	mounts := lo.Map(mountPaths, func(path string, _ int) *specs.Mount {
		return &specs.Mount{
			HostPath:      path,
			ContainerPath: path,
			Options:       slices.Clone(roBindMountOptions),
		}
	})

	mounts = appendHAMiMounts(rootDir, mounts)
	envs := collectGPUEnv(environ)

	return &specs.Spec{
		Version: cdiSpecVersion,
		Kind:    nvidiaKind,
		Devices: []specs.Device{
			{
				Name: allDeviceName,
				ContainerEdits: specs.ContainerEdits{
					Env:         envs,
					DeviceNodes: devices,
					Mounts:      mounts,
				},
			},
		},
	}, true
}

func driverLibMountPatterns() []string {
	patterns := make([]string, 0, len(driverLibDirs)*len(driverLibGlobs))

	for _, libDir := range driverLibDirs {
		for _, libGlob := range driverLibGlobs {
			patterns = append(patterns, filepath.Join(libDir, libGlob))
		}
	}

	return patterns
}

func collectMatchingPaths(rootDir string, patterns []string) []string {
	var paths []string

	for _, pattern := range patterns {
		matches, _ := filepath.Glob(filepath.Join(rootDir, pattern))
		slices.Sort(matches)

		for _, full := range matches {
			stat, err := os.Stat(full)
			if err != nil || stat.IsDir() {
				continue
			}

			rel, err := filepath.Rel(rootDir, full)
			if err != nil {
				continue
			}

			paths = append(paths, "/"+filepath.ToSlash(rel))
		}
	}

	return lo.Uniq(paths)
}

func appendHAMiMounts(rootDir string, mounts []*specs.Mount) []*specs.Mount {
	_, err := os.Stat(filepath.Join(rootDir, strings.TrimPrefix(hamiVGPUDir, "/")))
	if err != nil {
		return mounts
	}

	mounts = append(mounts, &specs.Mount{
		HostPath:      hamiVGPUDir,
		ContainerPath: hamiVGPUDir,
		Options:       slices.Clone(rwRecursiveBindMountOptions),
	})

	_, preloadErr := os.Stat(filepath.Join(rootDir, strings.TrimPrefix(hamiPreloadFile, "/")))
	if preloadErr == nil {
		mounts = append(mounts, &specs.Mount{
			HostPath:      hamiPreloadFile,
			ContainerPath: hamiPreloadFile,
			Options:       slices.Clone(roBindMountOptions),
		})
	}

	return mounts
}

func collectGPUEnv(environ []string) []string {
	envs := lo.Filter(environ, func(entry string, _ int) bool {
		return strings.HasPrefix(entry, hamiEnvPrefix) || strings.HasPrefix(entry, nvidiaVisibleEnvKey)
	})
	slices.Sort(envs)

	return envs
}
