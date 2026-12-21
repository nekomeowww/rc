package rcplatform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/internal/lifecycle"
	"github.com/nekomeowww/rc/internal/podvolume"
)

const (
	testBlockRunnerImage = "runner:latest"
	testBlockEnvName     = "env-py"
	testBlockEnvPVCName  = "env-py-pvc"
)

func TestWorkspacePodHomeBlockVolume(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata:        metav1.ObjectMeta{Name: "ws-block", Namespace: "ns"},
		Image:           testBlockRunnerImage,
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
		Image:           testBlockRunnerImage,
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

// ROOT CAUSE:
//
// BlockMount.Sidecar previously hardcoded Limits.Memory=128Mi unconditionally.
// When a Kata Workspace omitted spec.resources.limits.memory, mount-home was
// the only container in the Pod with a memory limit, causing Kata CLH to size
// the entire microVM to ~130MiB and OOMKill dockerd (exitCode 137).
//
// BlockMount sidecars now omit Limits.Memory when the parent intent has no
// memory limit, keeping the 128Mi limit only when container-level memory limits
// are set.
func TestWorkspacePodBlockMountSidecarMemoryLimit(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("omits memory limit on mount-home when intent has no memory limit", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-no-limit",
				Namespace: "ns",
			},
			Image:           testBlockRunnerImage,
			HomeClaim:       "ws-no-limit-home",
			RCKubeImage:     testRCKubeImage,
			HomeBlockVolume: true,
		})
		require.NoError(t, err)
		require.NotEmpty(t, pod.Spec.InitContainers)

		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		assert.Empty(t, mountHome.Resources.Limits, "mount-home must omit memory limit when Pod has no memory limit")
		assert.Equal(t, resource.MustParse("10m"), mountHome.Resources.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), mountHome.Resources.Requests[corev1.ResourceMemory])
	})

	t.Run("keeps 128Mi memory limit on mount-home when intent sets a container-level memory limit", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-with-limit",
				Namespace: "ns",
			},
			Image:           testBlockRunnerImage,
			HomeClaim:       "ws-with-limit-home",
			RCKubeImage:     testRCKubeImage,
			HomeBlockVolume: true,
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
			},
		})
		require.NoError(t, err)
		require.NotEmpty(t, pod.Spec.InitContainers)

		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		assert.Equal(t, resource.MustParse("128Mi"), mountHome.Resources.Limits[corev1.ResourceMemory])
		assert.Equal(t, resource.MustParse("10m"), mountHome.Resources.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), mountHome.Resources.Requests[corev1.ResourceMemory])
	})
}

// ROOT CAUSE:
//
// When PodLevelResources was enabled with spec.resources, rc-kube and docker
// cleared their container-level CPU/memory to share pod.Spec.Resources, while
// mount-home still carried hardcoded Requests (10m CPU, 32Mi memory) and
// Limits (128Mi memory). Under Kata CLH this leaked 10m CPU requests when only
// memory was configured and caused mount-home exitCode=137 recreate loops.
//
// When PodLevelResources is enabled and pod.Spec.Resources is set, all
// BlockMount native sidecars now have empty container-level CPU/memory
// requests and limits so every container shares pod.Spec.Resources cleanly.
func TestWorkspacePodBlockMountPodLevelResources(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("clears container CPU and memory on mount-home when PodLevelResources sets memory only", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-plr-mem",
				Namespace: "ns",
			},
			Image:             testBlockRunnerImage,
			HomeClaim:         "ws-plr-mem-home",
			RCKubeImage:       testRCKubeImage,
			HomeBlockVolume:   true,
			PodLevelResources: true,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.Resources)
		assert.Equal(t, resource.MustParse("4Gi"), pod.Spec.Resources.Limits[corev1.ResourceMemory])
		assert.NotContains(t, pod.Spec.Resources.Requests, corev1.ResourceCPU)

		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		assert.Empty(t, mountHome.Resources.Requests, "mount-home must not leak CPU/memory requests under PodLevelResources")
		assert.Empty(t, mountHome.Resources.Limits, "mount-home must not set container memory limit under PodLevelResources")
	})

	t.Run("omits memory limit when PodLevelResources is enabled but spec.resources is empty", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-plr-empty",
				Namespace: "ns",
			},
			Image:             testBlockRunnerImage,
			HomeClaim:         "ws-plr-empty-home",
			RCKubeImage:       testRCKubeImage,
			HomeBlockVolume:   true,
			PodLevelResources: true,
		})
		require.NoError(t, err)
		assert.Nil(t, pod.Spec.Resources)

		mountHome := pod.Spec.InitContainers[0]
		assert.Equal(t, "mount-home", mountHome.Name)
		assert.Empty(t, mountHome.Resources.Limits)
		assert.Equal(t, resource.MustParse("10m"), mountHome.Resources.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), mountHome.Resources.Requests[corev1.ResourceMemory])
	})

	t.Run("clears container CPU and memory on all BlockMount sidecars including docker and additional mounts", func(t *testing.T) {
		t.Parallel()

		size := resource.MustParse("20Gi")
		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata: metav1.ObjectMeta{
				Name:      "ws-plr-all-block",
				Namespace: "ns",
			},
			Image:             testBlockRunnerImage,
			HomeClaim:         "ws-plr-all-home",
			RCKubeImage:       testRCKubeImage,
			HomeBlockVolume:   true,
			PodLevelResources: true,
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
				Image:            testDinD28Image,
				StorageClassName: "fast-block",
				EphemeralStorage: &size,
				BlockVolume:      true,
				Lazy:             true,
			},
			AdditionalVolumes: []corev1.Volume{
				{
					Name: testBlockEnvName,
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
						ClaimName: testBlockEnvPVCName,
					},
				},
			},
			AdditionalBlockMounts: []podvolume.BlockMount{
				{
					Name:          testBlockEnvName,
					PVCVolumeName: testBlockEnvName,
					MountPath:     testPrefixPath,
					ReadOnly:      true,
				},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.Resources)

		sidecarsByName := make(map[string]corev1.Container, len(pod.Spec.InitContainers))
		for _, c := range pod.Spec.InitContainers {
			sidecarsByName[c.Name] = c
		}

		for _, name := range []string{
			"mount-home",
			"mount-env-py",
			DockerMountContainerName,
			DockerContainerName,
		} {
			c, ok := sidecarsByName[name]
			require.True(t, ok, "expected sidecar %s", name)
			assert.Empty(t, c.Resources.Requests, "%s must not set container requests under PodLevelResources", name)
			assert.Empty(t, c.Resources.Limits, "%s must not set container limits under PodLevelResources", name)
		}
	})
}

func TestWorkspacePodAdditionalBlockMounts(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	inputMounts := []podvolume.BlockMount{
		{
			Name:          testBlockEnvName,
			PVCVolumeName: testBlockEnvPVCName,
			MountPath:     testPrefixPath,
			ReadOnly:      true,
		},
	}

	pod, err := runtime.WorkspacePod(WorkspacePodIntent{
		Metadata: metav1.ObjectMeta{
			Name:      "ws-add-block",
			Namespace: "ns",
		},
		Image:       testBlockRunnerImage,
		HomeClaim:   "ws-add-block-home",
		RCKubeImage: testRCKubeImage,
		AdditionalVolumes: []corev1.Volume{
			{
				Name: testBlockEnvPVCName,
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: "env-py-claim",
				},
			},
		},
		AdditionalBlockMounts: inputMounts,
		Initializers: []Initializer{
			{
				Name:  "init-env",
				Image: testBlockRunnerImage,
				Action: lifecycle.Action{
					Command: []string{"/bin/true"},
				},
			},
		},
		Docker: &WorkspaceDockerPodConfig{
			Image: testDinD28Image,
			Lazy:  true,
		},
	})
	require.NoError(t, err)

	// Input slice must not be mutated.
	assert.Empty(t, inputMounts[0].RCKubeImage)
	assert.Nil(t, inputMounts[0].Resources)

	var mountEnv, dockerSidecar, initContainer *corev1.Container

	for i := range pod.Spec.InitContainers {
		switch pod.Spec.InitContainers[i].Name {
		case "mount-env-py":
			mountEnv = &pod.Spec.InitContainers[i]
		case DockerContainerName:
			dockerSidecar = &pod.Spec.InitContainers[i]
		case "init-env":
			initContainer = &pod.Spec.InitContainers[i]
		}
	}

	require.NotNil(t, mountEnv)
	assert.Equal(t, testRCKubeImage, mountEnv.Image)
	assert.Contains(t, mountEnv.Args, "--read-only")
	assert.Empty(t, mountEnv.Resources.Limits)

	hasBridgeMount := func(mounts []corev1.VolumeMount) bool {
		for _, m := range mounts {
			if m.Name == "rc-mount-env-py" &&
				m.MountPath == "/opt/rc/envs" &&
				m.ReadOnly &&
				m.MountPropagation != nil &&
				*m.MountPropagation == corev1.MountPropagationHostToContainer {
				return true
			}
		}

		return false
	}

	assert.True(t, hasBridgeMount(pod.Spec.Containers[0].VolumeMounts), "runtime container must mount additional block volume")
	require.NotNil(t, initContainer)
	assert.True(t, hasBridgeMount(initContainer.VolumeMounts), "initializer must mount additional block volume")
	require.NotNil(t, dockerSidecar)
	assert.True(t, hasBridgeMount(dockerSidecar.VolumeMounts), "docker sidecar must mount additional block volume")
}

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
