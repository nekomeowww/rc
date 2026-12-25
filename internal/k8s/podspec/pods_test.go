package podspec

import (
	"slices"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/blockmount"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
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
				Image:       testDinD28Image,
				Mode:        runtimedef.DockerModeUnprivileged,
				BlockVolume: true,
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unprivileged docker sidecar")
	})

	t.Run("accepts unprivileged docker sidecar without block-mode volume on Linux", func(t *testing.T) {
		t.Parallel()

		err := validateWorkspacePodIntent(corev1.Linux, WorkspacePodIntent{
			Docker: &WorkspaceDockerPodConfig{
				Image: testDinD28Image,
				Mode:  runtimedef.DockerModeUnprivileged,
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
			Docker: &WorkspaceDockerPodConfig{
				Image: testDinD28Image,
				Mode:  runtimedef.DockerModeUnprivileged,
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
				Image: testDinD28Image,
				Mode:  runtimedef.DockerModeUnprivileged,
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

const (
	testDataPlaneRunnerImage = "example.com/runner:latest"
	testDataPlaneRCKubeImage = "example.com/rc-kube:latest"
)

func TestWorkspacePodDataPlaneOptIn(t *testing.T) {
	t.Parallel()

	rt, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	baseIntent := WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "demo", Namespace: "team-a"},
		Image:       testDataPlaneRunnerImage,
		HomeClaim:   "demo-home",
		RCKubeImage: testDataPlaneRCKubeImage,
	}

	withoutDP, err := rt.WorkspacePod(baseIntent)
	require.NoError(t, err)
	assert.Empty(t, withoutDP.Spec.Containers[0].Ports)
	assert.NotContains(t, withoutDP.Spec.Containers[0].Args, "--data-plane-listen")

	const gwID = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"

	withDPIntent := baseIntent
	withDPIntent.DataPlane = &WorkspaceDataPlanePodConfig{
		GatewaySPIFFEID: gwID,
		SPIFFEMode:      runtimedef.SPIFFEModeCSI,
	}
	withDP, err := rt.WorkspacePod(withDPIntent)
	require.NoError(t, err)

	require.Len(t, withDP.Spec.Containers[0].Ports, 2)
	assert.Equal(t, int32(44772), withDP.Spec.Containers[0].Ports[0].ContainerPort)
	assert.Equal(t, int32(49983), withDP.Spec.Containers[0].Ports[1].ContainerPort)
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--execd-listen")
	assert.Contains(t, withDP.Spec.Containers[0].Args, ":44772")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--data-plane-listen")
	assert.Contains(t, withDP.Spec.Containers[0].Args, ":49983")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--spiffe-socket")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "unix:///spiffe-workload-api/spire-agent.sock")
	assert.Contains(t, withDP.Spec.Containers[0].Args, "--gateway-spiffe-id")
	assert.Contains(t, withDP.Spec.Containers[0].Args, gwID)

	foundCSI := false

	for _, vol := range withDP.Spec.Volumes {
		if vol.Name == spiffeVolumeName && vol.CSI != nil && vol.CSI.Driver == "csi.spiffe.io" && vol.CSI.ReadOnly != nil && *vol.CSI.ReadOnly {
			foundCSI = true
		}
	}

	assert.True(t, foundCSI, "expected read-only csi.spiffe.io volume")

	foundMount := false

	for _, m := range withDP.Spec.Containers[0].VolumeMounts {
		if m.Name == spiffeVolumeName && m.MountPath == "/spiffe-workload-api" && m.ReadOnly {
			foundMount = true
		}
	}

	assert.True(t, foundMount, "expected read-only mount at /spiffe-workload-api")

	withSSHIntent := withDPIntent
	withSSHIntent.DataPlane = &WorkspaceDataPlanePodConfig{
		GatewaySPIFFEID: gwID,
		SPIFFEMode:      runtimedef.SPIFFEModeCSI,
		EnableSSH:       true,
	}
	withSSH, err := rt.WorkspacePod(withSSHIntent)
	require.NoError(t, err)
	require.Len(t, withSSH.Spec.Containers[0].Ports, 3)
	assert.Equal(t, int32(2222), withSSH.Spec.Containers[0].Ports[2].ContainerPort)
	assert.Contains(t, withSSH.Spec.Containers[0].Args, "--ssh-listen")
	assert.Contains(t, withSSH.Spec.Containers[0].Args, ":2222")
}

func TestWorkspacePodDataPlanePodCertificateProjection(t *testing.T) {
	t.Parallel()

	rt, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	const (
		gwID   = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		signer = "spiffe.io/spire"
	)

	intent := WorkspacePodIntent{
		Metadata:    metav1.ObjectMeta{Name: "demo", Namespace: "team-a"},
		Image:       testDataPlaneRunnerImage,
		HomeClaim:   "demo-home",
		RCKubeImage: testDataPlaneRCKubeImage,
		DataPlane: &WorkspaceDataPlanePodConfig{
			GatewaySPIFFEID:      gwID,
			PodCertificateSigner: signer,
			SPIFFEMode:           runtimedef.SPIFFEModePodCertificate,
		},
	}

	pod, err := rt.WorkspacePod(intent)
	require.NoError(t, err)

	args := pod.Spec.Containers[0].Args
	assert.Contains(t, args, "--spiffe-credential-dir")
	assert.Contains(t, args, "/spiffe-workload-api")
	assert.Contains(t, args, "--gateway-spiffe-id")
	assert.Contains(t, args, gwID)
	assert.NotContains(t, args, "--spiffe-socket")

	var spiffeVol *corev1.Volume

	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == spiffeVolumeName {
			spiffeVol = &pod.Spec.Volumes[i]
			break
		}
	}

	require.NotNil(t, spiffeVol, "expected spiffe-workload-api volume")
	assert.Nil(t, spiffeVol.CSI, "projected volume must not use csi.spiffe.io")
	require.NotNil(t, spiffeVol.Projected)
	require.Len(t, spiffeVol.Projected.Sources, 2)

	podCert := spiffeVol.Projected.Sources[0].PodCertificate
	require.NotNil(t, podCert)
	assert.Equal(t, signer, podCert.SignerName)
	assert.Equal(t, "ECDSAP256", podCert.KeyType)
	assert.Equal(t, "credential-bundle.private-key.x509.pem", podCert.CredentialBundlePath)
	require.NotNil(t, podCert.MaxExpirationSeconds)
	assert.Equal(t, int32(86400), *podCert.MaxExpirationSeconds)

	trustBundle := spiffeVol.Projected.Sources[1].ClusterTrustBundle
	require.NotNil(t, trustBundle)
	require.NotNil(t, trustBundle.SignerName)
	assert.Equal(t, signer, *trustBundle.SignerName)
	require.NotNil(t, trustBundle.LabelSelector)
	assert.Equal(t, map[string]string{"spiffe.io/trust-domain": "cluster.example.com"}, trustBundle.LabelSelector.MatchLabels)
	assert.Equal(t, "cluster.example.com.spiffe-trust-bundle.x509.pem", trustBundle.Path)

	foundMount := false

	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == spiffeVolumeName && m.MountPath == "/spiffe-workload-api" && m.ReadOnly {
			foundMount = true
		}
	}

	assert.True(t, foundMount, "expected read-only mount at /spiffe-workload-api")

	invalidIntent := intent
	invalidIntent.DataPlane = &WorkspaceDataPlanePodConfig{
		GatewaySPIFFEID:      "not-a-spiffe-id",
		PodCertificateSigner: signer,
		SPIFFEMode:           runtimedef.SPIFFEModePodCertificate,
	}
	_, err = rt.WorkspacePod(invalidIntent)
	require.Error(t, err)
}

// ROOT CAUSE:
//
// dataPlaneSPIFFEWiring chose the PodCertificate projection or the SPIFFE CSI
// volume from PodCertificateSigner, a manager configuration value, and never
// read the Data Plane mode the resolver decided (status.runtime.features).
// The Workspace requested one mode built from the same value, so the two
// agreed only by accident: a plan that decided CSI while a signer was
// configured rendered a PodCertificate projection, and a PodCertificate plan
// without a signer rendered the CSI volume.
//
// The renderer now switches on SPIFFEMode, the decided mode. The signer only
// names the signer of the projection, and a mode it cannot render is an
// error instead of the other mode.
// Reference: docs/ai/references/workspaces/2026-12-25-pod-modules-design.md
// (section 1 and slice M1).
func TestWorkspacePodDataPlaneSPIFFEMode(t *testing.T) {
	t.Parallel()

	const (
		gwID   = "spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway"
		signer = "spiffe.io/spire"
	)

	rt, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	render := func(mode runtimedef.SPIFFEMode, podCertificateSigner string) (*corev1.Pod, error) {
		return rt.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "spiffe-mode", Namespace: "spiffe-tenant"},
			Image:       testDataPlaneRunnerImage,
			HomeClaim:   "spiffe-mode-home",
			RCKubeImage: testDataPlaneRCKubeImage,
			DataPlane: &WorkspaceDataPlanePodConfig{
				GatewaySPIFFEID:      gwID,
				PodCertificateSigner: podCertificateSigner,
				SPIFFEMode:           mode,
			},
		})
	}

	spiffeVolume := func(t *testing.T, pod *corev1.Pod) corev1.Volume {
		t.Helper()

		vol, ok := lo.Find(pod.Spec.Volumes, func(vol corev1.Volume) bool { return vol.Name == spiffeVolumeName })
		require.True(t, ok, "expected the %s volume", spiffeVolumeName)

		return vol
	}

	t.Run("renders the SPIFFE CSI volume for a CSI plan while a signer is configured", func(t *testing.T) {
		t.Parallel()

		pod, err := render(runtimedef.SPIFFEModeCSI, signer)
		require.NoError(t, err)

		vol := spiffeVolume(t, pod)
		assert.NotNil(t, vol.CSI, "a CSI plan mounts the SPIFFE CSI driver")
		assert.Nil(t, vol.Projected, "a CSI plan has no PodCertificate projection")
		assert.Contains(t, pod.Spec.Containers[0].Args, "--spiffe-socket")
		assert.NotContains(t, pod.Spec.Containers[0].Args, "--spiffe-credential-dir")
	})

	t.Run("renders the PodCertificate projection for a PodCertificate plan", func(t *testing.T) {
		t.Parallel()

		pod, err := render(runtimedef.SPIFFEModePodCertificate, signer)
		require.NoError(t, err)

		vol := spiffeVolume(t, pod)
		assert.Nil(t, vol.CSI)
		require.NotNil(t, vol.Projected)
		assert.Equal(t, signer, vol.Projected.Sources[0].PodCertificate.SignerName)
		assert.Contains(t, pod.Spec.Containers[0].Args, "--spiffe-credential-dir")
	})

	t.Run("rejects a PodCertificate plan without a signer", func(t *testing.T) {
		t.Parallel()

		_, err := render(runtimedef.SPIFFEModePodCertificate, "")
		require.ErrorContains(t, err, "PodCertificate")
	})

	t.Run("rejects a Data Plane without a decided mode", func(t *testing.T) {
		t.Parallel()

		_, err := render("", signer)
		require.Error(t, err)
	})
}

func TestLinuxWorkspacePodSeedsHomeFromItsImage(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.SeedHome = true

	pod, err := runtime.WorkspacePod(intent)
	require.NoError(t, err)

	assertInjectsRCKube(t, pod)
	require.Len(t, pod.Spec.InitContainers, 2)
	seed := pod.Spec.InitContainers[0]
	assert.Equal(t, SeedHomeContainerName, seed.Name, "seed the home before any initializer uses it")
	assert.Equal(t, intent.Image, seed.Image, "copy the home of the runtime image")
	assert.Equal(t, []string{
		RCKubeExecutable,
		"env",
		"seed",
		"--from",
		runtime.layout.home,
		"--to",
		seedHomeMountPath,
	}, seed.Command)
	assert.Contains(t, seed.VolumeMounts, corev1.VolumeMount{
		Name:      homeVolumeName,
		MountPath: seedHomeMountPath,
	}, "mount the home volume beside the image's home, not over it")
	assert.NotNil(t, findRCKubeMount(seed))
	assert.Equal(t, "prepare", pod.Spec.InitContainers[1].Name)
}

func TestWorkspacePodWithoutHomeSeedSeedsNothing(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(testRCKubeIntent())
	require.NoError(t, err)

	require.NotEmpty(t, pod.Spec.InitContainers, "Linux Workspace Pods still run the rc-kube install init container")

	for _, container := range pod.Spec.InitContainers {
		assert.NotEqual(t, SeedHomeContainerName, container.Name)
	}
}

func TestNonLinuxWorkspacePodRejectsHomeSeed(t *testing.T) {
	t.Parallel()

	for _, os := range []corev1.OSName{corev1.Windows, Darwin} {
		runtime, err := Resolve(Target{OS: os})
		require.NoError(t, err)

		intent := testRCKubeIntent()
		intent.SeedHome = true

		_, err = runtime.WorkspacePod(intent)
		assert.Error(t, err, os)
	}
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

		args := pod.Spec.Containers[0].Args
		index := -1

		for i, arg := range args {
			if arg == "--activation-file" {
				index = i
			}
		}

		require.GreaterOrEqual(t, index, 0, os)
		require.Less(t, index+1, len(args))
		assert.Equal(t, intent.ActivationFile, args[index+1], os)

		pod, err = runtime.WorkspacePod(testRCKubeIntent())
		require.NoError(t, err)
		assert.NotContains(t, pod.Spec.Containers[0].Args, "--activation-file", "no activation without environments")
	}
}

func TestDarwinWorkspacePodRejectsActivationFile(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: Darwin})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.ActivationFile = "/run/rc/environments/activation.json"

	_, err = runtime.WorkspacePod(intent)
	assert.Error(t, err)
}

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

	expectedBlock := blockmount.BlockMount{Name: homeVolumeName, PVCVolumeName: homeVolumeName, MountPath: "/home/agent"}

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
				Mode:             runtimedef.DockerModePrivileged,
				Image:            testDinD28Image,
				StorageClassName: testBlockStorageClass,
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
			AdditionalBlockMounts: []blockmount.BlockMount{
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

	inputMounts := []blockmount.BlockMount{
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
			Mode:  runtimedef.DockerModePrivileged,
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
// initializers, serve, and the beforeStop hook.
func rcKubeCommandLines(t *testing.T, pod *corev1.Pod) map[string][]string {
	t.Helper()

	require.Len(t, pod.Spec.InitContainers, 1)
	require.Len(t, pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	require.NotNil(t, container.Lifecycle)
	require.NotNil(t, container.Lifecycle.PreStop)

	return map[string][]string{
		"initializer": pod.Spec.InitContainers[0].Command,
		"serve":       append(slices.Clone(container.Command), container.Args...),
		"beforeStop":  container.Lifecycle.PreStop.Exec.Command,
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

const testLXCFSDir = "/var/lib/lxcfs"

func testLXCFSIntent() WorkspacePodIntent {
	return WorkspacePodIntent{
		Metadata:     metav1.ObjectMeta{Name: testProcessName},
		Image:        testWindowsImage,
		HomeClaim:    testProcessName,
		HomeHostPath: "/var/lib/rc/" + testProcessName,
		RCKubeImage:  testRCKubeImage,
	}
}

func TestWorkspacePodWithoutLXCFSIsUnchanged(t *testing.T) {
	t.Parallel()
	requirements := require.New(t)
	runtime, err := Resolve(Target{OS: corev1.Linux})
	requirements.NoError(err)

	pod, err := runtime.WorkspacePod(testLXCFSIntent())
	requirements.NoError(err)

	for _, volume := range pod.Spec.Volumes {
		assert.NotContains(t, volume.Name, "lxcfs", "add no LXCFS volume when the directory is empty")
	}

	for _, container := range append(pod.Spec.InitContainers, pod.Spec.Containers...) {
		for _, mount := range container.VolumeMounts {
			assert.NotContains(t, mount.Name, "lxcfs", "add no LXCFS mount when the directory is empty")
		}
	}
}

func TestLinuxWorkspacePodMountsLXCFSFiles(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	runtime, err := Resolve(Target{OS: corev1.Linux})
	requirements.NoError(err)

	intent := testLXCFSIntent()
	intent.LXCFSDir = testLXCFSDir

	pod, err := runtime.WorkspacePod(intent)
	requirements.NoError(err)

	fileType := corev1.HostPathFile
	expectedFiles := map[string]string{
		"lxcfs-proc-cpuinfo":                  "/proc/cpuinfo",
		"lxcfs-proc-meminfo":                  "/proc/meminfo",
		"lxcfs-proc-stat":                     "/proc/stat",
		"lxcfs-proc-uptime":                   "/proc/uptime",
		"lxcfs-proc-loadavg":                  "/proc/loadavg",
		"lxcfs-proc-diskstats":                "/proc/diskstats",
		"lxcfs-proc-swaps":                    "/proc/swaps",
		"lxcfs-sys-devices-system-cpu-online": "/sys/devices/system/cpu/online",
	}

	volumes := make(map[string]corev1.Volume)
	for _, volume := range pod.Spec.Volumes {
		volumes[volume.Name] = volume
	}

	requirements.Len(pod.Spec.Containers, 1)

	mounts := make(map[string]corev1.VolumeMount)
	for _, mount := range pod.Spec.Containers[0].VolumeMounts {
		mounts[mount.Name] = mount
	}

	lxcfsVolumeCount := 0

	for name := range volumes {
		if strings.HasPrefix(name, "lxcfs-") {
			lxcfsVolumeCount++
		}
	}

	assertions.Equal(len(expectedFiles), lxcfsVolumeCount, "mount exactly the LXCFS file list")

	for name, file := range expectedFiles {
		volume, ok := volumes[name]
		requirements.True(ok, "volume %s", name)
		assertions.Equal(&corev1.HostPathVolumeSource{
			Path: testLXCFSDir + file,
			Type: &fileType,
		}, volume.HostPath, "bind the LXCFS file and fail when it is missing")

		mount, ok := mounts[name]
		requirements.True(ok, "mount %s", name)
		assertions.Equal(corev1.VolumeMount{
			Name:      name,
			MountPath: file,
			ReadOnly:  true,
		}, mount, "mount the LXCFS file read-only over the kernel file")
	}
}

func TestNonLinuxWorkspacePodRejectsLXCFS(t *testing.T) {
	t.Parallel()

	for _, osName := range []corev1.OSName{
		corev1.Windows,
		Darwin,
	} {
		t.Run(string(osName), func(t *testing.T) {
			t.Parallel()

			runtime, err := Resolve(Target{OS: osName})
			require.NoError(t, err)

			intent := testLXCFSIntent()
			intent.LXCFSDir = testLXCFSDir

			_, err = runtime.WorkspacePod(intent)
			assert.Error(t, err, "LXCFS applies only to Linux runtimes")
		})
	}
}

const testNeedyImage = "example.com/needy:1"

func TestLinuxWorkspacePodInstallsNeedy(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.NeedyImage = testNeedyImage

	pod, err := runtime.WorkspacePod(intent)
	require.NoError(t, err)
	assertInjectsRCKube(t, pod)
	require.GreaterOrEqual(t, len(pod.Spec.InitContainers), 1)
	install := pod.Spec.InitContainers[0]
	assert.Equal(t, NeedyInstallContainerName, install.Name)
	assert.Equal(t, testNeedyImage, install.Image)
	assert.Equal(t, []string{"cp", "/usr/local/bin/needy", "/opt/needy/bin/needy"}, install.Command)

	volume := findVolume(pod, needyVolumeName)
	require.NotNil(t, volume)
	assert.NotNil(t, volume.EmptyDir)

	var mounted bool

	for _, mount := range pod.Spec.Containers[0].VolumeMounts {
		if mount.Name == needyVolumeName {
			mounted = true

			assert.Equal(t, "/opt/needy/bin", mount.MountPath)
			assert.True(t, mount.ReadOnly)
		}
	}

	assert.True(t, mounted, "the runtime container runs the installed needy")
}

func TestWorkspacePodWithoutNeedyInstallsNoNeedy(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.WorkspacePod(testRCKubeIntent())
	require.NoError(t, err)
	assert.Nil(t, findVolume(pod, needyVolumeName))

	for _, container := range pod.Spec.InitContainers {
		assert.NotEqual(t, NeedyInstallContainerName, container.Name)
	}
}

func testRCKubeIntent() WorkspacePodIntent {
	action := lifecycle.Action{Script: "true"}

	return WorkspacePodIntent{
		Metadata:     metav1.ObjectMeta{Name: testProcessName},
		Image:        testWindowsImage,
		HomeClaim:    testProcessName,
		HomeHostPath: "/var/lib/rc/" + testProcessName,
		Initializers: []Initializer{
			{
				Name:   "prepare",
				Image:  "example/prepare",
				Action: action,
			},
		},
		BeforeStop:  []lifecycle.Action{action},
		RCKubeImage: testRCKubeImage,
	}
}

func findRCKubeMount(container corev1.Container) *corev1.VolumeMount {
	for index := range container.VolumeMounts {
		if container.VolumeMounts[index].Name == rcKubeVolumeName {
			return &container.VolumeMounts[index]
		}
	}

	return nil
}

func findVolume(pod *corev1.Pod, name string) *corev1.Volume {
	for index := range pod.Spec.Volumes {
		if pod.Spec.Volumes[index].Name == name {
			return &pod.Spec.Volumes[index]
		}
	}

	return nil
}

func assertInjectsRCKube(t *testing.T, pod *corev1.Pod) {
	t.Helper()

	volume := findVolume(pod, rcKubeVolumeName)
	require.NotNil(t, volume)
	assert.Nil(t, volume.EmptyDir, "rc-kube-bin uses ImageVolume instead of emptyDir")
	require.NotNil(t, volume.Image, "rc-kube-bin mounts the rc-kube image directly")
	assert.Equal(t, testRCKubeImage, volume.Image.Reference)
	assert.Equal(t, corev1.PullIfNotPresent, volume.Image.PullPolicy)
}

func TestLinuxWorkspacePodRunsInjectedRCKube(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	runtime, err := Resolve(Target{OS: corev1.Linux})
	requirements.NoError(err)

	pod, err := runtime.WorkspacePod(testRCKubeIntent())
	requirements.NoError(err)

	assertInjectsRCKube(t, pod)
	requirements.Len(pod.Spec.InitContainers, 1)
	initializer := pod.Spec.InitContainers[0]
	assertions.Equal("example/prepare", initializer.Image, "an initializer keeps its own image")
	assertions.Equal(RCKubeExecutable, initializer.Command[0], "an initializer runs the injected rc-kube")

	requirements.Len(pod.Spec.Containers, 1)
	container := pod.Spec.Containers[0]
	assertions.Equal(testWindowsImage, container.Image, "the runtime keeps the Workspace image")
	assertions.Equal([]string{"/opt/rc/bin/rc-kube", serveCommand}, container.Command)
	assertions.Contains(container.Args, healthListenArgument, "Linux rc-kube enables the HTTP /healthz listener")
	assertions.Contains(container.Args, ":18080")
	requirements.NotNil(container.StartupProbe)
	assertions.Nil(container.StartupProbe.Exec, "Linux StartupProbe must avoid Exec forks inside Kata microVMs")
	requirements.NotNil(container.StartupProbe.HTTPGet)
	assertions.Equal(HealthPath, container.StartupProbe.HTTPGet.Path)
	assertions.Equal(intstr.FromInt32(HealthPort), container.StartupProbe.HTTPGet.Port)
	assertions.Empty(container.StartupProbe.HTTPGet.Host, "Host must be empty so Kubelet dials PodIP")
	assertions.Equal(int32(1), container.StartupProbe.PeriodSeconds)
	assertions.Equal(int32(1), container.StartupProbe.TimeoutSeconds)
	requirements.NotNil(container.ReadinessProbe)
	assertions.Nil(container.ReadinessProbe.Exec, "Linux ReadinessProbe must avoid Exec forks inside Kata microVMs")
	requirements.NotNil(container.ReadinessProbe.HTTPGet)
	assertions.Equal(HealthPath, container.ReadinessProbe.HTTPGet.Path)
	assertions.Equal(intstr.FromInt32(HealthPort), container.ReadinessProbe.HTTPGet.Port)
	assertions.Empty(container.ReadinessProbe.HTTPGet.Host)
	assertions.Equal(int32(1), container.ReadinessProbe.PeriodSeconds)
	assertions.Equal(int32(1), container.ReadinessProbe.TimeoutSeconds)
	assertions.Equal(RCKubeExecutable, container.Lifecycle.PreStop.Exec.Command[0])
	assertions.Contains(container.Args, "/home/agent/.rc/processes", "keep the state directory")

	for _, checked := range []corev1.Container{initializer, container} {
		mount := findRCKubeMount(checked)
		requirements.NotNil(mount, "%s mounts the injected binaries", checked.Name)
		assertions.Equal(RCKubeDirectory, mount.MountPath)
		assertions.Equal(rcKubeImageBinSubPath, mount.SubPath)
		assertions.True(mount.ReadOnly, "%s cannot change the injected binaries", checked.Name)
	}

	target := runtime.ProcessTarget("development", pod.Name, runtimeContainerName)
	assertions.Equal(RCKubeExecutable, target.Executable, "Pod exec runs the injected rc-kube")
	assertions.Equal("/run/rc/rc-kube.sock", target.Endpoint)
}

func TestLinuxRuntimePodsRequireRCKubeImage(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	intent := testRCKubeIntent()
	intent.RCKubeImage = ""

	_, err = runtime.WorkspacePod(intent)
	require.ErrorContains(t, err, "rc-kube image")
	_, err = runtime.EnvironmentEditorPod(EditorPodIntent{
		Metadata:  metav1.ObjectMeta{Name: testProcessName},
		Image:     testWindowsImage,
		HomeClaim: testProcessName,
	})
	require.ErrorContains(t, err, "rc-kube image")
}

func TestNonLinuxWorkspacePodsKeepImageRCKube(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		os         corev1.OSName
		executable string
	}{
		{
			os:         corev1.Windows,
			executable: windowsExecutable,
		},
		{
			os:         Darwin,
			executable: darwinExecutable,
		},
	} {
		t.Run(string(test.os), func(t *testing.T) {
			t.Parallel()

			runtime, err := Resolve(Target{OS: test.os})
			require.NoError(t, err)

			intent := testRCKubeIntent()
			intent.RCKubeImage = ""

			pod, err := runtime.WorkspacePod(intent)
			require.NoError(t, err, "only Linux needs the rc-kube image")
			assert.Nil(t, findVolume(pod, rcKubeVolumeName))

			for _, container := range append(pod.Spec.InitContainers, pod.Spec.Containers...) {
				assert.Nil(t, findRCKubeMount(container))
			}

			assert.Equal(t, test.executable, runtime.ProcessTarget("development", pod.Name, runtimeContainerName).Executable)
		})
	}
}

func TestLinuxEditorPodRunsInjectedRCKube(t *testing.T) {
	t.Parallel()
	assertions := assert.New(t)
	requirements := require.New(t)
	runtime, err := Resolve(Target{OS: corev1.Linux})
	requirements.NoError(err)

	pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
		Metadata:    metav1.ObjectMeta{Name: testProcessName},
		Image:       testWindowsImage,
		HomeClaim:   testProcessName,
		RCKubeImage: testRCKubeImage,
	})
	requirements.NoError(err)

	assertInjectsRCKube(t, pod)
	requirements.Len(pod.Spec.InitContainers, 1)
	assertions.Equal(sudoersContainerName, pod.Spec.InitContainers[0].Name, "the sudoers step still uses the image shell")
	container := pod.Spec.Containers[0]
	assertions.Equal(RCKubeExecutable, container.Command[0])
	assertions.Contains(container.Args, "--"+processwire.EditSessionFlag, "the editor snapshots the files of its session")
	assertions.Contains(container.Args, healthListenArgument)
	requirements.NotNil(container.ReadinessProbe)
	assertions.Nil(container.ReadinessProbe.Exec)
	requirements.NotNil(container.ReadinessProbe.HTTPGet)
	assertions.Equal(HealthPath, container.ReadinessProbe.HTTPGet.Path)
	assertions.Equal(intstr.FromInt32(HealthPort), container.ReadinessProbe.HTTPGet.Port)
	mount := findRCKubeMount(container)
	requirements.NotNil(mount)
	assertions.Equal(rcKubeImageBinSubPath, mount.SubPath)
	assertions.True(mount.ReadOnly)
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

func TestLinuxTranscriptReaderUsesImageRCKube(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	pod, err := runtime.TranscriptReaderPod(TranscriptPodIntent{
		Metadata:  metav1.ObjectMeta{Name: "logs"},
		Image:     testWindowsImage,
		HomeClaim: "home",
		ProcessID: testProcessName,
	})
	require.NoError(t, err)
	assert.Empty(t, pod.Spec.InitContainers)
	require.Len(t, pod.Spec.Volumes, 1)
	require.NotNil(t, pod.Spec.Volumes[0].PersistentVolumeClaim)
	assert.False(t, pod.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly)
	require.Len(t, pod.Spec.Containers, 1)
	require.Len(t, pod.Spec.Containers[0].VolumeMounts, 1)
	assert.True(t, pod.Spec.Containers[0].VolumeMounts[0].ReadOnly)
	assert.Equal(t, []string{"rc-kube", transcriptCommand, testProcessName}, pod.Spec.Containers[0].Command)
}

const (
	testResizePolicyNamespace   = "resize-ns"
	testResizePolicyRunnerImage = "resize-runner:latest"
	testResizePolicyRCKubeImage = "resize-rc-kube:latest"
)

func TestWorkspacePodResizePolicy(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("defaults cpu and memory resize policy to NotRequired", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:    metav1.ObjectMeta{Name: "resize-ws", Namespace: testResizePolicyNamespace},
			Image:       testResizePolicyRunnerImage,
			HomeClaim:   "resize-ws-home",
			RCKubeImage: testResizePolicyRCKubeImage,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.NotRequired,
			},
		}, pod.Spec.Containers[0].ResizePolicy)
	})

	t.Run("preserves explicit resize policy", func(t *testing.T) {
		t.Parallel()

		custom := []corev1.ContainerResizePolicy{
			{
				ResourceName:  corev1.ResourceCPU,
				RestartPolicy: corev1.NotRequired,
			},
			{
				ResourceName:  corev1.ResourceMemory,
				RestartPolicy: corev1.RestartContainer,
			},
		}
		pod, err := runtime.WorkspacePod(WorkspacePodIntent{
			Metadata:     metav1.ObjectMeta{Name: "resize-ws", Namespace: testResizePolicyNamespace},
			Image:        testResizePolicyRunnerImage,
			HomeClaim:    "resize-ws-home",
			RCKubeImage:  testResizePolicyRCKubeImage,
			ResizePolicy: custom,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, custom, pod.Spec.Containers[0].ResizePolicy)
	})
}

func TestEnvironmentPodResources(t *testing.T) {
	t.Parallel()

	runtime, err := Resolve(Target{OS: corev1.Linux})
	require.NoError(t, err)

	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
	}

	t.Run("applies resources and default resize policy to editor Pod", func(t *testing.T) {
		t.Parallel()

		pod, err := runtime.EnvironmentEditorPod(EditorPodIntent{
			Metadata:    metav1.ObjectMeta{Name: "py-editor", Namespace: testResizePolicyNamespace},
			Image:       testResizePolicyRunnerImage,
			HomeClaim:   "py-draft",
			RCKubeImage: testResizePolicyRCKubeImage,
			Resources:   resources,
		})
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, resources, pod.Spec.Containers[0].Resources)
		assert.Equal(t, DefaultResizePolicy(nil), pod.Spec.Containers[0].ResizePolicy)
	})

	t.Run("applies resources to build apply and run containers", func(t *testing.T) {
		t.Parallel()

		intent := testBuildIntent()
		intent.Resources = resources
		intent.Capture = &BuildCapture{}
		pod, err := runtime.EnvironmentBuildPod(intent)
		require.NoError(t, err)
		require.Len(t, pod.Spec.Containers, 1)
		assert.Equal(t, resources, pod.Spec.Containers[0].Resources)

		var runContainer *corev1.Container

		for index := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[index].Name == buildRunContainerName {
				runContainer = &pod.Spec.InitContainers[index]
				break
			}
		}

		require.NotNil(t, runContainer)
		assert.Equal(t, resources, runContainer.Resources)
	})
}
