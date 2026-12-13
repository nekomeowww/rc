package rcplatform

import (
	"fmt"
	"path"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/utils/ptr"
)

const (
	// MountHomeContainerName is the Kubernetes Native Sidecar that formats and
	// mounts a Block-mode home PVC (virtio-blk under Kata) onto a shared
	// Bidirectional guest-tmpfs parent directory.
	MountHomeContainerName = "mount-home"
	// HomeBlockDevicePath is the device path at which Block-mode home PVCs are
	// exposed to the mount-home sidecar.
	HomeBlockDevicePath = "/dev/rc-home"
	// HomeMountVolumeName is the guest-tmpfs emptyDir used to propagate the
	// ext4 block mount from mount-home into sibling containers.
	HomeMountVolumeName = "rc-home-mount"

	homeMountReadyFileName = ".rc-home-ready"
	homeMountSizeBytes     = 4 << 20
)

// BuildMountHomeSidecar builds the Native Sidecar and shared guest-tmpfs
// EmptyDir volume that expose a Block-mode home PVC as a native ext4 mount to
// unprivileged sibling containers via Bidirectional -> HostToContainer mount
// propagation.
//
// Why a guest-tmpfs parent directory is used:
//   - Linux mount propagation propagates mounts made *inside* a shared mount
//     point (e.g. mounting ext4 at <mountParentDir>/agent inside <mountParentDir>).
//   - Under Kata microVMs, standard emptyDir is backed by virtiofs, whereas
//     StorageMediumMemory uses guest tmpfs where mount propagation works
//     natively inside the guest kernel.
func BuildMountHomeSidecar(
	rcKubeImage string,
	homeVolume string,
	mountParentDir string,
	mountPath string,
	uid int64,
	gid int64,
	readOnly bool,
) (corev1.Container, corev1.Volume) {
	readyFile := path.Join(mountParentDir, homeMountReadyFileName)
	mountSize := resource.NewQuantity(homeMountSizeBytes, resource.BinarySI)
	mountVolume := corev1.Volume{
		Name: HomeMountVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{
			Medium:    corev1.StorageMediumMemory,
			SizeLimit: mountSize,
		},
	}

	args := []string{
		"mount-home",
		"--block-device=" + HomeBlockDevicePath,
		"--mount-path=" + mountPath,
		"--ready-file=" + readyFile,
	}
	if readOnly {
		args = append(args, "--read-only")
	} else {
		args = append(args,
			fmt.Sprintf("--uid=%d", uid),
			fmt.Sprintf("--gid=%d", gid),
		)
	}

	bidirectional := corev1.MountPropagationBidirectional
	restartAlways := corev1.ContainerRestartPolicyAlways

	sidecar := corev1.Container{
		Name:          MountHomeContainerName,
		Image:         rcKubeImage,
		RestartPolicy: &restartAlways,
		Command:       []string{rcKubeImageExecutable},
		Args:          args,
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("10m"),
				corev1.ResourceMemory: resource.MustParse("32Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("200m"),
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			},
		},
		VolumeDevices: []corev1.VolumeDevice{
			{
				Name:       homeVolume,
				DevicePath: HomeBlockDevicePath,
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:             HomeMountVolumeName,
				MountPath:        mountParentDir,
				MountPropagation: &bidirectional,
			},
		},
		StartupProbe: &corev1.Probe{
			Exec: &corev1.ExecAction{
				Command: []string{
					"test",
					"-f",
					readyFile,
				},
			},
			PeriodSeconds:    1,
			TimeoutSeconds:   2,
			FailureThreshold: 60,
		},
		SecurityContext: &corev1.SecurityContext{
			Privileged:   ptr.To(true),
			RunAsNonRoot: ptr.To(false),
			RunAsUser:    ptr.To[int64](0),
			RunAsGroup:   ptr.To[int64](0),
		},
	}

	return sidecar, mountVolume
}

// HomeBlockVolumeMount returns the HostToContainer mount of HomeMountVolumeName
// at mountParentDir so sibling containers observe the ext4 filesystem mounted
// by mount-home at mountPath (inside mountParentDir).
func HomeBlockVolumeMount(mountParentDir string, readOnly bool) corev1.VolumeMount {
	propagation := corev1.MountPropagationHostToContainer

	return corev1.VolumeMount{
		Name:             HomeMountVolumeName,
		MountPath:        mountParentDir,
		ReadOnly:         readOnly,
		MountPropagation: &propagation,
	}
}
