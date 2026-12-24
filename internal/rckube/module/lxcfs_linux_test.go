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

// Lines in the proc_pid_mountinfo(5) format, with placeholder IDs.
const (
	mountInfoRoot  = "22 1 0:21 / / rw,relatime - overlay rootfs rw\n"
	mountInfoLXCFS = "31 22 0:42 /proc/meminfo /proc/meminfo rw,nosuid,nodev,relatime - fuse.lxcfs lxcfs rw,user_id=0,group_id=0,allow_other\n" +
		"32 22 0:42 /proc/cpuinfo /proc/cpuinfo rw,nosuid,nodev,relatime - fuse.lxcfs lxcfs rw,user_id=0,group_id=0,allow_other\n"
)

func TestCheckLXCFS(t *testing.T) {
	t.Parallel()

	t.Run("confirms the LXCFS claim with a meminfo view", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/mountinfo", mountInfoRoot+mountInfoLXCFS).run(ProbeLXCFS)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimStorageLXCFS}, result.Confirms())
		assert.Equal(t, []map[string]string{{"mountPoint": "/proc/cpuinfo"}, {"mountPoint": "/proc/meminfo"}}, result.Facts.Instances)
	})

	t.Run("reports a missing capability without lxcfs mounts", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/mountinfo", mountInfoRoot).run(ProbeLXCFS)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "/proc/meminfo is not a fuse.lxcfs mount", result.Message)
	})

	t.Run("reports a failed probe when mountinfo cannot be read", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/mountinfo", mountInfoRoot).unreadable("/proc/self/mountinfo").run(ProbeLXCFS)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})
}
