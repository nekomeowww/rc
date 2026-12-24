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

package module

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"tags.cncf.io/container-device-interface/specs-go"

	"github.com/nekomeowww/rc/pkg/cdi/dind/nvidia"
)

const (
	nvidiaControlNode = "/dev/nvidiactl"
	nvidiaUVMNode     = "/dev/nvidia-uvm"
	// Source: https://github.com/Project-HAMi/HAMi-core/blob/v2.6.0/src/multiprocess/multiprocess_memory_limit.c
	// NOTICE: the directory HAMi mounts libvgpu.so under; the nvidia package
	// adds it to the CDI spec when it exists.
	hamiVGPUDir = "/usr/local/vgpu"
)

// checkNVIDIA confirms host-device GPU access (HostDevice under runc or
// Sysbox, nvproxy under gVisor): one /dev/nvidia<N> character device per GPU,
// plus /dev/nvidiactl and /dev/nvidia-uvm. Discovery reuses the CDI spec
// generator of pkg/cdi/dind/nvidia, so the Probe sees exactly the nodes the
// GPU CDI Module would expose to nested containers.
//
// Source: https://github.com/NVIDIA/nvidia-container-toolkit/blob/v1.17.5/internal/discover/char_devices.go
func checkNVIDIA(_ context.Context, host *Host) (Facts, error) {
	spec, ok := nvidia.Discover(host.Root(), host.Environ())
	if !ok {
		return Facts{}, missing("no /dev/nvidia[0-9]* device node")
	}

	edits := spec.Devices[0].ContainerEdits
	facts := Facts{
		Attributes: map[string]string{
			"driverMounts": strconv.Itoa(len(edits.Mounts)),
		},
	}

	for _, env := range edits.Env {
		key, value, _ := strings.Cut(env, "=")
		facts.Attributes["env."+key] = value
	}

	if slices.ContainsFunc(edits.Mounts, func(m *specs.Mount) bool { return m.ContainerPath == hamiVGPUDir }) {
		facts.Flags = append(facts.Flags, "hami-vgpu")
	}

	var gpus int

	for _, deviceNode := range edits.DeviceNodes {
		node, err := host.Kernel().Stat(host.path(deviceNode.Path))
		if err != nil {
			return facts, err
		}

		instance := map[string]string{
			factPath:   deviceNode.Path,
			"type":     string(node.Type),
			factDevice: deviceNumber(node),
		}
		facts.Instances = append(facts.Instances, instance)

		if isNVIDIAGPUNode(deviceNode.Path) {
			if node.Type != NodeTypeCharDevice {
				return facts, missing(deviceNode.Path + " is not a character device")
			}

			gpus++
		}
	}

	facts.Attributes["gpus"] = strconv.Itoa(gpus)

	for _, abs := range []string{nvidiaControlNode, nvidiaUVMNode} {
		_, err := requireNode(host, abs, NodeTypeCharDevice)
		if err != nil {
			return facts, err
		}

		facts.Flags = append(facts.Flags, path.Base(abs))
	}

	slices.Sort(facts.Flags)

	return facts, nil
}

// isNVIDIAGPUNode reports whether path names a per-GPU node /dev/nvidia<N>.
func isNVIDIAGPUNode(abs string) bool {
	digits, ok := strings.CutPrefix(path.Base(abs), "nvidia")
	if !ok || digits == "" {
		return false
	}

	_, err := strconv.Atoi(digits)

	return err == nil
}

const vfioDir = "/dev/vfio"

// checkVFIO confirms VFIO GPU passthrough: the VFIO container device
// /dev/vfio/vfio and at least one group node /dev/vfio/<group>.
//
// Source: https://github.com/torvalds/linux/blob/v6.12/Documentation/driver-api/vfio.rst#L81-L100
func checkVFIO(_ context.Context, host *Host) (Facts, error) {
	var facts Facts

	_, err := requireNode(host, vfioDir+"/vfio", NodeTypeCharDevice)
	if err != nil {
		return facts, err
	}

	entries, err := os.ReadDir(host.path(vfioDir))
	if err != nil {
		return facts, fmt.Errorf("read %s: %w", vfioDir, err)
	}

	for _, entry := range entries {
		name := entry.Name()
		if name == "vfio" || entry.IsDir() {
			continue
		}

		abs := vfioDir + "/" + name

		node, err := host.Kernel().Stat(host.path(abs))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return facts, err
		}

		if node.Type != NodeTypeCharDevice {
			continue
		}

		facts.Instances = append(facts.Instances, map[string]string{
			"group":    name,
			factPath:   abs,
			factDevice: deviceNumber(node),
		})
	}

	if len(facts.Instances) == 0 {
		return facts, missing("no VFIO group node under " + vfioDir)
	}

	return facts, nil
}
