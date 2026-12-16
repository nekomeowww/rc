package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/podvolume"
)

func TestWorkspacePodHomeBlockVolume(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata:        metav1.ObjectMeta{Name: "ws-block", Namespace: "ns"},
		Image:           "runner:latest",
		HomeClaim:       "ws-block-home",
		RCKubeImage:     testRCKubeImage,
		HomeBlockVolume: true,
		SeedHome:        true,
		AdditionalMounts: []corev1.VolumeMount{
			{Name: "cred", MountPath: "/home/agent/.codex/auth.json", SubPath: "auth.json"},
		},
		AdditionalVolumes: []corev1.Volume{
			{Name: "cred", EmptyDir: &corev1.EmptyDirVolumeSource{}},
		},
	})
	require.NoError(t, err)

	expectedBlock := podvolume.BlockMount{Name: homeVolumeName, PVCVolumeName: homeVolumeName, MountPath: "/home/agent"}

	// Verify rc-mount-home and rc-runtime guest tmpfs volumes and rc-kube-bin ImageVolume exist alongside home PVC volume.
	var hasHomePVC, hasHomeMount, hasRCKubeImage, hasRuntimeMem bool

	for _, v := range pod.Spec.Volumes {
		if v.Name == homeVolumeName && v.PersistentVolumeClaim != nil {
			hasHomePVC = true
		}

		if v.Name == expectedBlock.BridgeVolumeName() && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory {
			hasHomeMount = true
		}

		if v.Name == rcKubeVolumeName && v.EmptyDir == nil && v.Image != nil && v.Image.Reference == testRCKubeImage && v.Image.PullPolicy == corev1.PullIfNotPresent {
			hasRCKubeImage = true
		}

		if v.Name == runtimeVolumeName && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory && v.EmptyDir.SizeLimit != nil && v.EmptyDir.SizeLimit.String() == runtimeVolumeSizeLimit {
			hasRuntimeMem = true
		}
	}

	assert.True(t, hasHomePVC, "home PVC volume should be attached")
	assert.True(t, hasHomeMount, "guest tmpfs bridge volume should be attached")
	assert.True(t, hasRCKubeImage, "rc-kube-bin should use ImageVolume referencing rc-kube image")
	assert.True(t, hasRuntimeMem, "rc-runtime should use Memory emptyDir with 64Mi limit")

	// Verify mount-home runs before seed-home and prepare-home-mounts without installing rc-kube.
	require.Len(t, pod.Spec.InitContainers, 3)
	mountHome := pod.Spec.InitContainers[0]
	assert.Equal(t, expectedBlock.ContainerName(), mountHome.Name)
	require.NotNil(t, mountHome.RestartPolicy)
	assert.Equal(t, corev1.ContainerRestartPolicyAlways, *mountHome.RestartPolicy)
	assert.Equal(t, testRCKubeImage, mountHome.Image)
	assert.NotContains(t, mountHome.Args, "--install-dir="+RCKubeDirectory)
	require.Len(t, mountHome.VolumeDevices, 1)
	assert.Equal(t, homeVolumeName, mountHome.VolumeDevices[0].Name)
	assert.Equal(t, expectedBlock.DevicePath(), mountHome.VolumeDevices[0].DevicePath)
	require.Len(t, mountHome.VolumeMounts, 1)
	assert.Equal(t, expectedBlock.BridgeVolumeName(), mountHome.VolumeMounts[0].Name)
	assert.Equal(t, "/home", mountHome.VolumeMounts[0].MountPath)
	require.NotNil(t, mountHome.VolumeMounts[0].MountPropagation)
	assert.Equal(t, corev1.MountPropagationBidirectional, *mountHome.VolumeMounts[0].MountPropagation)

	// Verify seed-home uses HostToContainer on seedHomeMountPath and targets /mnt/rc/seed-home/agent.
	seed := pod.Spec.InitContainers[1]
	assert.Equal(t, SeedHomeContainerName, seed.Name)
	assert.Contains(t, seed.Command, "/mnt/rc/seed-home/agent")
	require.NotNil(t, seed.VolumeMounts[0].MountPropagation)
	assert.Equal(t, corev1.MountPropagationHostToContainer, *seed.VolumeMounts[0].MountPropagation)

	assert.Equal(t, PrepareHomeMountsContainerName, pod.Spec.InitContainers[2].Name)

	// Verify main runtime container mounts bridge volume at /home with HostToContainer (and remains non-privileged).
	require.Len(t, pod.Spec.Containers, 1)
	main := pod.Spec.Containers[0]
	assert.Equal(t, expectedBlock.BridgeVolumeName(), main.VolumeMounts[0].Name)
	assert.Equal(t, "/home", main.VolumeMounts[0].MountPath)
	require.NotNil(t, main.VolumeMounts[0].MountPropagation)
	assert.Equal(t, corev1.MountPropagationHostToContainer, *main.VolumeMounts[0].MountPropagation)
	assert.Empty(t, main.VolumeDevices, "main container should not receive raw block device")
	require.NotNil(t, main.ReadinessProbe)
	assert.Equal(t, int32(1), main.ReadinessProbe.PeriodSeconds)
	assert.True(t, PodUsesBlockHomeVolume(pod))
}

func TestWorkspacePodFilesystemUsesImageVolumeAndRuntimeTmpfs(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata:        metav1.ObjectMeta{Name: "ws-fs", Namespace: "ns"},
		Image:           "runner:latest",
		HomeClaim:       "ws-fs-home",
		RCKubeImage:     testRCKubeImage,
		HomeBlockVolume: false,
	})
	require.NoError(t, err)

	assert.Empty(t, pod.Spec.InitContainers)
	require.Len(t, pod.Spec.Containers, 1)
	require.NotNil(t, pod.Spec.Containers[0].ReadinessProbe)
	assert.Equal(t, int32(1), pod.Spec.Containers[0].ReadinessProbe.PeriodSeconds)

	volumesByName := make(map[string]corev1.Volume, len(pod.Spec.Volumes))
	for _, v := range pod.Spec.Volumes {
		volumesByName[v.Name] = v
	}

	assert.Nil(t, volumesByName[rcKubeVolumeName].EmptyDir)
	require.NotNil(t, volumesByName[rcKubeVolumeName].Image)
	assert.Equal(t, testRCKubeImage, volumesByName[rcKubeVolumeName].Image.Reference)
	assert.Equal(t, corev1.PullIfNotPresent, volumesByName[rcKubeVolumeName].Image.PullPolicy)
	require.NotNil(t, volumesByName[runtimeVolumeName].EmptyDir)
	assert.Equal(t, corev1.StorageMediumMemory, volumesByName[runtimeVolumeName].EmptyDir.Medium)
	assert.False(t, PodUsesBlockHomeVolume(pod))
	assert.False(t, PodUsesBlockHomeVolume(nil))
}
