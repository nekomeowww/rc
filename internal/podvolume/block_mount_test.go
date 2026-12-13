package podvolume

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestBlockMountDeterministicMultiVolumeNaming(t *testing.T) {
	t.Parallel()

	home := BlockMount{
		Name:          "home",
		PVCVolumeName: "home",
		MountPath:     "/home/agent",
		RCKubeImage:   "rc-kube:latest",
		UID:           1000,
		GID:           1000,
	}
	cache := BlockMount{
		Name:          "cache",
		PVCVolumeName: "cache-pvc",
		MountPath:     "/mnt/cache/store",
		RCKubeImage:   "rc-kube:latest",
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
}
