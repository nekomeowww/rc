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

// tmpfsMagic is TMPFS_MAGIC from include/uapi/linux/magic.h, a filesystem
// that is not cgroup v2.
const tmpfsMagic = 0x01021994

func cgroupHost(t *testing.T) *testHost {
	t.Helper()

	h := newTestHost(t).
		file("/proc/self/cgroup", "0::/\n").
		file("/sys/fs/cgroup/cgroup.controllers", "cpuset cpu io memory pids\n").
		file("/sys/fs/cgroup/cgroup.subtree_control", "\n")
	h.kernel.magic = cgroup2SuperMagic

	return h
}

func TestCheckCgroup(t *testing.T) {
	t.Parallel()

	t.Run("confirms the Docker claims in a writable cgroup v2 namespace", func(t *testing.T) {
		t.Parallel()

		result := cgroupHost(t).run(ProbeCgroup)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimDockerUnprivileged, ClaimDockerPrivileged, ClaimDockerUnsafePrivileged}, result.Confirms())
		assert.Equal(t, "cpuset cpu io memory pids", result.Facts.Attributes["controllers"])
		assert.Equal(t, "/sys/fs/cgroup", result.Facts.Attributes["directory"])
		assert.Equal(t, []string{"writable"}, result.Facts.Flags)
	})

	t.Run("reads the own cgroup directory without a cgroup namespace", func(t *testing.T) {
		t.Parallel()

		h := cgroupHost(t).
			file("/proc/self/cgroup", "0::/kubepods/pod1/ctr\n").
			file("/sys/fs/cgroup/kubepods/pod1/ctr/cgroup.controllers", "memory pids\n").
			file("/sys/fs/cgroup/kubepods/pod1/ctr/cgroup.subtree_control", "pids\n")

		result := h.run(ProbeCgroup)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, "/sys/fs/cgroup/kubepods/pod1/ctr", result.Facts.Attributes["directory"])
		assert.Equal(t, "memory pids", result.Facts.Attributes["controllers"])
		assert.Equal(t, "pids", result.Facts.Attributes["subtreeControl"])
	})

	t.Run("reports a missing capability on cgroup v1", func(t *testing.T) {
		t.Parallel()

		h := cgroupHost(t)
		h.kernel.magic = tmpfsMagic

		result := h.run(ProbeCgroup)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "/sys/fs/cgroup is not cgroup v2 (filesystem magic 0x1021994)", result.Message)
	})

	t.Run("reports a missing capability without a cgroup v2 entry", func(t *testing.T) {
		t.Parallel()

		result := cgroupHost(t).file("/proc/self/cgroup", "1:memory:/\n").run(ProbeCgroup)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
	})

	t.Run("reports a missing capability without controllers", func(t *testing.T) {
		t.Parallel()

		result := cgroupHost(t).file("/sys/fs/cgroup/cgroup.controllers", "\n").run(ProbeCgroup)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
	})

	t.Run("reports a missing capability when subtree control is read-only", func(t *testing.T) {
		t.Parallel()

		result := cgroupHost(t).chmod("/sys/fs/cgroup/cgroup.subtree_control", 0o444).run(ProbeCgroup)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Contains(t, result.Message, "cannot delegate controllers")
	})

	t.Run("reports a failed probe when the controllers cannot be read", func(t *testing.T) {
		t.Parallel()

		result := cgroupHost(t).unreadable("/sys/fs/cgroup/cgroup.controllers").run(ProbeCgroup)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})

	t.Run("reports a failed probe when statfs fails", func(t *testing.T) {
		t.Parallel()

		h := cgroupHost(t)
		h.kernel.magicErr = errPermission

		assert.Equal(t, ReasonProbeFailed, h.run(ProbeCgroup).Reason)
	})
}
