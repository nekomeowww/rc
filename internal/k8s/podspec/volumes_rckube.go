package podspec

import (
	"errors"

	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

const (
	// rcKubeVolumeName is the ImageVolume that holds the injected rc-kube.
	rcKubeVolumeName = "rc-kube-bin"
	// rcKubeImageExecutable is rc-kube in the rc-kube image. The image keeps
	// tini and the enva symlink in the same directory.
	rcKubeImageExecutable = podmanifest.RCKubeImageExecutable
	// rcKubeImageBinSubPath is the directory inside the rc-kube image mounted
	// at RCKubeDirectory via Kubernetes ImageVolume (KEP-4639).
	rcKubeImageBinSubPath = "usr/local/bin"
)

// rcKubeInjection returns what a Linux Pod needs to run the rc-kube of the
// controller instead of the one in its image: a read-only Kubernetes
// ImageVolume referencing image and the read-only SubPath VolumeMount exposing
// its usr/local/bin directory (rc-kube, tini, and the enva symlink) at
// RCKubeDirectory (supported from Kubernetes 1.33).
func rcKubeInjection(image string) (corev1.Volume, corev1.VolumeMount, error) {
	if image == "" {
		return corev1.Volume{}, corev1.VolumeMount{}, errors.New("linux runtime Pods require an rc-kube image")
	}

	volume := corev1.Volume{
		Name: rcKubeVolumeName,
		Image: &corev1.ImageVolumeSource{
			Reference:  image,
			PullPolicy: corev1.PullIfNotPresent,
		},
	}
	mount := corev1.VolumeMount{
		Name:      rcKubeVolumeName,
		MountPath: RCKubeDirectory,
		SubPath:   rcKubeImageBinSubPath,
		ReadOnly:  true,
	}

	return volume, mount, nil
}
