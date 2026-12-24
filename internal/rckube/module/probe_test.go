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
	"context"
	"errors"
	"fmt"
	"runtime"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
)

func TestProbeRun(t *testing.T) {
	t.Parallel()

	probe := func(err error) Probe {
		return Probe{
			Name:   "test",
			Claims: []Claim{ClaimGPUVFIO},
			check: func(context.Context, *Host) (Facts, error) {
				return Facts{Flags: []string{"seen"}}, err
			},
		}
	}

	t.Run("maps each error to its reason", func(t *testing.T) {
		t.Parallel()

		host := newTestHost(t).build()
		cases := map[ProbeReason]error{
			"":                      nil,
			ReasonCapabilityMissing: fmt.Errorf("wrapped: %w", missing("no device")),
			ReasonUnsupportedOS:     ErrUnsupportedOS,
			ReasonProbeFailed:       errors.New("read: permission denied"),
		}

		for reason, err := range cases {
			result := probe(err).Run(t.Context(), host)

			assert.Equal(t, reason, result.Reason, "error %v", err)
			assert.Equal(t, []string{"seen"}, result.Facts.Flags, "facts are kept whatever the outcome")
			assert.Equal(t, lo.Ternary(err == nil, ProbeAvailable, ProbeUnavailable), result.Status)
		}
	})

	t.Run("does not run on another operating system", func(t *testing.T) {
		t.Parallel()

		host := newTestHost(t).build()
		host.goos = "windows"

		result := probe(nil).Run(t.Context(), host)

		assert.Equal(t, ProbeUnavailable, result.Status)
		assert.Equal(t, ReasonUnsupportedOS, result.Reason)
		assert.Empty(t, result.Facts.Flags, "the check does not run")
		assert.Empty(t, result.Contradicts())
	})
}

func TestNewProbes(t *testing.T) {
	t.Parallel()

	probes := NewProbes()
	names := lo.Map(probes, func(p Probe, _ int) ProbeName { return p.Name })

	assert.Equal(t, lo.Uniq(names), names, "probe names are unique")

	claimed := lo.Uniq(lo.FlatMap(probes, func(p Probe, _ int) []Claim { return p.Claims }))
	assert.ElementsMatch(t, []Claim{
		ClaimDockerUnprivileged,
		ClaimDockerPrivileged,
		ClaimDockerUnsafePrivileged,
		ClaimGPUHostDevice,
		ClaimGPUNVProxy,
		ClaimGPUVFIO,
		ClaimSPIFFECSI,
		ClaimSPIFFEPodCertificate,
		ClaimStorageBlockVolume,
		ClaimStorageLXCFS,
	}, claimed, "every checkable claim has a probe")
}

func TestRunProbes(t *testing.T) {
	t.Parallel()

	results := RunProbes(t.Context(), newTestHost(t).build(), NewProbes())

	assert.Len(t, results, len(NewProbes()))

	for _, result := range results {
		if result.Name == ProbeLXCFS && runtime.GOOS != "linux" {
			// lxcfs parses mountinfo with a Linux-only library.
			continue
		}

		assert.NotEqual(t, ReasonUnsupportedOS, result.Reason, "%s runs on the fake Linux host", result.Name)
	}
}
