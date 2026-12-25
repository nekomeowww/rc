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

func TestCheckSPIFFESocket(t *testing.T) {
	t.Parallel()

	t.Run("confirms the CSI claim when the Workload API socket exists", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).
			node("/spiffe-workload-api/spire-agent.sock", Node{Type: NodeTypeSocket}).
			run(ProbeSPIFFESocket)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimSPIFFECSI}, result.Confirms())
	})

	t.Run("reads the socket in another directory", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).
			node("/run/spiffe/agent.sock", Node{Type: NodeTypeSocket}).
			run(ProbeSPIFFESocket, WithSPIFFEDir("/run/spiffe"), WithSPIFFESocketFile("agent.sock"))

		assert.Equal(t, ProbeAvailable, result.Status, result.Message)
	})

	t.Run("reports a missing capability without the socket", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).run(ProbeSPIFFESocket)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, "no /spiffe-workload-api/spire-agent.sock socket", result.Message)
	})

	t.Run("reports a failed probe when the socket cannot be read", func(t *testing.T) {
		t.Parallel()

		h := newTestHost(t)
		h.kernel.statErrs["/spiffe-workload-api/spire-agent.sock"] = errPermission

		assert.Equal(t, ReasonProbeFailed, h.run(ProbeSPIFFESocket).Reason)
	})
}

func TestCheckSPIFFEPodCertificate(t *testing.T) {
	t.Parallel()

	const (
		credential = "/spiffe-workload-api/credential-bundle.private-key.x509.pem"
		trust      = "/spiffe-workload-api/example.org.spiffe-trust-bundle.x509.pem"
	)

	t.Run("confirms the PodCertificate claim with credential and trust bundles", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file(credential, "placeholder").file(trust, "placeholder").run(ProbeSPIFFEPodCertificate)

		require.Equal(t, ProbeAvailable, result.Status, result.Message)
		assert.Equal(t, []Claim{ClaimSPIFFEPodCertificate}, result.Confirms())
		assert.Equal(t, []string{"example.org.spiffe-trust-bundle.x509.pem"}, result.Facts.Flags)
	})

	t.Run("reports a missing capability for an empty credential bundle", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file(credential, "").file(trust, "placeholder").run(ProbeSPIFFEPodCertificate)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
		assert.Equal(t, credential+" is empty", result.Message)
	})

	t.Run("reports a missing capability without a trust bundle", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file(credential, "placeholder").run(ProbeSPIFFEPodCertificate)

		assert.Equal(t, ReasonCapabilityMissing, result.Reason)
	})

	t.Run("reports a missing capability without a credential bundle", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, ReasonCapabilityMissing, newTestHost(t).run(ProbeSPIFFEPodCertificate).Reason)
	})

	t.Run("reports a failed probe when the directory cannot be read", func(t *testing.T) {
		t.Parallel()

		result := newTestHost(t).file(credential, "placeholder").unreadable("/spiffe-workload-api").run(ProbeSPIFFEPodCertificate)

		assert.Equal(t, ReasonProbeFailed, result.Reason)
	})
}
