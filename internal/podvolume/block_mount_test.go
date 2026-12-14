package podvolume

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

const (
	testBlockHomeName    = "home"
	testBlockRCKubeImage = "rc-kube:latest"
)

func TestBlockMountDeterministicMultiVolumeNaming(t *testing.T) {
	t.Parallel()

	home := BlockMount{
		Name:          testBlockHomeName,
		PVCVolumeName: testBlockHomeName,
		MountPath:     "/home/agent",
		RCKubeImage:   testBlockRCKubeImage,
		UID:           1000,
		GID:           1000,
	}
	cache := BlockMount{
		Name:          "cache",
		PVCVolumeName: "cache-pvc",
		MountPath:     "/mnt/cache/store",
		RCKubeImage:   testBlockRCKubeImage,
		UID:           1000,
		GID:           1000,
		ReadOnly:      true,
	}

	homeSidecar, homeBridge := home.Sidecar()
	cacheSidecar, cacheBridge := cache.Sidecar()

	assert.Equal(t, "mount-home", homeSidecar.Name)
	assert.Equal(t, "mount-cache", cacheSidecar.Name)
	assert.Equal(t, "rc-mount-home", homeBridge.Name)
	assert.Equal(t, "rc-mount-cache", cacheBridge.Name)
	assert.Equal(t, "/dev/rc-block-home", home.DevicePath())
	assert.Equal(t, "/dev/rc-block-cache", cache.DevicePath())

	assert.Contains(t, homeSidecar.Args, "mount-block")
	assert.Contains(t, homeSidecar.Args, "--uid=1000")
	assert.NotContains(t, homeSidecar.Args, "--read-only")

	assert.Contains(t, cacheSidecar.Args, "--read-only")
	assert.NotContains(t, cacheSidecar.Args, "--uid=1000")

	require.NotNil(t, homeBridge.EmptyDir)
	assert.Equal(t, corev1.StorageMediumMemory, homeBridge.EmptyDir.Medium)

	consumer := home.ConsumerMount(false)
	assert.Equal(t, "rc-mount-home", consumer.Name)
	assert.Equal(t, "/home", consumer.MountPath)
	require.NotNil(t, consumer.MountPropagation)
	assert.Equal(t, corev1.MountPropagationHostToContainer, *consumer.MountPropagation)

	assert.NotContains(t, homeSidecar.Resources.Limits, corev1.ResourceCPU, "mount-home should not throttle mkfs/mount/install with a CPU limit")
	assert.Equal(t, "10m", homeSidecar.Resources.Requests.Cpu().String())
	assert.Equal(t, "128Mi", homeSidecar.Resources.Limits.Memory().String())
}

func TestBlockMountSidecarWithInstallDir(t *testing.T) {
	t.Parallel()

	home := BlockMount{
		Name:              testBlockHomeName,
		PVCVolumeName:     testBlockHomeName,
		MountPath:         "/home/agent",
		RCKubeImage:       testBlockRCKubeImage,
		UID:               1000,
		GID:               1000,
		InstallDir:        "/opt/rc/bin",
		InstallVolumeName: "rc-kube-bin",
	}

	sidecar, _ := home.Sidecar()
	assert.Contains(t, sidecar.Args, "--install-dir=/opt/rc/bin")
	require.Len(t, sidecar.VolumeMounts, 2)
	assert.Equal(t, "rc-kube-bin", sidecar.VolumeMounts[1].Name)
	assert.Equal(t, "/opt/rc/bin", sidecar.VolumeMounts[1].MountPath)
	assert.False(t, sidecar.VolumeMounts[1].ReadOnly)
}
