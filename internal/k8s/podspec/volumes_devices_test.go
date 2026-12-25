package podspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestWorkspacePodDevicesMount(t *testing.T) {
	t.Parallel()

	const devicesSecret = "rc-workspace-dev-devices"

	t.Run("computes platform mount path", func(t *testing.T) {
		t.Parallel()

		linuxRT, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)
		assert.Equal(t, "/run/rc/devices", linuxRT.DevicesMountPath())

		winRT, err := Resolve(Target{OS: corev1.Windows})
		require.NoError(t, err)
		assert.Equal(t, `C:\run\rc\devices`, winRT.DevicesMountPath())
	})

	t.Run("mounts optional projected Secret on Linux runtime container only", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-dev",
				Namespace: testNamespace,
			},
			Image:             testDataPlaneRunnerImage,
			HomeClaim:         "ws-dev-home",
			RCKubeImage:       testDataPlaneRCKubeImage,
			DevicesSecretName: devicesSecret,
			Features:          dockerFeatures(runtimedef.DockerModeUnprivileged),
			Docker: &WorkspaceDockerPodConfig{
				Image: testDinD28Image,
			},
		})
		require.NoError(t, err)

		var devVol *corev1.Volume

		for i := range pod.Spec.Volumes {
			if pod.Spec.Volumes[i].Name == DevicesVolumeName {
				devVol = &pod.Spec.Volumes[i]
				break
			}
		}

		require.NotNil(t, devVol, "expected rc-devices volume on Pod")
		require.NotNil(t, devVol.Projected, "expected Projected volume source")
		require.NotNil(t, devVol.Projected.DefaultMode)
		assert.Equal(t, devicesSecretMode, *devVol.Projected.DefaultMode)
		require.Len(t, devVol.Projected.Sources, 1)
		require.NotNil(t, devVol.Projected.Sources[0].Secret)
		assert.Equal(t, devicesSecret, devVol.Projected.Sources[0].Secret.Name)
		require.NotNil(t, devVol.Projected.Sources[0].Secret.Optional)
		assert.True(t, *devVol.Projected.Sources[0].Secret.Optional)

		require.Len(t, pod.Spec.Containers, 1)

		var devMount *corev1.VolumeMount

		for i := range pod.Spec.Containers[0].VolumeMounts {
			if pod.Spec.Containers[0].VolumeMounts[i].Name == DevicesVolumeName {
				devMount = &pod.Spec.Containers[0].VolumeMounts[i]
				break
			}
		}

		require.NotNil(t, devMount, "expected rc-devices mount on runtime container")
		assert.Equal(t, "/run/rc/devices", devMount.MountPath)
		assert.True(t, devMount.ReadOnly)
		assert.Empty(t, devMount.SubPath)

		var dockerSidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == DockerContainerName {
				dockerSidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, dockerSidecar, "expected docker sidecar initContainer to be present")

		for _, initContainer := range pod.Spec.InitContainers {
			for _, mount := range initContainer.VolumeMounts {
				assert.NotEqual(t, DevicesVolumeName, mount.Name,
					"init/sidecar container %s must not mount rc-devices", initContainer.Name)
			}
		}
	})

	t.Run("mounts optional projected Secret on Windows runtime container", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Windows})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-win",
				Namespace: testNamespace,
			},
			Image:             "example.com/rc/windows-runner:latest",
			HomeClaim:         "ws-win-home",
			DevicesSecretName: devicesSecret,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)

		var devMount *corev1.VolumeMount

		for i := range pod.Spec.Containers[0].VolumeMounts {
			if pod.Spec.Containers[0].VolumeMounts[i].Name == DevicesVolumeName {
				devMount = &pod.Spec.Containers[0].VolumeMounts[i]
				break
			}
		}

		require.NotNil(t, devMount)
		assert.Equal(t, `C:\run\rc\devices`, devMount.MountPath)
		assert.True(t, devMount.ReadOnly)
		assert.Empty(t, devMount.SubPath)
	})

	t.Run("omits volume and mount when DevicesSecretName is empty", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "warm-slot",
				Namespace: testNamespace,
			},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "warm-slot-home",
			RCKubeImage: testDataPlaneRCKubeImage,
		})
		require.NoError(t, err)

		for _, vol := range pod.Spec.Volumes {
			assert.NotEqual(t, DevicesVolumeName, vol.Name)
		}

		require.Len(t, pod.Spec.Containers, 1)

		for _, mount := range pod.Spec.Containers[0].VolumeMounts {
			assert.NotEqual(t, DevicesVolumeName, mount.Name)
		}
	})

	t.Run("rejects DevicesSecretName on Darwin", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{OS: Darwin})
		require.NoError(t, err)

		_, err = runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-mac",
				Namespace: testNamespace,
			},
			Image:             "example.com/rc/macos-runner:latest",
			HomeHostPath:      "/Users/agent/home",
			DevicesSecretName: devicesSecret,
		})
		require.Error(t, err)
		assert.EqualError(t, err, "darwin Workspace runtimes do not support device attachments")
	})

	t.Run("rejects DevicesSecretName on Hyper-V VM", func(t *testing.T) {
		t.Parallel()

		runtime, err := Resolve(Target{
			OS: corev1.Windows,
			Placement: Placement{
				NodeSelector: map[string]string{
					VirtualKubeletProviderKey: HyperVVirtualKubeletProvider,
				},
			},
		})
		require.NoError(t, err)

		_, err = runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-hyperv",
				Namespace: testNamespace,
			},
			Image:             "example.com/rc/win11:base",
			DevicesSecretName: devicesSecret,
		})
		require.Error(t, err)
		assert.EqualError(t, err, "device attachments require a runtime that supports device mounts")
	})
}
