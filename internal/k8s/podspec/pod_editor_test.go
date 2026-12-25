package podspec

import (
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

func TestEnvironmentEditorPodBlockVolume(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("wires mount-home sidecar for home editor without memory limit", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ed-home-block",
				Namespace: "ns",
			},
			Image:       testBlockRunnerImage,
			HomeClaim:   "ed-home-pvc",
			RCKubeImage: testRCKubeImage,
			BlockVolume: true,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.InitContainers, 2)

		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		assert.Equal(t, sudoersContainerName, pod.Spec.InitContainers[1].Name)
		assert.Empty(t, mountHome.Resources.Limits)
		require.Len(t, mountHome.VolumeDevices, 1)
		assert.Equal(t, homeVolumeName, mountHome.VolumeDevices[0].Name)

		main := pod.Spec.Containers[0]
		assert.Equal(t, "rc-mount-home", main.VolumeMounts[0].Name)
		assert.Equal(t, "/home", main.VolumeMounts[0].MountPath)
		require.NotNil(t, main.VolumeMounts[0].MountPropagation)
		assert.Equal(t, corev1.MountPropagationHostToContainer, *main.VolumeMounts[0].MountPropagation)
		assert.True(t, PodUsesBlockHomeVolume(pod))
	})

	t.Run("wires mount-home sidecar for prefix editor with memory limit", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ed-prefix-block",
				Namespace: "ns",
			},
			Image:       testBlockRunnerImage,
			HomeClaim:   "ed-prefix-pvc",
			RCKubeImage: testRCKubeImage,
			PrefixPath:  testPrefixPath,
			BlockVolume: true,
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
			},
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.InitContainers, 2)

		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		assert.Contains(t, mountHome.Args, "--mount-path=/opt/rc/envs/py")
		assert.Equal(t, resource.MustParse("128Mi"), mountHome.Resources.Limits[corev1.ResourceMemory])

		main := pod.Spec.Containers[0]
		assert.Equal(t, "rc-mount-home", main.VolumeMounts[0].Name)
		assert.Equal(t, "/opt/rc/envs", main.VolumeMounts[0].MountPath)
		assert.Equal(t, editorHomeVolumeName, main.VolumeMounts[1].Name)
		assert.Equal(t, "/home/agent", main.VolumeMounts[1].MountPath)
	})
}

func TestLinuxEditorPodOfAPrefixEnvironmentMountsTheDraftAtItsPrefix(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
		Metadata:    metav1.ObjectMeta{Name: testProcessName},
		Image:       testWindowsImage,
		HomeClaim:   testProcessName,
		RCKubeImage: testRCKubeImage,
		PrefixPath:  testPrefixPath,
		Env: []corev1.EnvVar{
			{
				Name:  "MISE_DATA_DIR",
				Value: testPrefixPath + "/.tools",
			},
		},
	})
	require.NoError(t, err)

	container := pod.Spec.Containers[0]
	draft, found := lo.Find(container.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.Name == homeVolumeName })
	require.True(t, found)
	assert.Equal(t, testPrefixPath, draft.MountPath, "edit where the build and Workspaces mount the volume")

	home, found := lo.Find(container.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.MountPath == testLinuxHome })
	require.True(t, found, "the home is scratch space")
	volume, found := lo.Find(pod.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == home.Name })
	require.True(t, found)
	assert.NotNil(t, volume.EmptyDir)
	assert.Contains(t, container.Env, corev1.EnvVar{Name: "RC_ENV_PREFIX", Value: testPrefixPath})
	assert.Contains(t, container.Env, corev1.EnvVar{Name: "MISE_DATA_DIR", Value: testPrefixPath + "/.tools"})
	require.NotNil(t, pod.Spec.AutomountServiceAccountToken)
	assert.False(t, *pod.Spec.AutomountServiceAccountToken, "editor Pods must not automount a ServiceAccount token")
}

func TestEnvironmentEditorPod(t *testing.T) {
	t.Parallel()

	t.Run("sets the termination grace period", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ed",
				Namespace: "ns",
			},
			Image:       testBlockRunnerImage,
			HomeClaim:   "ed-home-pvc",
			RCKubeImage: testRCKubeImage,
		})
		require.NoError(t, err)

		assert.Equal(t, ptr.To(int64(podmanifest.TerminationGracePeriod.Seconds())), pod.Spec.TerminationGracePeriodSeconds)
	})
}
