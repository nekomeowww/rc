package podvolume

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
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

	assert.NotContains(t, homeSidecar.Resources.Limits, corev1.ResourceCPU, "mount-home should not throttle mkfs/mount with a CPU limit")
	assert.Equal(t, "10m", homeSidecar.Resources.Requests.Cpu().String())
	assert.Equal(t, "128Mi", homeSidecar.Resources.Limits.Memory().String())
}

// ROOT CAUSE:
//
// BlockMount.Sidecar previously hardcoded Limits.Memory=128Mi and Requests
// (10m CPU, 32Mi memory). When a Pod had no memory limit under Kata CLH,
// 128Mi became the sole memory limit and capped the entire microVM to ~130MiB.
// When PodLevelResources was active, those hardcoded container resources leaked
// CPU/memory requests and collided with pod.Spec.Resources.
//
// SidecarResourcesForPod and BlockMount.Resources now adapt sidecar container
// resources to the Pod's resource model.
func TestSidecarResourcesForPod(t *testing.T) {
	t.Parallel()

	t.Run("omits memory limit when parent intent has no memory limit", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{}, false)
		assert.Equal(t, resource.MustParse("10m"), res.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), res.Requests[corev1.ResourceMemory])
		assert.Empty(t, res.Limits)
	})

	t.Run("omits memory limit when parent intent has zero memory limit", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("0"),
			},
		}, false)
		assert.Empty(t, res.Limits)
		assert.Equal(t, resource.MustParse("32Mi"), res.Requests[corev1.ResourceMemory])
	})

	t.Run("keeps default 128Mi memory limit when parent intent sets container memory limit", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		}, false)
		assert.Equal(t, DefaultSidecarResources(), res)
	})

	t.Run("clears container CPU and memory when PodLevelResources sets memory only", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		}, true)
		assert.Empty(t, res.Requests)
		assert.Empty(t, res.Limits)
	})

	t.Run("omits memory limit when PodLevelResources is enabled but parent has no CPU or memory", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				"nvidia.com/gpu": resource.MustParse("1"),
			},
		}, true)
		assert.Equal(t, resource.MustParse("10m"), res.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), res.Requests[corev1.ResourceMemory])
		assert.Empty(t, res.Limits)
	})

	t.Run("Sidecar deep-copies explicit Resources override including empty requirements", func(t *testing.T) {
		t.Parallel()

		override := &corev1.ResourceRequirements{}
		bm := BlockMount{
			Name:          testBlockHomeName,
			PVCVolumeName: testBlockHomeName,
			MountPath:     "/home/agent",
			RCKubeImage:   testBlockRCKubeImage,
			UID:           1000,
			GID:           1000,
			Resources:     override,
		}

		sidecar, _ := bm.Sidecar()
		assert.Empty(t, sidecar.Resources.Requests)
		assert.Empty(t, sidecar.Resources.Limits)
	})
}
