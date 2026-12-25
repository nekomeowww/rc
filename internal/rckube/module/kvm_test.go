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

func TestCheckKVM(t *testing.T) {
	t.Parallel()

	t.Run("is available with API version 12", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t).charDevice("/dev/kvm", 10, 232)
		h.kernel.kvm = 12

		result := h.run(ProbeKVM)

		assert.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, map[string]string{"device": "10:232", "apiVersion": "12"}, result.Facts.Attributes)
		assert.Empty(t, result.Claims, "no capability path claims KVM")
	})

	t.Run("reports a missing capability for another API version", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t).charDevice("/dev/kvm", 10, 232)
		h.kernel.kvm = 11

		result := h.run(ProbeKVM)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "/dev/kvm reports KVM API version 11, want 12", result.Message)
	})

	t.Run("reports a missing capability when the device may not be opened", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t).charDevice("/dev/kvm", 10, 232)
		h.kernel.kvmErr = fmt.Errorf("%w: open /dev/kvm: permission denied", ErrDenied)

		assert.Equal(t, ReasonCapabilityMissing, h.run(ProbeKVM).Reason)
	})

	t.Run("reports a missing capability without the device", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).run(ProbeKVM)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no /dev/kvm character device", result.Message)
	})

	t.Run("reports a failed probe when the ioctl fails", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t).charDevice("/dev/kvm", 10, 232)
		h.kernel.kvmErr = errors.New("ioctl KVM_GET_API_VERSION: input/output error")

		assert.Equal(t, ReasonProbeFailed, h.run(ProbeKVM).Reason)
	})
}
