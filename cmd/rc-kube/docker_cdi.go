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
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const defaultNVIDIACDISpecPath = "/etc/cdi/nvidia.yaml"

type cdiSpec struct {
	CDIVersion     string            `json:"cdiVersion"`
	Kind           string            `json:"kind"`
	Devices        []cdiDevice       `json:"devices"`
	ContainerEdits cdiContainerEdits `json:"containerEdits,omitempty"`
}

type cdiDevice struct {
	Name           string            `json:"name"`
	ContainerEdits cdiContainerEdits `json:"containerEdits,omitempty"`
}

type cdiContainerEdits struct {
	Env         []string        `json:"env,omitempty"`
	DeviceNodes []cdiDeviceNode `json:"deviceNodes,omitempty"`
	Mounts      []cdiMount      `json:"mounts,omitempty"`
}

type cdiDeviceNode struct {
	Path        string `json:"path"`
	Permissions string `json:"permissions,omitempty"`
}

type cdiMount struct {
	HostPath      string   `json:"hostPath"`
	ContainerPath string   `json:"containerPath"`
	Options       []string `json:"options,omitempty"`
}

// ensureDockerGPUCDISpec generates /etc/cdi/nvidia.yaml when NVIDIA devices are
// present inside the DinD container and no CDI spec exists yet. When HAMi vGPU
// files (/usr/local/vgpu, /etc/ld.so.preload, CUDA_DEVICE_* envs) are present,
// they are propagated into the CDI spec so nested `docker run --gpus all`
// containers remain bound by the Workspace's HAMi VRAM and SM limits.
func ensureDockerGPUCDISpec(rootDir, outputPath string, environ []string) (bool, error) {
	_, err := os.Stat(filepath.Join(rootDir, "dev/nvidia0"))
	if err != nil {
		return false, nil //nolint:nilerr // absence of /dev/nvidia0 means no GPU attached
	}

	info, err := os.Stat(outputPath)
	if err == nil && info.Size() > 0 {
		return false, nil
	}

	devicePatterns := []string{
		"dev/nvidia*",
		"dev/dri/*",
	}

	var devices []cdiDeviceNode

	seenDevices := make(map[string]struct{})

	for _, pat := range devicePatterns {
		matches, _ := filepath.Glob(filepath.Join(rootDir, pat))
		slices.Sort(matches)

		for _, full := range matches {
			rel, err := filepath.Rel(rootDir, full)
			if err != nil {
				continue
			}

			containerPath := "/" + filepath.ToSlash(rel)
			if _, ok := seenDevices[containerPath]; ok {
				continue
			}

			seenDevices[containerPath] = struct{}{}
			devices = append(devices, cdiDeviceNode{
				Path:        containerPath,
				Permissions: "rw",
			})
		}
	}

	mountPatterns := []string{
		"usr/bin/nvidia-smi",
		"usr/lib/x86_64-linux-gnu/libcuda.so*",
		"usr/lib/x86_64-linux-gnu/libnvidia-ml.so*",
		"usr/lib/x86_64-linux-gnu/libnvidia-ptxjitcompiler.so*",
		"usr/lib/x86_64-linux-gnu/libnvidia-nvvm.so*",
		"usr/lib/x86_64-linux-gnu/libnvidia-opencl.so*",
		"usr/lib/x86_64-linux-gnu/libGLX_nvidia.so*",
		"usr/lib/x86_64-linux-gnu/libEGL_nvidia.so*",
		"usr/lib/x86_64-linux-gnu/libGLESv2_nvidia.so*",
		"usr/share/glvnd/egl_vendor.d/10_nvidia.json",
		"etc/vulkan/icd.d/nvidia_icd.json",
	}

	var mounts []cdiMount

	seenMounts := make(map[string]struct{})
	addMount := func(full string) {
		rel, err := filepath.Rel(rootDir, full)
		if err != nil {
			return
		}

		containerPath := "/" + filepath.ToSlash(rel)
		if _, ok := seenMounts[containerPath]; ok {
			return
		}

		seenMounts[containerPath] = struct{}{}
		mounts = append(mounts, cdiMount{
			HostPath:      containerPath,
			ContainerPath: containerPath,
			Options:       []string{"ro", "nosuid", "nodev", "bind"},
		})
	}

	for _, pat := range mountPatterns {
		matches, _ := filepath.Glob(filepath.Join(rootDir, pat))
		slices.Sort(matches)

		for _, full := range matches {
			addMount(full)
		}
	}

	// Propagate HAMi vGPU runtime enforcement into nested DinD containers.
	// NOTICE: HAMi DRA injects libvgpu.so and the shared claim cache as
	// sub-mounts beneath /usr/local/vgpu, and libvgpu.so writes to the
	// shared cache file across processes. Use rw+rbind so sub-mounts
	// propagate into nested containers instead of empty placeholder files.
	_, vgpuErr := os.Stat(filepath.Join(rootDir, "usr/local/vgpu"))
	if vgpuErr == nil {
		const vgpuPath = "/usr/local/vgpu"
		if _, ok := seenMounts[vgpuPath]; !ok {
			seenMounts[vgpuPath] = struct{}{}
			mounts = append(mounts, cdiMount{
				HostPath:      vgpuPath,
				ContainerPath: vgpuPath,
				Options:       []string{"rw", "nosuid", "nodev", "rbind"},
			})
		}

		_, preloadErr := os.Stat(filepath.Join(rootDir, "etc/ld.so.preload"))
		if preloadErr == nil {
			addMount(filepath.Join(rootDir, "etc/ld.so.preload"))
		}
	}

	var envs []string

	for _, entry := range environ {
		if strings.HasPrefix(entry, "CUDA_DEVICE_") {
			envs = append(envs, entry)
		}
	}

	slices.Sort(envs)

	spec := cdiSpec{
		CDIVersion: "0.6.0",
		Kind:       "nvidia.com/gpu",
		Devices: []cdiDevice{
			{
				Name: "all",
				ContainerEdits: cdiContainerEdits{
					Env:         envs,
					DeviceNodes: devices,
					Mounts:      mounts,
				},
			},
		},
	}

	data, err := yaml.Marshal(spec)
	if err != nil {
		return false, fmt.Errorf("marshal CDI spec: %w", err)
	}

	err = os.MkdirAll(filepath.Dir(outputPath), 0o755)
	if err != nil {
		return false, fmt.Errorf("create CDI directory: %w", err)
	}

	err = os.WriteFile(outputPath, data, 0o644)
	if err != nil {
		return false, fmt.Errorf("write CDI spec %s: %w", outputPath, err)
	}

	return true, nil
}
