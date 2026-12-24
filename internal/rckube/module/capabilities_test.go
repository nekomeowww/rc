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
)

// Status lines of a runc container with the default capability set and of a
// privileged container.
const (
	defaultCapStatus    = "Name:\trc-kube\nCapInh:\t0000000000000000\nCapPrm:\t00000000a80425fb\nCapEff:\t00000000a80425fb\nCapBnd:\t00000000a80425fb\nCapAmb:\t0000000000000000\n"
	privilegedCapStatus = "Name:\trc-kube\nCapInh:\t0000000000000000\nCapPrm:\t000001ffffffffff\nCapEff:\t000001ffffffffff\nCapBnd:\t000001ffffffffff\nCapAmb:\t0000000000000000\n"
)

func TestCheckCapabilities(t *testing.T) {
	t.Parallel()

	t.Run("confirms the privileged Docker claims with CAP_SYS_ADMIN", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/status", privilegedCapStatus).run(ProbeCapabilities)

		assert.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimDockerPrivileged, ClaimDockerUnsafePrivileged}, result.Confirms())
		assert.Contains(t, result.Facts.Flags, "CAP_SYS_ADMIN")
		assert.Equal(t, "000001ffffffffff", result.Facts.Attributes["CapBnd"])
	})

	t.Run("reports a missing capability with the default set", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/status", defaultCapStatus).run(ProbeCapabilities)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "CapEff 00000000a80425fb lacks CAP_SYS_ADMIN", result.Message)
		assert.Equal(t, []string{"CAP_SETGID", "CAP_SETUID", "CAP_MKNOD"}, result.Facts.Flags)
	})

	t.Run("reports a failed probe when the status file cannot be read", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/status", privilegedCapStatus).unreadable("/proc/self/status").run(ProbeCapabilities)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})

	t.Run("reports a failed probe for a malformed mask", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/status", "CapEff:\tzz\n").run(ProbeCapabilities)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})

	t.Run("reports a failed probe without CapEff", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/status", "Name:\trc-kube\n").run(ProbeCapabilities)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})
}
