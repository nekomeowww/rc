package dataplane

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/k8s/podspec"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const (
	// Source: https://github.com/kubernetes/api/blob/v0.37.4/core/v1/types.go#L2131-L2134
	// Reference: PodCertificateProjection.KeyType in k8s.io/api core/v1.
	podCertificateKeyType              = "ECDSAP256"
	podCertificateMaxExpirationSeconds = int32(86400)
	// NOTICE: rc's own label, not an upstream one. Kubernetes and SPIFFE
	// define no standard ClusterTrustBundle label for a trust domain (the
	// SPIFFE Filesystem Delivery spec shows only an illustrative scheme), so
	// the operator labels the signer's ClusterTrustBundles with this key. It
	// must match charts/rc/templates/gateway-deployment.yaml.
	spiffeTrustDomainLabelKey = "spiffe.io/trust-domain"
)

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
			DefaultMode: ptr.To(podspec.SecretFileMode),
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
