package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	testDockerNamespace = "docker-ns"
	testDinD28Image     = "example.com/dind:28"
)

func TestSplitDockerResources(t *testing.T) {
	t.Parallel()

	t.Run("preserves BestEffort when empty", func(t *testing.T) {
		t.Parallel()

		rt, dk := SplitDockerResources(corev1.ResourceRequirements{})
		assert.Empty(t, rt.Requests)
		assert.Empty(t, rt.Limits)
		assert.Empty(t, dk.Requests)
		assert.Empty(t, dk.Limits)
	})

	t.Run("preserves Guaranteed QoS and exact sum", func(t *testing.T) {
		t.Parallel()

		total := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
				"nvidia.com/gpu":      resource.MustParse("1"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("4"),
				corev1.ResourceMemory: resource.MustParse("8Gi"),
				"nvidia.com/gpu":      resource.MustParse("1"),
			},
		}
		rt, dk := SplitDockerResources(total)

		assert.Equal(t, int64(1000), dk.Requests.Cpu().MilliValue())
		assert.Equal(t, int64(1000), dk.Limits.Cpu().MilliValue())
		assert.Equal(t, int64(3000), rt.Requests.Cpu().MilliValue())
		assert.Equal(t, int64(3000), rt.Limits.Cpu().MilliValue())

		assert.Equal(t, int64(2<<30), dk.Requests.Memory().Value())
		assert.Equal(t, int64(2<<30), dk.Limits.Memory().Value())
		assert.Equal(t, int64(6<<30), rt.Requests.Memory().Value())
		assert.Equal(t, int64(6<<30), rt.Limits.Memory().Value())

		_, gpuOnDocker := dk.Requests["nvidia.com/gpu"]
		assert.False(t, gpuOnDocker, "GPU stays on the runtime container")
		assert.Equal(t, resource.MustParse("1"), rt.Requests["nvidia.com/gpu"])
	})

	t.Run("preserves Burstable invariant req <= lim and clamps large values", func(t *testing.T) {
		t.Parallel()

		total := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("16"),
				corev1.ResourceMemory: resource.MustParse("32Gi"),
			},
		}
		rt, dk := SplitDockerResources(total)

		assert.LessOrEqual(t, dk.Requests.Cpu().MilliValue(), dk.Limits.Cpu().MilliValue())
		assert.LessOrEqual(t, rt.Requests.Cpu().MilliValue(), rt.Limits.Cpu().MilliValue())
		assert.Equal(t, int64(500), rt.Requests.Cpu().MilliValue()+dk.Requests.Cpu().MilliValue())
		assert.Equal(t, int64(16000), rt.Limits.Cpu().MilliValue()+dk.Limits.Cpu().MilliValue())
		assert.Equal(t, dockerMaxCPU.MilliValue(), dk.Limits.Cpu().MilliValue(), "clamps docker CPU limit to 2")
		assert.Equal(t, dockerMaxMemory.Value(), dk.Limits.Memory().Value(), "clamps docker memory limit to 4Gi")
	})
}

func TestWorkspacePodDocker(t *testing.T) {
	t.Parallel()

	runtimeClass := "kata-clh-runtime-rs"
	runtime, err := Resolve(Target{OS: corev1.Linux, Placement: Placement{RuntimeClassName: &runtimeClass}})
	require.NoError(t, err)

	t.Run("wires native sidecar with persistent PVC and split resources", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-docker", Namespace: testDockerNamespace},
			Image:       "ghcr.io/nekomeowww/rc/runner:latest",
			HomeClaim:   "ws-docker-home",
			RCKubeImage: "ghcr.io/nekomeowww/rc/rc-kube:latest",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
			},
			Docker: &WorkspaceDockerPodConfig{
				Image:          "docker:27-dind",
				RegistryMirror: "https://mirror.example.com",
				DataClaimName:  "ws-docker-docker",
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.RuntimeClassName)
		assert.Equal(t, runtimeClass, *pod.Spec.RuntimeClassName)

		var sidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			assert.NotEqual(t, DockerFormatContainerName, pod.Spec.InitContainers[i].Name, "filesystem docker volume must not add format-docker-data initContainer")

			if pod.Spec.InitContainers[i].Name == DockerContainerName {
				sidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, sidecar, "expected docker native sidecar in initContainers")
		require.NotNil(t, sidecar.RestartPolicy)
		assert.Equal(t, corev1.ContainerRestartPolicyAlways, *sidecar.RestartPolicy)
		require.NotNil(t, sidecar.SecurityContext)
		require.NotNil(t, sidecar.SecurityContext.Privileged)
		assert.True(t, *sidecar.SecurityContext.Privileged)
		require.NotNil(t, sidecar.SecurityContext.RunAsNonRoot)
		assert.False(t, *sidecar.SecurityContext.RunAsNonRoot)
		require.NotNil(t, sidecar.SecurityContext.RunAsUser)
		assert.Equal(t, int64(0), *sidecar.SecurityContext.RunAsUser)
		assert.Contains(t, sidecar.Args, "--host="+DockerHostEnvValue)
		assert.Contains(t, sidecar.Args, "--group=1000")
		assert.Contains(t, sidecar.Args, "--registry-mirror=https://mirror.example.com")
		require.NotNil(t, sidecar.StartupProbe, "eager docker sidecar keeps StartupProbe so dockerd is ready before rc-kube starts")
		require.NotNil(t, sidecar.StartupProbe.Exec)
		assert.Equal(t, []string{"docker", "-H", DockerHostEnvValue, "info"}, sidecar.StartupProbe.Exec.Command)
		assert.Equal(t, int64(500), sidecar.Resources.Limits.Cpu().MilliValue())
		assert.Equal(t, int64(1<<30), sidecar.Resources.Limits.Memory().Value())

		main := pod.Spec.Containers[0]
		assert.Equal(t, int64(1500), main.Resources.Limits.Cpu().MilliValue())
		assert.Equal(t, int64(3<<30), main.Resources.Limits.Memory().Value())
		assert.Contains(t, main.Env, corev1.EnvVar{Name: "DOCKER_HOST", Value: DockerHostEnvValue})
		assert.Contains(t, main.Env, corev1.EnvVar{Name: "DOCKER_CONFIG", Value: "/home/agent/.docker"})

		var sockVol, dataVol *corev1.Volume

		for i := range pod.Spec.Volumes {
			switch pod.Spec.Volumes[i].Name {
			case dockerSocketVolumeName:
				sockVol = &pod.Spec.Volumes[i]
			case dockerDataVolumeName:
				dataVol = &pod.Spec.Volumes[i]
			}
		}

		require.NotNil(t, sockVol)
		require.NotNil(t, sockVol.EmptyDir)
		assert.Equal(t, corev1.StorageMediumMemory, sockVol.EmptyDir.Medium)

		require.NotNil(t, dataVol)
		require.NotNil(t, dataVol.PersistentVolumeClaim)
		assert.Equal(t, "ws-docker-docker", dataVol.PersistentVolumeClaim.ClaimName)
	})

	t.Run("uses Generic Ephemeral Volume when StorageClassName is set", func(t *testing.T) {
		t.Parallel()

		size := resource.MustParse("20Gi")
		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-eph", Namespace: testDockerNamespace},
			Image:       "ghcr.io/nekomeowww/rc/runner:latest",
			HomeClaim:   "ws-eph-home",
			RCKubeImage: "ghcr.io/nekomeowww/rc/rc-kube:latest",
			Docker: &WorkspaceDockerPodConfig{
				Image:            "docker:27-dind",
				StorageClassName: "gp3",
				EphemeralStorage: &size,
			},
		})
		require.NoError(t, err)

		var dataVol *corev1.Volume

		for i := range pod.Spec.Volumes {
			if pod.Spec.Volumes[i].Name == dockerDataVolumeName {
				dataVol = &pod.Spec.Volumes[i]
				break
			}
		}

		require.NotNil(t, dataVol)
		require.NotNil(t, dataVol.Ephemeral)
		require.NotNil(t, dataVol.Ephemeral.VolumeClaimTemplate)
		require.NotNil(t, dataVol.Ephemeral.VolumeClaimTemplate.Spec.StorageClassName)
		assert.Equal(t, "gp3", *dataVol.Ephemeral.VolumeClaimTemplate.Spec.StorageClassName)
		assert.Equal(t, size, dataVol.Ephemeral.VolumeClaimTemplate.Spec.Resources.Requests[corev1.ResourceStorage])
	})

	t.Run("LazyAndBlockEphemeralVolume", func(t *testing.T) {
		t.Parallel()

		size := resource.MustParse("20Gi")
		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-lazy", Namespace: "docker-lazy-ns"},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "ws-lazy-home",
			RCKubeImage: testDataPlaneRCKubeImage,
			Docker: &WorkspaceDockerPodConfig{
				Image:            "example.com/dind:27",
				StorageClassName: "topolvm-thin",
				EphemeralStorage: &size,
				BlockVolume:      true,
				Lazy:             true,
			},
		})
		require.NoError(t, err)

		var dataVol *corev1.Volume

		for i := range pod.Spec.Volumes {
			if pod.Spec.Volumes[i].Name == dockerDataVolumeName {
				dataVol = &pod.Spec.Volumes[i]
				break
			}
		}

		require.NotNil(t, dataVol)
		require.NotNil(t, dataVol.Ephemeral)
		require.NotNil(t, dataVol.Ephemeral.VolumeClaimTemplate.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *dataVol.Ephemeral.VolumeClaimTemplate.Spec.VolumeMode)

		var sidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == DockerContainerName {
				sidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, sidecar)
		assert.Equal(t, []string{RCKubeExecutable, "docker-lazy"}, sidecar.Command)
		assert.Contains(t, sidecar.Args, "--block-device="+dockerBlockDevicePath)
		assert.Contains(t, sidecar.Args, "--mount-path="+dockerDataMountPath)
		require.Len(t, sidecar.VolumeDevices, 1)
		assert.Equal(t, dockerBlockDevicePath, sidecar.VolumeDevices[0].DevicePath)
		assert.Nil(t, sidecar.StartupProbe, "lazy docker sidecar must omit StartupProbe so KEP-753 does not block rc-kube startup")
	})

	// ROOT CAUSE:
	//
	// Standard Alpine-based DinD images (such as docker:29-dind) do not ship
	// e2fsprogs (mkfs.ext4). When a Workspace uses a Block-mode Docker volume
	// (for example virtio-blk under Kata), rc-kube docker-lazy (and the eager
	// block-mode shell wrapper) previously tried to run mkfs.ext4 inside the
	// DinD container, failing on first Docker client connection with
	// `exec: "mkfs.ext4": executable file not found in $PATH`.
	//
	// Running a one-shot format-docker-data initContainer with the rc-kube
	// image (which ships e2fsprogs and util-linux) formats the raw block device
	// before the docker sidecar starts, so the sidecar only needs to probe and
	// mount the already-formatted ext4 filesystem via syscalls.
	t.Run("prepends format-docker-data initContainer before docker sidecar for block volumes", func(t *testing.T) {
		t.Parallel()

		size := resource.MustParse("20Gi")
		cases := []struct {
			name string
			cfg  *WorkspaceDockerPodConfig
		}{
			{
				name: "lazy ephemeral block volume",
				cfg: &WorkspaceDockerPodConfig{
					Image:            testDinD28Image,
					StorageClassName: "fast-block",
					EphemeralStorage: &size,
					BlockVolume:      true,
					Lazy:             true,
				},
			},
			{
				name: "eager persistent block volume",
				cfg: &WorkspaceDockerPodConfig{
					Image:         testDinD28Image,
					DataClaimName: "ws-docker-block",
					BlockVolume:   true,
					Lazy:          false,
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				pod, err := runtime.WorkspacePod(WorkspacePodIntent{
					Metadata: metav1.ObjectMeta{
						Name:      "ws-block-docker",
						Namespace: testDockerNamespace,
					},
					Image:       testDataPlaneRunnerImage,
					HomeClaim:   "ws-block-docker-home",
					RCKubeImage: testDataPlaneRCKubeImage,
					Docker:      tc.cfg,
				})
				require.NoError(t, err)

				formatIdx := -1
				dockerIdx := -1

				for i := range pod.Spec.InitContainers {
					switch pod.Spec.InitContainers[i].Name {
					case DockerFormatContainerName:
						formatIdx = i
					case DockerContainerName:
						dockerIdx = i
					}
				}

				require.GreaterOrEqual(t, formatIdx, 0, "expected format-docker-data initContainer for block-mode docker volume")
				require.Greater(t, dockerIdx, formatIdx, "format-docker-data must run before docker sidecar")

				formatInit := pod.Spec.InitContainers[formatIdx]
				assert.Equal(t, testDataPlaneRCKubeImage, formatInit.Image)
				assert.Nil(t, formatInit.RestartPolicy, "format-docker-data must be a one-shot initContainer, not a native sidecar")
				assert.Equal(t, []string{rcKubeImageExecutable}, formatInit.Command)
				assert.Equal(t, []string{
					"format-block",
					"--block-device=" + dockerBlockDevicePath,
				}, formatInit.Args)
				require.Len(t, formatInit.VolumeDevices, 1)
				assert.Equal(t, dockerDataVolumeName, formatInit.VolumeDevices[0].Name)
				assert.Equal(t, dockerBlockDevicePath, formatInit.VolumeDevices[0].DevicePath)
				require.NotNil(t, formatInit.SecurityContext)
				require.NotNil(t, formatInit.SecurityContext.Privileged)
				assert.True(t, *formatInit.SecurityContext.Privileged)
				require.NotNil(t, formatInit.SecurityContext.RunAsUser)
				assert.Equal(t, int64(0), *formatInit.SecurityContext.RunAsUser)
			})
		}
	})

	t.Run("omits Privileged when Unprivileged is true while keeping root UID/GID", func(t *testing.T) {
		t.Parallel()

		sysboxClass := "sysbox-runc"
		sysboxRuntime, err := Resolve(Target{
			OS:        corev1.Linux,
			Placement: Placement{RuntimeClassName: &sysboxClass},
		})
		require.NoError(t, err)

		pod, err := sysboxRuntime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-unpriv", Namespace: testDockerNamespace},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "ws-unpriv-home",
			RCKubeImage: testDataPlaneRCKubeImage,
			Docker: &WorkspaceDockerPodConfig{
				Image:        testDinD28Image,
				Unprivileged: true,
			},
		})
		require.NoError(t, err)

		var sidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			assert.NotEqual(t, DockerFormatContainerName, pod.Spec.InitContainers[i].Name, "filesystem docker volume must not add format-docker-data initContainer")

			if pod.Spec.InitContainers[i].Name == DockerContainerName {
				sidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, sidecar)
		require.NotNil(t, sidecar.SecurityContext)
		assert.Nil(t, sidecar.SecurityContext.Privileged)
		require.NotNil(t, sidecar.SecurityContext.RunAsNonRoot)
		assert.False(t, *sidecar.SecurityContext.RunAsNonRoot)
		require.NotNil(t, sidecar.SecurityContext.RunAsUser)
		assert.Equal(t, int64(0), *sidecar.SecurityContext.RunAsUser)
		require.NotNil(t, sidecar.SecurityContext.RunAsGroup)
		assert.Equal(t, int64(0), *sidecar.SecurityContext.RunAsGroup)
	})
}
