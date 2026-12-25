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

package podspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
)

func TestNewMountBlockContainer(t *testing.T) {
	t.Parallel()

	t.Run("names the containers of several Block volumes apart", func(t *testing.T) {
		t.Parallel()

		home := blockmount.BlockMount{
			Name:          HomeVolumeName,
			PVCVolumeName: HomeVolumeName,
			MountPath:     testLinuxHome,
			RCKubeImage:   testRCKubeImage,
			UID:           1000,
			GID:           1000,
		}
		cache := blockmount.BlockMount{
			Name:          "cache",
			PVCVolumeName: "cache-pvc",
			MountPath:     "/mnt/cache/store",
			RCKubeImage:   testRCKubeImage,
			UID:           1000,
			GID:           1000,
			ReadOnly:      true,
		}

		homeSidecar, homeBridge := NewMountBlockContainer(home)
		cacheSidecar, cacheBridge := NewMountBlockContainer(cache)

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
	})

	t.Run("deep-copies explicit Resources override including empty requirements", func(t *testing.T) {
		t.Parallel()

		override := &corev1.ResourceRequirements{}
		bm := blockmount.BlockMount{
			Name:          HomeVolumeName,
			PVCVolumeName: HomeVolumeName,
			MountPath:     testLinuxHome,
			RCKubeImage:   testRCKubeImage,
			UID:           1000,
			GID:           1000,
			Resources:     override,
		}

		sidecar, _ := NewMountBlockContainer(bm)
		assert.Empty(t, sidecar.Resources.Requests)
		assert.Empty(t, sidecar.Resources.Limits)
	})
}
