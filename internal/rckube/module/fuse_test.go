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
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckFUSE(t *testing.T) {
	t.Parallel()

	t.Run("is available for the misc device 10:229", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/fuse", 10, 229).run(ProbeFUSE)

		assert.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, "10:229", result.Facts.Attributes["device"])
	})

	t.Run("reports a missing capability for another device number", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).charDevice("/dev/fuse", 1, 3).run(ProbeFUSE)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "/dev/fuse is device 1:3, want 10:229", result.Message)
	})

	t.Run("reports a missing capability when the device may not be opened", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t).charDevice("/dev/fuse", 10, 229)
		h.kernel.openErrs["/dev/fuse"] = fmt.Errorf("%w: open /dev/fuse: operation not permitted", ErrDenied)

		assert.Equal(t, ReasonCapabilityMissing, h.run(ProbeFUSE).Reason)
	})

	t.Run("reports a missing capability without the device", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, ReasonCapabilityMissing, newTestHost(t).run(ProbeFUSE).Reason)
	})

	t.Run("reports a failed probe when the node cannot be read", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t)
		h.kernel.statErrs["/dev/fuse"] = errPermission

		assert.Equal(t, ReasonProbeFailed, h.run(ProbeFUSE).Reason)
	})
}
