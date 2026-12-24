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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func nvidiaHost(t *testing.T) *testHost {
	t.Helper()

	return newTestHost(t).
		charDevice("/dev/nvidia0", 195, 0).
		charDevice("/dev/nvidia1", 195, 1).
		charDevice("/dev/nvidiactl", 195, 255).
		charDevice("/dev/nvidia-uvm", 510, 0)
}

func TestCheckNVIDIA(t *testing.T) {
	t.Parallel()

	t.Run("confirms host device and nvproxy claims with GPU nodes", func(t *testing.T) {
		t.Parallel()

		h := nvidiaHost(t)
		h.file("/usr/local/vgpu/libvgpu.so", "")
		h.env = []string{"CUDA_DEVICE_MEMORY_LIMIT_0=1024m", "HOME=/home/agent"}

		result := h.run(ProbeNVIDIA)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimGPUHostDevice, ClaimGPUNVProxy}, result.Confirms())
		assert.Equal(t, "2", result.Facts.Attributes["gpus"])
		assert.Equal(t, "1024m", result.Facts.Attributes["env.CUDA_DEVICE_MEMORY_LIMIT_0"])
		assert.NotContains(t, result.Facts.Attributes, "env.HOME", "only GPU variables are facts")
		assert.Equal(t, []string{"hami-vgpu", "nvidia-uvm", "nvidiactl"}, result.Facts.Flags)
		assert.Contains(t, result.Facts.Instances, map[string]string{factPath: "/dev/nvidia0", "type": "CharDevice", factDevice: "195:0"})
	})

	t.Run("reports a missing capability without GPU nodes", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/nvidiactl", 195, 255).run(ProbeNVIDIA)

		assert.Equal(t, ProbeUnavailable, result.Status)
		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no /dev/nvidia[0-9]* device node", result.Message)
		assert.Equal(t, []Claim{ClaimGPUHostDevice, ClaimGPUNVProxy}, result.Contradicts())
	})

	t.Run("reports a missing capability without nvidia-uvm", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).
			charDevice("/dev/nvidia0", 195, 0).
			charDevice("/dev/nvidiactl", 195, 255).
			run(ProbeNVIDIA)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no /dev/nvidia-uvm character device", result.Message)
	})

	t.Run("reports a missing capability when a GPU node is a regular file", func(t *testing.T) {
		t.Parallel()

		h := nvidiaHost(t)
		h.file("/dev/nvidia2", "")

		result := h.run(ProbeNVIDIA)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "/dev/nvidia2 is not a character device", result.Message)
	})

	t.Run("reports a failed probe when a node cannot be read", func(t *testing.T) {
		t.Parallel()

		h := nvidiaHost(t)
		h.kernel.statErrs["/dev/nvidia1"] = errPermission

		result := h.run(ProbeNVIDIA)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
		assert.Empty(t, result.Contradicts(), "a probe that could not read contradicts nothing")
	})
}

func TestIsNVIDIAGPUNode(t *testing.T) {
	t.Parallel()

	assert.True(t, isNVIDIAGPUNode("/dev/nvidia0"))
	assert.True(t, isNVIDIAGPUNode("/dev/nvidia12"))
	assert.False(t, isNVIDIAGPUNode("/dev/nvidiactl"))
	assert.False(t, isNVIDIAGPUNode("/dev/nvidia-uvm"))
	assert.False(t, isNVIDIAGPUNode("/dev/nvidia"))
	assert.False(t, isNVIDIAGPUNode("/dev/dri/renderD128"))
}

func TestCheckVFIO(t *testing.T) {
	t.Parallel()

	t.Run("confirms the VFIO claim with a container and a group node", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).
			charDevice("/dev/vfio/vfio", 10, 196).
			charDevice("/dev/vfio/26", 243, 0).
			charDevice("/dev/vfio/devices/vfio0", 242, 0).
			run(ProbeVFIO)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimGPUVFIO}, result.Confirms())
		assert.Equal(t, []map[string]string{{"group": "26", factPath: "/dev/vfio/26", factDevice: "243:0"}}, result.Facts.Instances)
	})

	t.Run("reports a missing capability without the container device", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).run(ProbeVFIO)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no /dev/vfio/vfio character device", result.Message)
	})

	t.Run("reports a missing capability without a group node", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/vfio/vfio", 10, 196).run(ProbeVFIO)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no VFIO group node under /dev/vfio", result.Message)
	})

	t.Run("reports a failed probe when the directory cannot be read", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/vfio/vfio", 10, 196).unreadable("/dev/vfio").run(ProbeVFIO)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})
}
