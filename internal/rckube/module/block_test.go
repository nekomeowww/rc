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

func TestCheckBlockDevices(t *testing.T) {
	t.Parallel()

	t.Run("confirms the Block volume claim for a named device", func(t *testing.T) {
		t.Parallel()

		// NOTICE: sysfs names a device directory major:minor, and Windows
		// does not allow a colon in a file name.
		skipOnWindows(t, "Windows file names cannot hold a sysfs major:minor directory")

		result := newTestHost(t).
			blockDevice("/dev/rc-docker-data", 253, 4).
			file("/sys/dev/block/253:4/size", "20971520\n").
			file("/sys/dev/block/253:4/ro", "0\n").
			run(ProbeBlockDevices, WithBlockDevices("/dev/rc-docker-data"))

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimStorageBlockVolume}, result.Confirms())
		assert.Equal(t, []map[string]string{{
			factPath:   "/dev/rc-docker-data",
			factDevice: "253:4",
			"sectors":  "20971520",
			"readOnly": "0",
		}}, result.Facts.Instances)
	})

	t.Run("lists the block devices under /dev without names", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).
			blockDevice("/dev/vdb", 254, 16).
			charDevice("/dev/null", 1, 3).
			run(ProbeBlockDevices)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []map[string]string{{factPath: "/dev/vdb", factDevice: "254:16"}}, result.Facts.Instances, "sysfs attributes are left out when sysfs is absent")
	})

	t.Run("reports a missing capability when a named path is not a block device", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/dev/rc-docker-data", "").run(ProbeBlockDevices, WithBlockDevices("/dev/rc-docker-data"))

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "/dev/rc-docker-data is a regular file, not a block device", result.Message)
	})

	t.Run("reports a missing capability without block devices", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/null", 1, 3).run(ProbeBlockDevices)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no block device under /dev", result.Message)
	})

	t.Run("reports a failed probe when /dev cannot be read", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/null", 1, 3).unreadable("/dev").run(ProbeBlockDevices)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})
}
