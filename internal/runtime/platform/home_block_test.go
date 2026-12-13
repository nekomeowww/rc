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
		RCKubeImage:     "rc-kube:latest",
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

	// Verify rc-mount-home guest tmpfs volume exists alongside home PVC volume.
	var hasHomePVC, hasHomeMount bool

	for _, v := range pod.Spec.Volumes {
		if v.Name == homeVolumeName && v.PersistentVolumeClaim != nil {
			hasHomePVC = true
		}

		if v.Name == expectedBlock.BridgeVolumeName() && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory {
			hasHomeMount = true
		}
	}

	assert.True(t, hasHomePVC, "home PVC volume should be attached")
	assert.True(t, hasHomeMount, "guest tmpfs bridge volume should be attached")

	// Verify mount-home native sidecar runs after rc-kube-install and before seed-home and prepare-home-mounts.
	require.GreaterOrEqual(t, len(pod.Spec.InitContainers), 4)
	assert.Equal(t, RCKubeInstallContainerName, pod.Spec.InitContainers[0].Name)
	mountHome := pod.Spec.InitContainers[1]
	assert.Equal(t, expectedBlock.ContainerName(), mountHome.Name)
	require.NotNil(t, mountHome.RestartPolicy)
	assert.Equal(t, corev1.ContainerRestartPolicyAlways, *mountHome.RestartPolicy)
	assert.Equal(t, "rc-kube:latest", mountHome.Image)
	require.Len(t, mountHome.VolumeDevices, 1)
	assert.Equal(t, homeVolumeName, mountHome.VolumeDevices[0].Name)
	assert.Equal(t, expectedBlock.DevicePath(), mountHome.VolumeDevices[0].DevicePath)
	require.Len(t, mountHome.VolumeMounts, 1)
	assert.Equal(t, expectedBlock.BridgeVolumeName(), mountHome.VolumeMounts[0].Name)
	assert.Equal(t, "/home", mountHome.VolumeMounts[0].MountPath)
	require.NotNil(t, mountHome.VolumeMounts[0].MountPropagation)
	assert.Equal(t, corev1.MountPropagationBidirectional, *mountHome.VolumeMounts[0].MountPropagation)

	// Verify seed-home uses HostToContainer on seedHomeMountPath and targets /mnt/rc/seed-home/agent.
	seed := pod.Spec.InitContainers[2]
	assert.Equal(t, SeedHomeContainerName, seed.Name)
	assert.Contains(t, seed.Command, "/mnt/rc/seed-home/agent")
	require.NotNil(t, seed.VolumeMounts[0].MountPropagation)
	assert.Equal(t, corev1.MountPropagationHostToContainer, *seed.VolumeMounts[0].MountPropagation)

	// Verify main runtime container mounts bridge volume at /home with HostToContainer (and remains non-privileged).
	require.Len(t, pod.Spec.Containers, 1)
	main := pod.Spec.Containers[0]
	assert.Equal(t, expectedBlock.BridgeVolumeName(), main.VolumeMounts[0].Name)
	assert.Equal(t, "/home", main.VolumeMounts[0].MountPath)
	require.NotNil(t, main.VolumeMounts[0].MountPropagation)
	assert.Equal(t, corev1.MountPropagationHostToContainer, *main.VolumeMounts[0].MountPropagation)
	assert.Empty(t, main.VolumeDevices, "main container should not receive raw block device")
}
