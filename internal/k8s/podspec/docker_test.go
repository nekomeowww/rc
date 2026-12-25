package podspec

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/docker"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testDockerNamespace = "docker-ns"
	testDinD28Image     = "example.com/dind:28"
)

// testBlockStorageClass is a StorageClass that provides Block volumes.
const testBlockStorageClass = "fast-block"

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
			Features: dockerFeatures(runtimedef.DockerModePrivileged),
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
			assert.NotEqual(t, DockerMountContainerName, pod.Spec.InitContainers[i].Name, "filesystem docker volume must not add mount-docker-data sidecar")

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
			Features:    dockerFeatures(runtimedef.DockerModePrivileged),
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
			Features:    dockerFeatures(runtimedef.DockerModePrivileged),
			Docker: &WorkspaceDockerPodConfig{
				Image:            "example.com/dind:27",
				StorageClassName: "topolvm-thin",
				EphemeralStorage: &size,
				BlockVolume:      true,
				Lazy:             true,
			},
		})
		require.NoError(t, err)

		var dataVol, bridgeVol *corev1.Volume

		for i := range pod.Spec.Volumes {
			switch pod.Spec.Volumes[i].Name {
			case dockerDataVolumeName:
				dataVol = &pod.Spec.Volumes[i]
			case "rc-mount-docker-data":
				bridgeVol = &pod.Spec.Volumes[i]
			}
		}

		require.NotNil(t, dataVol)
		require.NotNil(t, dataVol.Ephemeral)
		require.NotNil(t, dataVol.Ephemeral.VolumeClaimTemplate.Spec.VolumeMode)
		assert.Equal(t, corev1.PersistentVolumeBlock, *dataVol.Ephemeral.VolumeClaimTemplate.Spec.VolumeMode)
		require.NotNil(t, bridgeVol)
		require.NotNil(t, bridgeVol.EmptyDir)
		assert.Equal(t, corev1.StorageMediumMemory, bridgeVol.EmptyDir.Medium)

		var sidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == DockerContainerName {
				sidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, sidecar)
		assert.Equal(t, []string{RCKubeExecutable, podmanifest.RunSubcommand}, sidecar.Command)
		assert.NotContains(t, sidecar.Args, "--block-device=/dev/rc-block-docker-data")
		assert.NotContains(t, sidecar.Args, "--mount-path="+dockerDataMountPath)
		assert.Contains(t, sidecar.Args, "--data-root="+dockerBlockDataRoot)
		assert.Empty(t, sidecar.VolumeDevices, "docker sidecar must not attach raw block device directly")
		assert.Nil(t, sidecar.StartupProbe, "lazy docker sidecar must omit StartupProbe so KEP-753 does not block rc-kube startup")
	})

	// ROOT CAUSE:
	//
	// Previously, block-mode Docker storage attached the same raw Block PVC
	// (rc-docker-data) via VolumeDevices to both a one-shot format-docker-data
	// initContainer and the docker native sidecar. Under Kata CLH + containerd
	// 2.3.x, when format-docker-data exited, CLH asynchronously released the
	// disk image flock while kubelet immediately started docker, causing
	// `Failed to get Write lock for disk image` and 3s `VirtioBlkPciMatcher`
	// hotplug timeouts.
	//
	// Mounting rc-docker-data exclusively inside a mount-docker-data Native
	// Sidecar (blockmount.BlockMount) and propagating ext4 into the docker
	// sidecar via HostToContainer guest-tmpfs eliminates shared VolumeDevices
	// while formatting, resizing, and passing --data-root=/run/rc/docker-storage/data
	// to dockerd in both lazy and eager modes.
	t.Run("prepends mount-docker-data native sidecar before docker sidecar for block volumes", func(t *testing.T) {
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
					StorageClassName: testBlockStorageClass,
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
					Features:    dockerFeatures(runtimedef.DockerModePrivileged),
					Docker:      tc.cfg,
				})
				require.NoError(t, err)

				mountIdx := -1
				dockerIdx := -1

				for i := range pod.Spec.InitContainers {
					switch pod.Spec.InitContainers[i].Name {
					case DockerMountContainerName:
						mountIdx = i
					case DockerContainerName:
						dockerIdx = i
					}
				}

				require.GreaterOrEqual(t, mountIdx, 0, "expected mount-docker-data sidecar for block-mode docker volume")
				require.Greater(t, dockerIdx, mountIdx, "mount-docker-data must start before docker sidecar")

				mountSidecar := pod.Spec.InitContainers[mountIdx]
				assert.Equal(t, testDataPlaneRCKubeImage, mountSidecar.Image)
				require.NotNil(t, mountSidecar.RestartPolicy)
				assert.Equal(t, corev1.ContainerRestartPolicyAlways, *mountSidecar.RestartPolicy)
				assert.Equal(t, []string{rcKubeImageExecutable}, mountSidecar.Command)
				assert.Equal(t, []string{
					"mount-block",
					"--block-device=/dev/rc-block-docker-data",
					"--mount-path=" + dockerBlockDataRoot,
					"--ready-file=" + dockerBlockParentDir + "/.rc-mount-docker-data-ready",
					"--uid=-1",
					"--gid=-1",
				}, mountSidecar.Args)
				require.Len(t, mountSidecar.VolumeDevices, 1)
				assert.Equal(t, dockerDataVolumeName, mountSidecar.VolumeDevices[0].Name)
				assert.Equal(t, "/dev/rc-block-docker-data", mountSidecar.VolumeDevices[0].DevicePath)
				require.NotNil(t, mountSidecar.StartupProbe)
				require.NotNil(t, mountSidecar.StartupProbe.Exec)
				assert.Equal(t, []string{
					"test",
					"-f",
					dockerBlockParentDir + "/.rc-mount-docker-data-ready",
				}, mountSidecar.StartupProbe.Exec.Command)
				assert.Empty(t, mountSidecar.Resources.Limits, "mount-docker-data must omit memory limit when Pod has no memory limit")
				require.NotNil(t, mountSidecar.SecurityContext)
				require.NotNil(t, mountSidecar.SecurityContext.Privileged)
				assert.True(t, *mountSidecar.SecurityContext.Privileged)
				require.NotNil(t, mountSidecar.SecurityContext.RunAsUser)
				assert.Equal(t, int64(0), *mountSidecar.SecurityContext.RunAsUser)

				dockerSidecar := pod.Spec.InitContainers[dockerIdx]
				assert.Empty(t, dockerSidecar.VolumeDevices, "docker sidecar must not attach raw block device directly")
				assert.Contains(t, dockerSidecar.Args, "--data-root="+dockerBlockDataRoot)

				assert.Equal(t, []string{RCKubeExecutable, podmanifest.RunSubcommand}, dockerSidecar.Command, "both modes run dockerd through rc-kube run")

				entry, _ := decodeDockerSidecar(t, dockerSidecar)
				assert.True(t, entry.BlockVolume)
				assert.Equal(t, dockerBlockDataRoot, entry.DataRoot)

				var storageMount *corev1.VolumeMount

				for i := range dockerSidecar.VolumeMounts {
					if dockerSidecar.VolumeMounts[i].Name == "rc-mount-docker-data" {
						storageMount = &dockerSidecar.VolumeMounts[i]
						break
					}
				}

				require.NotNil(t, storageMount, "docker sidecar must mount rc-mount-docker-data bridge volume")
				assert.Equal(t, dockerBlockParentDir, storageMount.MountPath)
				assert.False(t, storageMount.ReadOnly)
				require.NotNil(t, storageMount.MountPropagation)
				assert.Equal(t, corev1.MountPropagationHostToContainer, *storageMount.MountPropagation)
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
			Features:    dockerFeatures(runtimedef.DockerModeUnprivileged),
			Docker: &WorkspaceDockerPodConfig{
				Image: testDinD28Image,
			},
		})
		require.NoError(t, err)

		var sidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			assert.NotEqual(t, DockerMountContainerName, pod.Spec.InitContainers[i].Name, "filesystem docker volume must not add mount-docker-data sidecar")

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

// decodeDockerSidecar returns the Docker entry of the Pod Manifest a Docker
// sidecar runs with, and the dockerd command line after "--".
func decodeDockerSidecar(t *testing.T, sidecar corev1.Container) (*podmanifest.Docker, []string) {
	t.Helper()

	require.Equal(t, []string{RCKubeExecutable, podmanifest.RunSubcommand}, sidecar.Command)

	separator := slices.Index(sidecar.Args, "--")
	require.GreaterOrEqual(t, separator, 0, "the Docker sidecar has no dockerd command line")
	require.Contains(t, sidecar.Args[:separator], "--container=docker")

	encoded, found := "", false
	for _, arg := range sidecar.Args[:separator] {
		if value, ok := strings.CutPrefix(arg, "--manifest="); ok {
			encoded, found = value, true
		}
	}

	require.True(t, found, "the Docker sidecar has no --manifest")

	manifest, err := podmanifest.Decode(encoded)
	require.NoError(t, err)
	require.NotNil(t, manifest.Docker)

	return manifest.Docker, sidecar.Args[separator+1:]
}

func dockerSidecarOf(t *testing.T, pod *corev1.Pod) corev1.Container {
	t.Helper()

	index := slices.IndexFunc(pod.Spec.InitContainers, func(c corev1.Container) bool { return c.Name == DockerContainerName })
	require.GreaterOrEqual(t, index, 0, "no Docker sidecar")

	return pod.Spec.InitContainers[index]
}

func TestWorkspacePodDockerManifest(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	size := resource.MustParse("20Gi")

	for _, mode := range []runtimedef.DockerMode{
		runtimedef.DockerModeUnprivileged,
		runtimedef.DockerModePrivileged,
		runtimedef.DockerModeUnsafePrivileged,
	} {
		for _, lazy := range []bool{false, true} {
			for _, block := range []bool{false, true} {
				name := fmt.Sprintf("%s lazy=%t block=%t", mode, lazy, block)

				t.Run(name, func(t *testing.T) {
					t.Parallel()

					cfg := &WorkspaceDockerPodConfig{
						Image:            testDinD28Image,
						RegistryMirror:   "https://mirror.example.com",
						StorageClassName: testBlockStorageClass,
						EphemeralStorage: &size,
						BlockVolume:      block,
						Lazy:             lazy,
					}
					intent := WorkspacePodIntent{
						Metadata:    metav1.ObjectMeta{Name: "ws-docker", Namespace: testDockerNamespace},
						Image:       testDataPlaneRunnerImage,
						HomeClaim:   "ws-docker-home",
						RCKubeImage: testDataPlaneRCKubeImage,
						Features:    dockerFeatures(mode),
						Docker:      cfg,
					}

					pod, err := runtime.WorkspacePod(intent)
					if mode == runtimedef.DockerModeUnprivileged && block {
						require.ErrorContains(t, err, "unprivileged docker sidecar cannot use block-mode storage volumes")

						return
					}

					require.NoError(t, err)

					sidecar := dockerSidecarOf(t, pod)
					entry, daemon := decodeDockerSidecar(t, sidecar)

					want := &podmanifest.Docker{
						Mode:   mode,
						Lazy:   lazy,
						Socket: DockerSocketPath,
					}
					wantDaemon := []string{"docker-init", "--", "dockerd", "--shutdown-timeout=10", "--host=" + DockerHostEnvValue, "--group=1000"}

					if lazy {
						want.DaemonSocket = docker.DaemonSocketPath
						want.Group = AgentUserID
						wantDaemon = []string{"docker-init", "--", "dockerd", "--shutdown-timeout=10", "--host=unix://" + docker.DaemonSocketPath, "--group=1000"}
					}

					if block {
						want.DataRoot = dockerBlockDataRoot
						want.BlockVolume = true

						wantDaemon = append(wantDaemon, "--data-root="+dockerBlockDataRoot)
					}

					wantDaemon = append(wantDaemon, "--registry-mirror=https://mirror.example.com")

					assert.Equal(t, want, entry)
					assert.Equal(t, wantDaemon, daemon)
					assert.Equal(t, lazy, sidecar.StartupProbe == nil, "only eager Docker waits for dockerd before rc-kube starts")
					assert.Equal(t, mode != runtimedef.DockerModeUnprivileged, sidecar.SecurityContext.Privileged != nil && *sidecar.SecurityContext.Privileged)
					assert.Contains(t, sidecar.VolumeMounts, corev1.VolumeMount{
						Name:      rcKubeVolumeName,
						MountPath: RCKubeDirectory,
						SubPath:   rcKubeImageBinSubPath,
						ReadOnly:  true,
					}, "the sidecar runs the injected rc-kube")
				})
			}
		}
	}

	t.Run("asks the sidecar for a GPU CDI spec only for a GPU DRA claim", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name     string
			gpuClaim bool
		}{
			{name: "DRA claim", gpuClaim: true},
			{name: "extended resources"},
		} {
			pod, err := runtime.WorkspacePod(WorkspacePodIntent{
				Metadata:    metav1.ObjectMeta{Name: "ws-gpu", Namespace: testDockerNamespace},
				Image:       testDataPlaneRunnerImage,
				HomeClaim:   "ws-gpu-home",
				RCKubeImage: testDataPlaneRCKubeImage,
				Features: []runtimedef.EnabledFeature{
					{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModePrivileged)},
					{Name: runtimedef.FeatureGPU, Mode: string(runtimedef.GPUModeHostDevice)},
				},
				Docker:   &WorkspaceDockerPodConfig{Image: testDinD28Image},
				GPUClaim: tc.gpuClaim,
			})
			require.NoError(t, err, tc.name)

			manifest, err := DecodeManifest(pod, DockerContainerName)
			require.NoError(t, err, tc.name)
			assert.Equal(t, &podmanifest.GPU{
				Mode:      runtimedef.GPUModeHostDevice,
				DockerCDI: tc.gpuClaim,
			}, manifest.GPU, tc.name)
		}
	})

	t.Run("rejects a Docker sidecar without a docker Feature", func(t *testing.T) {
		t.Parallel()

		_, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "ws-nomode", Namespace: testDockerNamespace},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "ws-nomode-home",
			RCKubeImage: testDataPlaneRCKubeImage,
			Docker:      &WorkspaceDockerPodConfig{Image: testDinD28Image},
		})
		require.ErrorContains(t, err, "the docker Feature and the Docker sidecar config must come together")
	})
}

// dockerFeatures returns the enabled Features of a Pod whose plan enables
// Docker in mode.
func dockerFeatures(mode runtimedef.DockerMode) []runtimedef.EnabledFeature {
	return []runtimedef.EnabledFeature{
		{
			Name: runtimedef.FeatureDocker,
			Mode: string(mode),
		},
	}
}
