package podspec

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/pkg/needy"
)

// NeedyInstallContainerName copies needy into NeedyDirectory.
const NeedyInstallContainerName = "needy-install"

// needyInjection copies needy from the needy image into an emptyDir, as
// rcKubeInjection does for rc-kube, so the Workspace image needs no needy of
// its own and runs the version that matches the namespace's daemon.
func needyInjection(image string) (corev1.Container, corev1.Volume, corev1.VolumeMount) {
	install := corev1.Container{
		Name:  NeedyInstallContainerName,
		Image: image,
		Command: []string{
			"cp",
			needy.ImageExecutable,
			NeedyDirectory + "/needy",
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      needyVolumeName,
				MountPath: NeedyDirectory,
			},
		},
		SecurityContext: ContainerSecurityContext(corev1.Linux),
	}
	volume := corev1.Volume{
		Name:     needyVolumeName,
		EmptyDir: &corev1.EmptyDirVolumeSource{},
	}
	mount := corev1.VolumeMount{
		Name:      needyVolumeName,
		MountPath: NeedyDirectory,
		ReadOnly:  true,
	}

	return install, volume, mount
}

// needyVolumeName is the emptyDir that holds the injected needy.
const needyVolumeName = "needy-bin"
