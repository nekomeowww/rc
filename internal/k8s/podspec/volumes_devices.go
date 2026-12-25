package podspec

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
)

// DevicesVolumeName is the Pod volume name for hot-synced attached Device
// manifests and scoped bearer tokens.
const DevicesVolumeName = "rc-devices"

const devicesSecretMode = int32(0o440)

func (runtime Runtime) devicesPodWiring(secretName string) ([]corev1.Volume, []corev1.VolumeMount) {
	if secretName == "" {
		return nil, nil
	}

	volume := corev1.Volume{
		Name: DevicesVolumeName,
		Projected: &corev1.ProjectedVolumeSource{
			DefaultMode: ptr.To(devicesSecretMode),
			Sources: []corev1.VolumeProjection{
				{
					Secret: &corev1.SecretProjection{
						Name:     secretName,
						Optional: ptr.To(true),
					},
				},
			},
		},
	}
	mount := corev1.VolumeMount{
		Name:      DevicesVolumeName,
		MountPath: runtime.DevicesMountPath(),
		ReadOnly:  true,
	}

	return []corev1.Volume{volume}, []corev1.VolumeMount{mount}
}
