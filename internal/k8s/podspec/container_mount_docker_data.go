package podspec

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
)

// NewMountDockerDataContainer returns the mount-docker-data Native Sidecar
// that formats (if blank), resizes, mounts, and holds a Block-mode Docker data
// volume at /run/rc/docker-storage/data, its bridge volume, and the mount the
// Docker sidecar reads that directory through.
func NewMountDockerDataContainer(rcKubeImage string, resources corev1.ResourceRequirements) (corev1.Container, corev1.Volume, corev1.VolumeMount) {
	bm := blockmount.BlockMount{
		Name:           dockerBlockMountName,
		PVCVolumeName:  dockerDataVolumeName,
		MountPath:      dockerBlockDataRoot,
		MountParentDir: dockerBlockParentDir,
		RCKubeImage:    rcKubeImage,
		UID:            -1,
		GID:            -1,
		Resources:      ptr.To(resources),
	}
	sidecar, bridge := NewMountBlockContainer(bm)

	return sidecar, bridge, bm.ConsumerMount(false)
}
