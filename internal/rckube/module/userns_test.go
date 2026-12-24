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
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckUserNamespace(t *testing.T) {
	t.Parallel()

	t.Run("confirms the unprivileged Docker claim when a namespace is created", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t).
			file("/proc/self/uid_map", "         0          0 4294967295\n").
			file("/proc/sys/user/max_user_namespaces", "63869\n")

		result := h.run(ProbeUserNamespace)

		assert.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimDockerUnprivileged}, result.Confirms())
		assert.Equal(t, []string{"creatable"}, result.Facts.Flags)
		assert.Equal(t, "63869", result.Facts.Attributes["maxUserNamespaces"])
	})

	t.Run("records a nested user namespace", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/uid_map", "0 100000 65536\n").run(ProbeUserNamespace)

		assert.Equal(t, []string{"nested", "creatable"}, result.Facts.Flags)
		assert.Equal(t, "0 100000 65536", result.Facts.Attributes["uidMap"])
	})

	t.Run("reports a missing capability when creation is denied", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t)
		h.kernel.usernsErr = fmt.Errorf("%w: operation not permitted", ErrDenied)

		result := h.run(ProbeUserNamespace)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, []Claim{ClaimDockerUnprivileged}, result.Contradicts())
	})

	t.Run("reports a failed probe when the child cannot start", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t)
		h.kernel.usernsErr = errors.New("resolve rc-kube executable: no such file")

		assert.Equal(t, ReasonProbeFailed, h.run(ProbeUserNamespace).Reason)
	})

	t.Run("decides without the facts files", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file("/proc/self/uid_map", "").unreadable("/proc/self/uid_map").run(ProbeUserNamespace)

		assert.Equal(t, ProbeAvailable, result.Status)
		assert.NotContains(t, result.Facts.Attributes, "uidMap")
	})
}
