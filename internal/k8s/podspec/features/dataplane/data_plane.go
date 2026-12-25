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

// Package dataplane renders the Data Plane Feature into a Workspace Pod: the
// listener ports of the runtime container, the SPIFFE identity volume of the
// decided mode, and the Data Plane entry of the Pod Manifest.
package dataplane

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// Default listener ports of the Data Plane.
const (
	DefaultExecdPort = int32(44772)
	DefaultEnvdPort  = int32(49983)
	DefaultSSHPort   = int32(2222)
)

const (
	volumeName                         = "spiffe-workload-api"
	podCertificateKeyType              = "ECDSAP256"
	podCertificateMaxExpirationSeconds = int32(86400)
	spiffeTrustDomainLabelKey          = "spiffe.io/trust-domain"
	execdPortName                      = "execd"
	envdPortName                       = "envd"
	sshPortName                        = "ssh"
)

// Intent configures the in-Pod mTLS Data Plane listeners (OpenSandbox execd,
// E2B envd, and optional SSH) and the settings of each SPIFFE mode. It comes
// from manager config and the Workspace spec, and never holds the mode: the
// mode is the enabled dataPlane Feature.
//
// NOTICE: the Workspace Plan fingerprint marshals it with these Go field
// names, so every field here is covered by the fingerprint (decision R1).
type Intent struct {
	ExecdPort            int32
	Port                 int32
	SSHPort              int32
	DisableExecd         bool
	DisableEnvd          bool
	EnableSSH            bool
	SPIFFESocketDir      string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	SPIFFESocketFile     string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	GatewaySPIFFEID      string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	PodCertificateSigner string `json:",omitempty"` //nolint:tagliatelle // marshaled in Pod plan fingerprints using Go field names
	// Insecure serves the listeners without mTLS and without a Feature. See
	// RenderInsecure.
	Insecure bool
}

// Patch is the Pod change of the Data Plane: ports and mounts of the runtime
// container, and Pod volumes.
type Patch struct {
	Ports   []corev1.ContainerPort
	Volumes []corev1.Volume
	Mounts  []corev1.VolumeMount
}

// Render returns the Pod changes and the manifest entry of the enabled
// dataPlane Feature. The Feature's mode selects the SPIFFE CSI volume or the
// PodCertificate projection; intent supplies only the settings of that mode.
func Render(feature runtimedef.EnabledFeature, intent Intent) (Patch, *podmanifest.DataPlane, error) {
	if feature.Name != runtimedef.FeatureDataPlane {
		return Patch{}, nil, fmt.Errorf("render the Data Plane: Feature %q is not %q", feature.Name, runtimedef.FeatureDataPlane)
	}

	if intent.Insecure {
		return Patch{}, nil, errors.New("render the Data Plane: an insecure Data Plane has no Feature; use RenderInsecure")
	}

	patch, entry := renderListeners(intent)

	socketDir := intent.SPIFFESocketDir
	if socketDir == "" {
		socketDir = providerspiffe.DefaultSocketDir
	}

	var (
		volume corev1.Volume
		err    error
	)

	mode := runtimedef.SPIFFEMode(feature.Mode)
	switch mode {
	case runtimedef.SPIFFEModePodCertificate:
		volume, err = podCertificateVolume(intent)
		entry.CredentialDir = socketDir
	case runtimedef.SPIFFEModeCSI:
		socketFile := intent.SPIFFESocketFile
		if socketFile == "" {
			socketFile = providerspiffe.DefaultSocketFile
		}

		volume = corev1.Volume{
			Name: volumeName,
			CSI: &corev1.CSIVolumeSource{
				Driver:   providerspiffe.CSIDriverName,
				ReadOnly: ptr.To(true),
			},
		}
		entry.SPIFFESocket = providerspiffe.SocketAddr(socketDir, socketFile)
	default:
		err = fmt.Errorf("render the Data Plane identity: unsupported SPIFFE mode %q", feature.Mode)
	}

	if err != nil {
		return Patch{}, nil, err
	}

	entry.Mode = mode
	entry.GatewayID = intent.GatewaySPIFFEID
	patch.Volumes = []corev1.Volume{volume}
	patch.Mounts = []corev1.VolumeMount{
		{
			Name:      volumeName,
			MountPath: socketDir,
			ReadOnly:  true,
		},
	}

	return patch, entry, nil
}

// RenderInsecure returns the Pod changes and the manifest entries of a Data
// Plane served without mTLS: the listeners, no identity, and the development
// switch.
//
// NOTICE: this is a security boundary. Anything that reaches the Pod IP can
// then run processes in the Workspace. The manager never sets
// Intent.Insecure; it exists for local tests (decision R6).
func RenderInsecure(intent Intent) (Patch, *podmanifest.DataPlane, *podmanifest.Development) {
	patch, entry := renderListeners(intent)

	return patch, entry, &podmanifest.Development{InsecureDataPlane: true}
}

// renderListeners returns the container ports and the listen addresses of
// the enabled listeners.
func renderListeners(intent Intent) (Patch, *podmanifest.DataPlane) {
	var patch Patch

	entry := new(podmanifest.DataPlane)

	listen := func(name string, port, defaultPort int32) string {
		if port == 0 {
			port = defaultPort
		}

		patch.Ports = append(patch.Ports, corev1.ContainerPort{
			Name:          name,
			ContainerPort: port,
			Protocol:      corev1.ProtocolTCP,
		})

		return ":" + strconv.Itoa(int(port))
	}

	if !intent.DisableExecd {
		entry.ExecdListen = listen(execdPortName, intent.ExecdPort, DefaultExecdPort)
	}

	if !intent.DisableEnvd {
		entry.EnvdListen = listen(envdPortName, intent.Port, DefaultEnvdPort)
	}

	if intent.EnableSSH {
		entry.SSHListen = listen(sshPortName, intent.SSHPort, DefaultSSHPort)
	}

	return patch, entry
}

// podCertificateVolume returns the projected volume of mode PodCertificate:
// the Pod certificate and the trust bundle of the gateway's trust domain.
func podCertificateVolume(intent Intent) (corev1.Volume, error) {
	signer := strings.TrimSpace(intent.PodCertificateSigner)
	if signer == "" {
		return corev1.Volume{}, errors.New("render the Data Plane identity: SPIFFE mode PodCertificate needs a PodCertificate signer (set --data-plane-pod-certificate-signer)")
	}

	gatewayID, err := spiffeid.FromString(strings.TrimSpace(intent.GatewaySPIFFEID))
	if err != nil {
		return corev1.Volume{}, fmt.Errorf("parse data plane gateway SPIFFE ID: %w", err)
	}

	trustDomain := gatewayID.TrustDomain().Name()

	return corev1.Volume{
		Name: volumeName,
		Projected: &corev1.ProjectedVolumeSource{
			Sources: []corev1.VolumeProjection{
				{
					PodCertificate: &corev1.PodCertificateProjection{
						SignerName:           signer,
						KeyType:              podCertificateKeyType,
						CredentialBundlePath: providerspiffe.CredentialBundleFile,
						MaxExpirationSeconds: ptr.To(podCertificateMaxExpirationSeconds),
					},
				},
				{
					ClusterTrustBundle: &corev1.ClusterTrustBundleProjection{
						SignerName: ptr.To(signer),
						LabelSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{
								spiffeTrustDomainLabelKey: trustDomain,
							},
						},
						Path: trustDomain + providerspiffe.TrustBundleFileSuffix,
					},
				},
			},
		},
	}, nil
}
