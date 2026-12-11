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

package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	testDataPlaneRunnerImage = "example.com/runner:latest"
	testDataPlaneRCKubeImage = "example.com/rc-kube:latest"
)

func TestWorkspacePodDataPlaneOptIn(t *testing.T) {
	t.Parallel()

	rt, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	baseIntent := WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "demo", Namespace: "team-a"},
		Image:       testDataPlaneRunnerImage,
		HomeClaim:   "demo-home",
		RCKubeImage: testDataPlaneRCKubeImage,
	}

	withoutDP, err := rt.WorkspacePod(baseIntent)
	require.NoError(t, err)
	assert.Empty(t, withoutDP.Spec.Containers[0].Ports)
	assert.NotContains(t, withoutDP.Spec.Containers[0].Args, "--data-plane-listen")

	const gwID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"

	withDPIntent := baseIntent
	withDPIntent.DataPlane = &WorkspaceDataPlanePodConfig{
		GatewaySPIFFEID: gwID,
	}
	withDP, err := rt.WorkspacePod(withDPIntent)
	require.NoError(t, err)

	require.Len(t, withDP.Spec.Containers[0].Ports, 2)
	assert.Equal(t, int32(44772), withDP.Spec.Containers[0].Ports[0].ContainerPort)
	assert.Equal(t, int32(49983), withDP.Spec.Containers[0].Ports[1].ContainerPort)
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--execd-listen")
	assert.Contains(t, withDP.Spec.Containers[0].Args, ":44772")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--data-plane-listen")
	assert.Contains(t, withDP.Spec.Containers[0].Args, ":49983")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--spiffe-socket")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "unix:///spiffe-workload-api/spire-agent.sock")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--gateway-spiffe-id")
	assert.Contains(t, withDP.Spec.Containers[0].Args, gwID)

	foundCSI := false

	for _, vol := range withDP.Spec.Volumes {
		if vol.Name == spiffeVolumeName && vol.CSI != nil && vol.CSI.Driver == "csi.spiffe.io" && vol.CSI.ReadOnly != nil && *vol.CSI.ReadOnly {
			foundCSI = true
		}
	}

	assert.True(t, foundCSI, "expected read-only csi.spiffe.io volume")

	foundMount := false

	for _, m := range withDP.Spec.Containers[0].VolumeMounts {
		if m.Name == spiffeVolumeName && m.MountPath == "/spiffe-workload-api" && m.ReadOnly {
			foundMount = true
		}
	}

	assert.True(t, foundMount, "expected read-only mount at /spiffe-workload-api")

	withSSHIntent := withDPIntent
	withSSHIntent.DataPlane = &WorkspaceDataPlanePodConfig{
		GatewaySPIFFEID: gwID,
		EnableSSH:       true,
	}
	withSSH, err := rt.WorkspacePod(withSSHIntent)
	require.NoError(t, err)
	require.Len(t, withSSH.Spec.Containers[0].Ports, 3)
	assert.Equal(t, int32(2222), withSSH.Spec.Containers[0].Ports[2].ContainerPort)
	assert.Contains(t, withSSH.Spec.Containers[0].Args, "--ssh-listen")
	assert.Contains(t, withSSH.Spec.Containers[0].Args, ":2222")
}

func TestWorkspacePodDataPlanePodCertificateProjection(t *testing.T) {
	t.Parallel()

	rt, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	const (
		gwID   = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		signer = "spiffe.io/spire"
	)

	intent := WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "demo", Namespace: "team-a"},
		Image:       testDataPlaneRunnerImage,
		HomeClaim:   "demo-home",
		RCKubeImage: testDataPlaneRCKubeImage,
		DataPlane: &WorkspaceDataPlanePodConfig{
			GatewaySPIFFEID:      gwID,
			PodCertificateSigner: signer,
		},
	}

	pod, err := rt.WorkspacePod(intent)
	require.NoError(t, err)

	args := pod.Spec.Containers[0].Args
	assert.Contains(t, args, "--spiffe-credential-dir")
	assert.Contains(t, args, "/spiffe-workload-api")
	assert.Contains(t, args, "--gateway-spiffe-id")
	assert.Contains(t, args, gwID)
	assert.NotContains(t, args, "--spiffe-socket")

	var spiffeVol *corev1.Volume

	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == spiffeVolumeName {
			spiffeVol = &pod.Spec.Volumes[i]
			break
		}
	}

	require.NotNil(t, spiffeVol, "expected spiffe-workload-api volume")
	assert.Nil(t, spiffeVol.CSI, "projected volume must not use csi.spiffe.io")
	require.NotNil(t, spiffeVol.Projected)
	require.Len(t, spiffeVol.Projected.Sources, 2)

	podCert := spiffeVol.Projected.Sources[0].PodCertificate
	require.NotNil(t, podCert)
	assert.Equal(t, signer, podCert.SignerName)
	assert.Equal(t, "ECDSAP256", podCert.KeyType)
	assert.Equal(t, "credential-bundle.private-key.x509.pem", podCert.CredentialBundlePath)
	require.NotNil(t, podCert.MaxExpirationSeconds)
	assert.Equal(t, int32(86400), *podCert.MaxExpirationSeconds)

	trustBundle := spiffeVol.Projected.Sources[1].ClusterTrustBundle
	require.NotNil(t, trustBundle)
	require.NotNil(t, trustBundle.SignerName)
	assert.Equal(t, signer, *trustBundle.SignerName)
	require.NotNil(t, trustBundle.LabelSelector)
	assert.Equal(t, map[string]string{"spiffe.io/trust-domain": "cluster.example.com"}, trustBundle.LabelSelector.MatchLabels)
	assert.Equal(t, "cluster.example.com.spiffe-trust-bundle.x509.pem", trustBundle.Path)

	foundMount := false

	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == spiffeVolumeName && m.MountPath == "/spiffe-workload-api" && m.ReadOnly {
			foundMount = true
		}
	}

	assert.True(t, foundMount, "expected read-only mount at /spiffe-workload-api")

	invalidIntent := intent
	invalidIntent.DataPlane = &WorkspaceDataPlanePodConfig{
		GatewaySPIFFEID:      "not-a-spiffe-id",
		PodCertificateSigner: signer,
	}
	_, err = rt.WorkspacePod(invalidIntent)
	require.Error(t, err)
}
