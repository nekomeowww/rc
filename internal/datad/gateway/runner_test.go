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

package gateway

import (
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// ROOT CAUSE:
//
// charts/rc/templates/gateway-deployment.yaml mounted a PodCertificate +
// ClusterTrustBundle projected volume when dataPlaneGateway.spiffe.mode was set
// to "podCertificate", but omitted any SPIFFE flag for the gateway container.
// Because internal/datad/gateway only supported --spiffe-socket and defaulted to
// unix:///spiffe-workload-api/spire-agent.sock, the gateway pod CrashLoopBackOffed
// trying to dial a non-existent Workload API socket.
//
// Supporting --spiffe-credential-dir in internal/datad/gateway (matching rc-kube)
// and wiring it from gateway-deployment.yaml lets the gateway load and reload
// PodCertificate credentials directly from the projected directory.
func TestNewGatewaySPIFFESource(t *testing.T) {
	t.Parallel()

	t.Run("loads credentials from --spiffe-credential-dir and ignores --spiffe-socket", func(t *testing.T) {
		t.Parallel()

		td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
		ca := providerspiffe.NewTestCA(t, td)
		gatewayID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway")
		staticSrc := ca.CreateX509Source(t, gatewayID)

		svid, err := staticSrc.GetX509SVID()
		require.NoError(t, err)

		keyDER, err := x509.MarshalPKCS8PrivateKey(svid.PrivateKey)
		require.NoError(t, err)

		bundlePEM := pem.EncodeToMemory(&pem.Block{
			Type:  "PRIVATE KEY",
			Bytes: keyDER,
		})
		for _, cert := range svid.Certificates {
			bundlePEM = append(bundlePEM, pem.EncodeToMemory(&pem.Block{
				Type:  "CERTIFICATE",
				Bytes: cert.Raw,
			})...)
		}

		credDir := t.TempDir()
		require.NoError(t, os.WriteFile(
			filepath.Join(credDir, providerspiffe.CredentialBundleFile),
			bundlePEM,
			0o600,
		))
		require.NoError(t, os.WriteFile(
			filepath.Join(credDir, td.Name()+providerspiffe.TrustBundleFileSuffix),
			ca.CertPEM(),
			0o600,
		))

		src, err := newGatewaySPIFFESource(t.Context(), runnerUpstreamOptions{
			spiffeSocket:        "unix:///nonexistent/spire-agent.sock",
			spiffeCredentialDir: credDir,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = src.Close() })

		gotSVID, err := src.GetX509SVID()
		require.NoError(t, err)
		assert.Equal(t, gatewayID, gotSVID.ID)

		gotBundle, err := src.GetX509BundleForTrustDomain(td)
		require.NoError(t, err)
		assert.NotEmpty(t, gotBundle.X509Authorities())
	})
}
