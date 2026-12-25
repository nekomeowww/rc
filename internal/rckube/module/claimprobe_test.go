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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProbeClaims(t *testing.T) {
	t.Parallel()

	t.Run("confirms privileged Docker and merges the Facts", func(t *testing.T) {
		t.Parallel()

		host := cgroupHost(t).file("/proc/self/status", privilegedCapStatus).build()

		facts, err := ProbeClaims(t.Context(), host, NewProbes(), ClaimDockerPrivileged)
		require.NoError(t, err)
		assert.Equal(t, "/sys/fs/cgroup", facts.Attributes["cgroup.directory"])
		assert.Contains(t, facts.Flags, "capabilities.CAP_SYS_ADMIN")
		assert.NotContains(t, facts.Attributes, "userns.uidMap", "the userns Probe does not check privileged Docker")
	})

	t.Run("names the claim a Probe found missing", func(t *testing.T) {
		t.Parallel()

		host := cgroupHost(t).file("/proc/self/status", defaultCapStatus).build()

		_, err := ProbeClaims(t.Context(), host, NewProbes(), ClaimDockerUnsafePrivileged)

		var missingErr *CapabilityMissingError
		require.ErrorAs(t, err, &missingErr)
		assert.Equal(t, string(ClaimDockerUnsafePrivileged), missingErr.Path)
		assert.Equal(t, "capabilities.docker.unsafePrivileged: CapEff 00000000a80425fb lacks CAP_SYS_ADMIN", err.Error())
	})

	t.Run("stops at the first failing Probe", func(t *testing.T) {
		t.Parallel()

		h := cgroupHost(t)
		h.kernel.magic = tmpfsMagic
		h.kernel.usernsErr = errors.Join(ErrDenied, errors.New("operation not permitted"))

		_, err := ProbeClaims(t.Context(), h.build(), NewProbes(), ClaimDockerUnprivileged)
		require.ErrorContains(t, err, "capabilities.docker.unprivileged: /sys/fs/cgroup is not cgroup v2")
	})

	t.Run("reports a Probe that could not tell", func(t *testing.T) {
		t.Parallel()

		host := cgroupHost(t).build()

		_, err := ProbeClaims(t.Context(), host, NewProbes(), ClaimDockerPrivileged)

		var missingErr *CapabilityMissingError

		require.Error(t, err)
		assert.NotErrorAs(t, err, &missingErr)
		assert.ErrorContains(t, err, "capabilities.docker.privileged: probe capabilities")
	})

	t.Run("reports another operating system", func(t *testing.T) {
		t.Parallel()

		host := NewHost(WithRoot(t.TempDir()), WithKernel(&fakeKernel{}), WithOS("windows"))

		_, err := ProbeClaims(t.Context(), host, NewProbes(), ClaimDockerPrivileged)
		require.ErrorIs(t, err, ErrUnsupportedOS)
	})

	t.Run("passes when no Probe checks the claims", func(t *testing.T) {
		t.Parallel()

		_, err := ProbeClaims(t.Context(), newTestHost(t).build(), NewProbes(), Claim("capabilities.unknown"))
		require.NoError(t, err)
	})
}
