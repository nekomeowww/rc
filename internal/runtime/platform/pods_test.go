package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/podvolume"
)

const (
	testGPUClaimName      = "gpu"
	testExistingClaimName = "existing-claim"
)

func TestValidateWorkspacePodIntent(t *testing.T) {
	t.Parallel()

	t.Run("rejects unprivileged docker sidecar with block-mode volume on Linux", func(t *testing.T) {
		t.Parallel()

		err := validateWorkspacePodIntent(corev1.Linux, WorkspacePodIntent{
			Docker: &WorkspaceDockerPodConfig{
				Image:        testDinD28Image,
				Unprivileged: true,
				BlockVolume:  true,
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unprivileged docker sidecar")
	})

	t.Run("accepts unprivileged docker sidecar without block-mode volume on Linux", func(t *testing.T) {
		t.Parallel()

		err := validateWorkspacePodIntent(corev1.Linux, WorkspacePodIntent{
			Docker: &WorkspaceDockerPodConfig{
				Image:        testDinD28Image,
				Unprivileged: true,
			},
		})
		require.NoError(t, err)
	})

	nonLinuxOSes := []corev1.OSName{
		corev1.Windows,
		Darwin,
	}

	for _, osName := range nonLinuxOSes {
		t.Run("rejects HostUsers on "+string(osName), func(t *testing.T) {
			t.Parallel()

			err := validateWorkspacePodIntent(osName, WorkspacePodIntent{
				HostUsers: ptr.To(false),
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "hostUsers")
		})

		t.Run("rejects PodResourceClaims on "+string(osName), func(t *testing.T) {
			t.Parallel()

			err := validateWorkspacePodIntent(osName, WorkspacePodIntent{
				PodResourceClaims: []corev1.PodResourceClaim{
					{
						Name:              testGPUClaimName,
						ResourceClaimName: ptr.To("ws-gpu"),
					},
				},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "pod resource claims")
		})

		t.Run("rejects ContainerResourceClaims on "+string(osName), func(t *testing.T) {
			t.Parallel()

			err := validateWorkspacePodIntent(osName, WorkspacePodIntent{
				ContainerResourceClaims: []corev1.ResourceClaim{
					{
						Name: testGPUClaimName,
					},
				},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "container resource claims")
		})

		t.Run("rejects AdditionalBlockMounts on "+string(osName), func(t *testing.T) {
			t.Parallel()

			err := validateWorkspacePodIntent(osName, WorkspacePodIntent{
				AdditionalBlockMounts: []podvolume.BlockMount{
					{
						Name:          testBlockEnvName,
						PVCVolumeName: testBlockEnvName,
						MountPath:     testPrefixPath,
					},
				},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "additional block mounts")
		})
	}
}

func TestWorkspacePodHostUsersAndResourceClaims(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("deep-copies HostUsers, PodResourceClaims, and ContainerResourceClaims without mutating intent", func(t *testing.T) {
		t.Parallel()

		hostUsers := false
		claimTemplate := "ws-gpu-template"
		existingClaims := make([]corev1.ResourceClaim, 1, 4)
		existingClaims[0] = corev1.ResourceClaim{Name: testExistingClaimName}

		podClaims := []corev1.PodResourceClaim{
			{
				Name:                      testGPUClaimName,
				ResourceClaimTemplateName: &claimTemplate,
			},
		}

		intent := WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-dra", Namespace: "dra-ns"},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "ws-dra-home",
			RCKubeImage: testDataPlaneRCKubeImage,
			HostUsers:   &hostUsers,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU: resource.MustParse("2"),
				},
				Claims: existingClaims,
			},
			PodResourceClaims: podClaims,
			ContainerResourceClaims: []corev1.ResourceClaim{
				{
					Name:    testGPUClaimName,
					Request: testGPUClaimName,
				},
			},
		}

		pod, err := runtime.WorkspacePod(intent)
		require.NoError(t, err)

		require.NotNil(t, pod.Spec.HostUsers)
		assert.False(t, *pod.Spec.HostUsers)
		assert.NotSame(t, intent.HostUsers, pod.Spec.HostUsers)

		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, testGPUClaimName, pod.Spec.ResourceClaims[0].Name)
		require.NotNil(t, pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)
		assert.Equal(t, claimTemplate, *pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)
		assert.NotSame(t, intent.PodResourceClaims[0].ResourceClaimTemplateName, pod.Spec.ResourceClaims[0].ResourceClaimTemplateName)

		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, []corev1.ResourceClaim{
			{Name: testExistingClaimName},
			{Name: testGPUClaimName, Request: testGPUClaimName},
		}, pod.Spec.Containers[0].Resources.Claims)

		// Verify caller's intent slices and maps were not mutated by AttachToContainer or DeepCopy.
		assert.Equal(t, []corev1.ResourceClaim{{Name: testExistingClaimName}}, intent.Resources.Claims)
		assert.Len(t, existingClaims, 1)

		// Mutating rendered Pod fields must not affect caller intent.
		*pod.Spec.HostUsers = true
		assert.False(t, *intent.HostUsers)

		*pod.Spec.ResourceClaims[0].ResourceClaimTemplateName = "mutated-template"
		assert.Equal(t, "ws-gpu-template", *intent.PodResourceClaims[0].ResourceClaimTemplateName)

		pod.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU] = resource.MustParse("8")
		assert.Equal(t, resource.MustParse("2"), intent.Resources.Requests[corev1.ResourceCPU])
	})

	t.Run("attaches ContainerResourceClaims to both runtime container and docker sidecar", func(t *testing.T) {
		t.Parallel()

		claimName := "ws-dind-gpu"
		intent := WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-dind-dra", Namespace: "dra-ns"},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "ws-dind-dra-home",
			RCKubeImage: testDataPlaneRCKubeImage,
			Docker: &WorkspaceDockerPodConfig{
				Image:        testDinD28Image,
				Unprivileged: true,
			},
			PodResourceClaims: []corev1.PodResourceClaim{
				{
					Name:              testGPUClaimName,
					ResourceClaimName: &claimName,
				},
			},
			ContainerResourceClaims: []corev1.ResourceClaim{
				{
					Name:    testGPUClaimName,
					Request: testGPUClaimName,
				},
			},
		}

		pod, err := runtime.WorkspacePod(intent)
		require.NoError(t, err)

		expectedClaims := []corev1.ResourceClaim{{Name: testGPUClaimName, Request: testGPUClaimName}}

		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, expectedClaims, pod.Spec.Containers[0].Resources.Claims)

		var sidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == DockerContainerName {
				sidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, sidecar)
		assert.Equal(t, expectedClaims, sidecar.Resources.Claims)
		assert.Empty(t, intent.Resources.Claims)
	})
}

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
			Docker: &WorkspaceDockerPodConfig{
				Image:        testDinD28Image,
				Unprivileged: true,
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
}
