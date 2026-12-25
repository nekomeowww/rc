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

package dataplane

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// testExecdListen is the execd listener of DefaultExecdPort.
const testExecdListen = ":44772"

const (
	testGatewayID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
	testSigner    = "spiffe.io/spire"
	testSocketDir = "/spiffe-workload-api"
)

func feature(mode runtimedef.SPIFFEMode) runtimedef.EnabledFeature {
	return runtimedef.EnabledFeature{Name: runtimedef.FeatureDataPlane, Mode: string(mode)}
}

// identityMount is the read-only SPIFFE mount of the runtime container.
var identityMount = corev1.VolumeMount{
	Name:      volumeName,
	MountPath: testSocketDir,
	ReadOnly:  true,
}

func TestRender(t *testing.T) {
	t.Parallel()

	t.Run("renders the default listeners and the SPIFFE CSI volume in mode CSI", func(t *testing.T) {
		t.Parallel()

		patch, entry, err := Render(feature(runtimedef.SPIFFEModeCSI), Intent{GatewaySPIFFEID: testGatewayID})
		require.NoError(t, err)

		assert.Equal(t, []corev1.ContainerPort{
			{Name: execdPortName, ContainerPort: DefaultExecdPort, Protocol: corev1.ProtocolTCP},
			{Name: envdPortName, ContainerPort: DefaultEnvdPort, Protocol: corev1.ProtocolTCP},
		}, patch.Ports)
		assert.Equal(t, []corev1.Volume{{
			Name: volumeName,
			CSI: &corev1.CSIVolumeSource{
				Driver:   "csi.spiffe.io",
				ReadOnly: ptr.To(true),
			},
		}}, patch.Volumes)
		assert.Equal(t, []corev1.VolumeMount{identityMount}, patch.Mounts)
		assert.Equal(t, &podmanifest.DataPlane{
			Mode:         runtimedef.SPIFFEModeCSI,
			ExecdListen:  testExecdListen,
			EnvdListen:   ":49983",
			SPIFFESocket: "unix:///spiffe-workload-api/spire-agent.sock",
			GatewayID:    testGatewayID,
		}, entry)
	})

	t.Run("renders the PodCertificate projection in mode PodCertificate", func(t *testing.T) {
		t.Parallel()

		patch, entry, err := Render(feature(runtimedef.SPIFFEModePodCertificate), Intent{
			GatewaySPIFFEID:      testGatewayID,
			PodCertificateSigner: testSigner,
			DisableEnvd:          true,
			EnableSSH:            true,
			SSHPort:              2022,
		})
		require.NoError(t, err)

		require.Len(t, patch.Volumes, 1)
		projected := patch.Volumes[0].Projected
		require.NotNil(t, projected)
		require.Len(t, projected.Sources, 2)

		podCert := projected.Sources[0].PodCertificate
		require.NotNil(t, podCert)
		assert.Equal(t, testSigner, podCert.SignerName)
		assert.Equal(t, "ECDSAP256", podCert.KeyType)
		assert.Equal(t, "credential-bundle.private-key.x509.pem", podCert.CredentialBundlePath)
		assert.Equal(t, ptr.To(int32(86400)), podCert.MaxExpirationSeconds)

		trustBundle := projected.Sources[1].ClusterTrustBundle
		require.NotNil(t, trustBundle)
		assert.Equal(t, ptr.To(testSigner), trustBundle.SignerName)
		assert.Equal(t, map[string]string{"spiffe.io/trust-domain": "cluster.example.com"}, trustBundle.LabelSelector.MatchLabels)
		assert.Equal(t, "cluster.example.com.spiffe-trust-bundle.x509.pem", trustBundle.Path)

		assert.Equal(t, []corev1.VolumeMount{identityMount}, patch.Mounts)
		assert.Equal(t, &podmanifest.DataPlane{
			Mode:          runtimedef.SPIFFEModePodCertificate,
			ExecdListen:   testExecdListen,
			SSHListen:     ":2022",
			CredentialDir: testSocketDir,
			GatewayID:     testGatewayID,
		}, entry)
	})

	t.Run("rejects an invalid gateway SPIFFE ID in mode PodCertificate", func(t *testing.T) {
		t.Parallel()

		_, _, err := Render(feature(runtimedef.SPIFFEModePodCertificate), Intent{
			GatewaySPIFFEID:      "not-a-spiffe-id",
			PodCertificateSigner: testSigner,
		})
		require.ErrorContains(t, err, "parse data plane gateway SPIFFE ID")
	})

	t.Run("rejects another Feature", func(t *testing.T) {
		t.Parallel()

		_, _, err := Render(runtimedef.EnabledFeature{Name: runtimedef.FeatureDocker, Mode: "Privileged"}, Intent{GatewaySPIFFEID: testGatewayID})
		require.ErrorContains(t, err, `Feature "docker" is not "dataPlane"`)
	})

	t.Run("rejects an insecure intent", func(t *testing.T) {
		t.Parallel()

		_, _, err := Render(feature(runtimedef.SPIFFEModeCSI), Intent{Insecure: true})
		require.ErrorContains(t, err, "use RenderInsecure")
	})
}

// ROOT CAUSE:
//
// dataPlaneSPIFFEWiring chose the PodCertificate projection or the SPIFFE CSI
// volume from PodCertificateSigner, a manager configuration value, and never
// read the Data Plane mode the resolver decided (status.runtime.features).
// The Workspace requested one mode built from the same value, so the two
// agreed only by accident: a plan that decided CSI while a signer was
// configured rendered a PodCertificate projection, and a PodCertificate plan
// without a signer rendered the CSI volume.
//
// The renderer switches on the mode of the enabled dataPlane Feature. The
// signer only names the signer of the projection, and a mode it cannot
// render is an error instead of the other mode.
// Reference: docs/ai/references/workspaces/2026-12-25-pod-modules-design.md
// (section 1 and slice M1).
func TestRenderMode(t *testing.T) {
	t.Parallel()

	t.Run("renders the SPIFFE CSI volume for a CSI plan while a signer is configured", func(t *testing.T) {
		t.Parallel()

		patch, entry, err := Render(feature(runtimedef.SPIFFEModeCSI), Intent{
			GatewaySPIFFEID:      testGatewayID,
			PodCertificateSigner: testSigner,
		})
		require.NoError(t, err)

		require.Len(t, patch.Volumes, 1)
		assert.NotNil(t, patch.Volumes[0].CSI, "a CSI plan mounts the SPIFFE CSI driver")
		assert.Nil(t, patch.Volumes[0].Projected, "a CSI plan has no PodCertificate projection")
		assert.Equal(t, runtimedef.SPIFFEModeCSI, entry.Mode)
		assert.Empty(t, entry.CredentialDir)
	})

	t.Run("rejects a PodCertificate plan without a signer", func(t *testing.T) {
		t.Parallel()

		_, _, err := Render(feature(runtimedef.SPIFFEModePodCertificate), Intent{GatewaySPIFFEID: testGatewayID})
		require.ErrorContains(t, err, "PodCertificate needs a PodCertificate signer")
	})

	t.Run("rejects a Data Plane without a decided mode", func(t *testing.T) {
		t.Parallel()

		_, _, err := Render(feature(""), Intent{
			GatewaySPIFFEID:      testGatewayID,
			PodCertificateSigner: testSigner,
		})
		require.ErrorContains(t, err, `unsupported SPIFFE mode ""`)
	})
}

func TestRenderInsecure(t *testing.T) {
	t.Parallel()

	patch, entry, development := RenderInsecure(Intent{
		Insecure:  true,
		EnableSSH: true,
	})

	assert.Len(t, patch.Ports, 3)
	assert.Empty(t, patch.Volumes, "an insecure Data Plane mounts no identity")
	assert.Empty(t, patch.Mounts)
	assert.Equal(t, &podmanifest.DataPlane{
		ExecdListen: testExecdListen,
		EnvdListen:  ":49983",
		SSHListen:   ":2222",
	}, entry)
	assert.Equal(t, &podmanifest.Development{InsecureDataPlane: true}, development)
}
