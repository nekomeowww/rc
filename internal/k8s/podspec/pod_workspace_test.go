package podspec

import (
	"slices"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/pkg/cliargs"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// testSPIFFEVolumeName is the volume the dataPlane Feature renderer mounts the
// SPIFFE socket or PodCertificate credentials from.
const testSPIFFEVolumeName = "spiffe-workload-api"

const (
	testGPUClaimName      = "gpu"
	testExistingClaimName = "existing-claim"
)

func TestValidateWorkspacePodIntent(t *testing.T) {
	t.Parallel()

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
				AdditionalBlockMounts: []blockmount.BlockMount{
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
			Features:    dockerFeatures(runtimedef.DockerModeUnprivileged),
			Docker: &WorkspaceDockerPodConfig{
				Image: testDinD28Image,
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

const (
	testDataPlaneRunnerImage = "example.com/runner:latest"
	testDataPlaneRCKubeImage = "example.com/rc-kube:latest"
)

func TestWorkspacePodDataPlane(t *testing.T) {
	t.Parallel()

	rt, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	const gwID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"

	baseIntent := WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "demo", Namespace: "team-a"},
		Image:       testDataPlaneRunnerImage,
		HomeClaim:   "demo-home",
		RCKubeImage: testDataPlaneRCKubeImage,
	}

	t.Run("renders no Data Plane without the Feature", func(t *testing.T) {
		t.Parallel()

		pod, err := rt.WorkspacePod(baseIntent)
		require.NoError(t, err)
		assert.Empty(t, pod.Spec.Containers[0].Ports)

		manifest, err := DecodeManifest(pod, runtimeContainerName)
		require.NoError(t, err)
		assert.Nil(t, manifest.DataPlane)
	})

	t.Run("renders the listeners and the identity of the decided mode", func(t *testing.T) {
		t.Parallel()

		intent := baseIntent
		intent.Features = []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDataPlane, Mode: string(runtimedef.SPIFFEModeCSI)}}
		intent.DataPlane = &dataplane.Intent{
			GatewaySPIFFEID: gwID,
			EnableSSH:       true,
		}

		pod, err := rt.WorkspacePod(intent)
		require.NoError(t, err)

		container := pod.Spec.Containers[0]
		assert.Equal(t, []int32{44772, 49983, 2222}, lo.Map(container.Ports, func(port corev1.ContainerPort, _ int) int32 { return port.ContainerPort }))
		assert.True(t, lo.ContainsBy(pod.Spec.Volumes, func(vol corev1.Volume) bool { return vol.Name == testSPIFFEVolumeName && vol.CSI != nil }))
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{
			Name:      testSPIFFEVolumeName,
			MountPath: "/spiffe-workload-api",
			ReadOnly:  true,
		})

		manifest, err := DecodeManifest(pod, runtimeContainerName)
		require.NoError(t, err)
		assert.Equal(t, &podmanifest.DataPlane{
			Mode:         runtimedef.SPIFFEModeCSI,
			ExecdListen:  ":44772",
			EnvdListen:   ":49983",
			SSHListen:    ":2222",
			SPIFFESocket: "unix:///spiffe-workload-api/spire-agent.sock",
			GatewayID:    gwID,
		}, manifest.DataPlane)
	})

	t.Run("rejects a Data Plane without its Feature", func(t *testing.T) {
		t.Parallel()

		intent := baseIntent
		intent.DataPlane = &dataplane.Intent{GatewaySPIFFEID: gwID}

		_, err := rt.WorkspacePod(intent)
		require.ErrorContains(t, err, "the Data Plane needs an enabled dataPlane Feature")
	})

	t.Run("rejects a dataPlane Feature without its config", func(t *testing.T) {
		t.Parallel()

		intent := baseIntent
		intent.Features = []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDataPlane, Mode: string(runtimedef.SPIFFEModeCSI)}}

		_, err := rt.WorkspacePod(intent)
		require.ErrorContains(t, err, "has no Data Plane config")
	})

	t.Run("serves an insecure Data Plane without a Feature", func(t *testing.T) {
		t.Parallel()

		intent := baseIntent
		intent.DataPlane = &dataplane.Intent{
			DisableEnvd: true,
			Insecure:    true,
		}

		pod, err := rt.WorkspacePod(intent)
		require.NoError(t, err)
		assert.False(t, lo.ContainsBy(pod.Spec.Volumes, func(vol corev1.Volume) bool { return vol.Name == testSPIFFEVolumeName }))

		manifest, err := DecodeManifest(pod, runtimeContainerName)
		require.NoError(t, err)
		assert.Equal(t, &podmanifest.DataPlane{ExecdListen: ":44772"}, manifest.DataPlane)
		assert.True(t, manifest.InsecureDataPlane())
	})
}

func TestWorkspacePodPassesActivationFileToSupervisor(t *testing.T) {
	t.Parallel()

	for _, os := range []corev1.OSName{corev1.Linux, corev1.Windows} {
		runtime, err := Resolve(Target{OS: os})
		require.NoError(t, err)

		intent := testRCKubeIntent()
		intent.ActivationFile = runtime.EnvironmentConfigFile("activation.json")

		pod, err := runtime.WorkspacePod(intent)
		require.NoError(t, err)

		activationFile, ok := cliargs.Lookup(pod.Spec.Containers[0].Args, processwire.ActivationFileFlag)
		require.True(t, ok, os)
		assert.Equal(t, intent.ActivationFile, activationFile, os)

		pod, err = runtime.WorkspacePod(testRCKubeIntent())
		require.NoError(t, err)

		_, ok = cliargs.Lookup(pod.Spec.Containers[0].Args, processwire.ActivationFileFlag)
		assert.False(t, ok, "no activation without environments")
	}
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

const testHideKubernetesArgument = "--" + processwire.HideKubernetesEnvironmentFlag

func testKubernetesEnvironmentIntent(automountToken bool) WorkspacePodIntent {
	action := lifecycle.Action{Script: "true"}

	return WorkspacePodIntent{
		Metadata:       metav1.ObjectMeta{Name: testProcessName},
		Image:          testWindowsImage,
		HomeClaim:      testProcessName,
		AutomountToken: automountToken,
		Initializers: []Initializer{
			{
				Name:   "checkout",
				Image:  testWindowsImage,
				Action: action,
			},
		},
		BeforeStop:  []lifecycle.Action{action},
		RCKubeImage: testRCKubeImage,
	}
}

// rcKubeCommandLines returns every rc-kube command line in a Workspace Pod:
// initializers, the runtime container, and the beforeStop hook.
func rcKubeCommandLines(t *testing.T, pod *corev1.Pod) map[string][]string {
	t.Helper()

	require.Len(t, pod.Spec.InitContainers, 1)
	require.Len(t, pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	require.NotNil(t, container.Lifecycle)
	require.NotNil(t, container.Lifecycle.PreStop)

	return map[string][]string{
		"initializer":             pod.Spec.InitContainers[0].Command,
		podmanifest.RunSubcommand: append(slices.Clone(container.Command), container.Args...),
		"beforeStop":              container.Lifecycle.PreStop.Exec.Command,
	}
}

func TestLinuxWorkspacePodDisablesServiceLinks(t *testing.T) {
	t.Parallel()

	for _, automountToken := range []bool{false, true} {
		runtime, err := Resolve(Target{OS: corev1.Linux})
		require.NoError(t, err)

		pod, err := runtime.WorkspacePod(testKubernetesEnvironmentIntent(automountToken))
		require.NoError(t, err)

		require.NotNil(t, pod.Spec.EnableServiceLinks, "set enableServiceLinks explicitly")
		assert.False(t, *pod.Spec.EnableServiceLinks, "do not inject other Services as variables")
	}
}

func TestLinuxWorkspacePodWithoutTokenHidesKubernetesEnvironment(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(testKubernetesEnvironmentIntent(false))
	require.NoError(t, err)

	for name, command := range rcKubeCommandLines(t, pod) {
		assert.Contains(t, command, testHideKubernetesArgument, "%s hides the Kubernetes variables", name)
	}

	assert.False(t, *pod.Spec.AutomountServiceAccountToken)
}

func TestLinuxWorkspacePodWithTokenKeepsKubernetesEnvironment(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(testKubernetesEnvironmentIntent(true))
	require.NoError(t, err)

	for name, command := range rcKubeCommandLines(t, pod) {
		assert.NotContains(t, command, testHideKubernetesArgument, "%s keeps the Kubernetes variables for in-cluster clients", name)
	}
}

func TestWindowsWorkspacePodKeepsServiceLinksAndEnvironment(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Windows})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(testKubernetesEnvironmentIntent(false))
	require.NoError(t, err)

	assert.Nil(t, pod.Spec.EnableServiceLinks, "change only Linux runtime Pods")

	for _, container := range pod.Spec.Containers {
		assert.NotContains(t, container.Args, testHideKubernetesArgument, "change only Linux runtime Pods")
	}
}

func TestWorkspacePod(t *testing.T) {
	t.Parallel()

	t.Run("sets the termination grace period", func(t *testing.T) {
		t.Parallel()

		for _, osName := range []corev1.OSName{corev1.Linux, corev1.Windows, Darwin} {
			runtime, err := Resolve(Target{OS: osName})
			require.NoError(t, err)

			pod, err := runtime.WorkspacePod(testRCKubeIntent())
			require.NoError(t, err)

			assert.Equal(t, ptr.To(int64(podmanifest.TerminationGracePeriod.Seconds())), pod.Spec.TerminationGracePeriodSeconds, "%s Workspace Pod", osName)
		}
	})
}

// ROOT CAUSE: Hyper-V inherited container volume and device wiring, while
// Darwin discarded literal credential variables with unsupported projections.
// Reference: https://github.com/nekomeowww/rc/pull/634
func TestWorkspacePodWithoutProjections(t *testing.T) {
	t.Parallel()

	hyperV, err := Resolve(Target{
		OS: corev1.Windows,
		Placement: Placement{
			NodeSelector: map[string]string{VirtualKubeletProviderKey: HyperVVirtualKubeletProvider},
		},
	})
	require.NoError(t, err)

	const extraVolume = "extra"

	mode := corev1.EnvVar{Name: "TOOL_MODE", Value: "ci"}
	intent := WorkspacePodIntent{
		Image:             "example/runner",
		AdditionalVolumes: []corev1.Volume{{Name: extraVolume, Secret: &corev1.SecretVolumeSource{SecretName: extraVolume}}},
		AdditionalMounts:  []corev1.VolumeMount{{Name: extraVolume, MountPath: "/extra"}},
		AdditionalEnv:     []corev1.EnvVar{mode},
	}

	t.Run("Hyper-V keeps literal environment without additional mounts", func(t *testing.T) {
		t.Parallel()

		pod, err := hyperV.WorkspacePod(intent)
		require.NoError(t, err)
		assert.Empty(t, pod.Spec.Volumes)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Empty(t, pod.Spec.Containers[0].VolumeMounts)
		assert.Contains(t, pod.Spec.Containers[0].Env, mode)
	})

	t.Run("Hyper-V rejects device attachments", func(t *testing.T) {
		t.Parallel()

		_, err := hyperV.WorkspacePod(WorkspacePodIntent{Image: intent.Image, DevicesSecretName: "devices"})
		require.ErrorContains(t, err, "device attachments")
	})

	t.Run("Darwin keeps literal environment and the provider home mount", func(t *testing.T) {
		t.Parallel()

		darwin, err := Resolve(Target{OS: Darwin})
		require.NoError(t, err)

		darwinIntent := intent
		darwinIntent.HomeHostPath = "/Users/user/home"
		pod, err := darwin.WorkspacePod(darwinIntent)
		require.NoError(t, err)
		require.Len(t, pod.Spec.Volumes, 1)
		assert.NotNil(t, pod.Spec.Volumes[0].HostPath)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Len(t, pod.Spec.Containers[0].VolumeMounts, 1)
		assert.Contains(t, pod.Spec.Containers[0].Env, mode)
		assert.Contains(t, pod.Spec.Containers[0].Env, corev1.EnvVar{Name: darwinExecArgvEnv, Value: "1"})
	})
}
