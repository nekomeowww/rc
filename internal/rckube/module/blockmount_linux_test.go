//go:build linux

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

// mountInfoDockerData is a Docker data root mounted from an ext4 device, in
// the proc_pid_mountinfo(5) format with placeholder IDs.
const mountInfoDockerData = "40 22 253:4 / /run/rc/docker-storage/data rw,relatime - ext4 /dev/rc-docker-data rw\n"

func TestBlockMountProbe(t *testing.T) {
	t.Parallel()

	const dataRoot = "/run/rc/docker-storage/data"

	run := func(t *testing.T, mountInfo string) ProbeResult {
		t.Helper()

		return NewBlockMountProbe(dataRoot).Run(t.Context(), newTestHost(t).file("/proc/self/mountinfo", mountInfo).build())
	}

	t.Run("confirms a mount on a block device", func(t *testing.T) {
		t.Parallel()

		result := run(t, mountInfoRoot+mountInfoDockerData)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimStorageBlockVolume}, result.Confirms())
		assert.Equal(t, []map[string]string{{
			"path":   dataRoot,
			"device": "253:4",
			"fsType": "ext4",
			"source": "/dev/rc-docker-data",
		}}, result.Facts.Instances)
	})

	t.Run("reports a missing mount", func(t *testing.T) {
		t.Parallel()

		result := run(t, mountInfoRoot)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no filesystem is mounted at "+dataRoot, result.Message)
	})

	t.Run("reports a mount without a block device", func(t *testing.T) {
		t.Parallel()

		result := run(t, mountInfoRoot+"41 22 0:50 / "+dataRoot+" rw - tmpfs tmpfs rw\n")

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Contains(t, result.Message, "tmpfs mount on anonymous device 0:50")
	})

	t.Run("reads the mount on top", func(t *testing.T) {
		t.Parallel()

		result := run(t, mountInfoRoot+mountInfoDockerData+"41 40 0:50 / "+dataRoot+" rw - tmpfs tmpfs rw\n")

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
	})
}
