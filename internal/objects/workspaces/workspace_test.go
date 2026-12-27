/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package workspaces

import (
	"fmt"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/k8s/podspec/features/dataplane"
	"github.com/nekomeowww/rc/internal/managerconfig"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

func TestBuildRuntimePodDevicesSecret(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		osName       corev1.OSName
		rckubeImage  string
		homeClaim    string
		homeHostPath string
		wantMount    string
	}{
		{
			name:        "mounts devices Secret on Linux Workspace Pod",
			osName:      corev1.Linux,
			rckubeImage: "example.com/rc/rc-kube:latest",
			homeClaim:   "ws-home",
			wantMount:   "/run/rc/devices",
		},
		{
			name:      "mounts devices Secret on Windows Workspace Pod",
			osName:    corev1.Windows,
			homeClaim: "ws-home",
			wantMount: `C:\run\rc\devices`,
		},
		{
			name:         "omits devices Secret on Darwin Workspace Pod",
			osName:       podspec.Darwin,
			homeHostPath: "/Users/agent/home",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			runtime, err := podspec.Resolve(podspec.Target{OS: testCase.osName})
			require.NoError(t, err)

			ws := &workspacesv1alpha1.Workspace{
				ObjectMeta: metav1.ObjectMeta{ //nolint:modernize // standard Kubernetes API struct literal style
					Name:      "ws-dev",
					Namespace: "default",
				},
				Spec: workspacesv1alpha1.WorkspaceSpec{
					OS: testCase.osName,
				},
			}
			resolved := &ResolvedWorkspace{
				Runtime:       runtime,
				Image:         "example.com/rc/runner:latest",
				HomeClaimName: testCase.homeClaim,
				HomeHostPath:  testCase.homeHostPath,
				RCKubeImage:   testCase.rckubeImage,
			}

			pod, err := BuildRuntimePod(ws, resolved)
			require.NoError(t, err)

			var devVol *corev1.Volume

			for i := range pod.Spec.Volumes {
				if pod.Spec.Volumes[i].Name == podspec.DevicesVolumeName {
					devVol = &pod.Spec.Volumes[i]
					break
				}
			}

			if testCase.wantMount == "" {
				assert.Nil(t, devVol)

				return
			}

			require.NotNil(t, devVol)
			require.NotNil(t, devVol.Projected)
			require.Len(t, devVol.Projected.Sources, 1)
			require.NotNil(t, devVol.Projected.Sources[0].Secret)
			assert.Equal(t, deviceobj.WorkspaceDevicesSecretName(ws.Name), devVol.Projected.Sources[0].Secret.Name)

			require.Len(t, pod.Spec.Containers, 1)

			var devMount *corev1.VolumeMount

			for i := range pod.Spec.Containers[0].VolumeMounts {
				if pod.Spec.Containers[0].VolumeMounts[i].Name == podspec.DevicesVolumeName {
					devMount = &pod.Spec.Containers[0].VolumeMounts[i]
					break
				}
			}

			require.NotNil(t, devMount)
			assert.Equal(t, testCase.wantMount, devMount.MountPath)
			assert.True(t, devMount.ReadOnly)
		})
	}
}

// buildTestRuntimePod resolves workspace under the manager configuration
// managerConfigYAML the way the Workspace controller does (manager config,
// platform, Resolved Runtime, GPU plan) and renders its runtime Pod.
func buildTestRuntimePod(t *testing.T, managerConfigYAML string, workspace *workspacesv1alpha1.Workspace) (*ResolvedWorkspace, *corev1.Pod) {
	t.Helper()

	store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(managerConfigYAML), "test")
	require.NoError(t, err)

	target, err := store.ResolveForWorkspace(t.Context(), workspace, nil)
	require.NoError(t, err)

	resolved, err := PlanPlatform(workspace, ReconcileHomeConfig(target, archiveobj.Config{}))
	require.NoError(t, err)
	require.NoError(t, PlanBlankWorkspace(workspace, resolved))
	require.NoError(t, resolved.ResolveRuntime(workspace, nil, nil, false))

	resolved.HomeClaimName = volumeclaim.Name(volumeclaim.WorkspaceHome, workspace.Name, 0)
	resolved.ServiceAccount, resolved.AutomountSAToken = PlanServiceAccount(workspace, resolved.Runtime, resolved.ManagerConfig.AutomountServiceAccountToken())

	pod, err := BuildRuntimePod(workspace, resolved)
	require.NoError(t, err)

	return resolved, pod
}

// TestBuildRuntimePodGPUFeature renders the two GPU paths of decision R8 and
// checks that the GPU mode in status.runtime.features matches the Pod: gVisor
// nvproxy (RuntimeClass runsc, the NVProxy preset) and HAMi vGPU (runc with
// HAMi extended resources).
func TestBuildRuntimePodGPUFeature(t *testing.T) {
	t.Parallel()

	const runtimeImages = `
runtime:
  runnerImage: registry.example.com/rc/runner:test
  rcKubeImage: registry.example.com/rc/rc-kube:test
`

	newGPUWorkspace := func(runtimeClassName string, gpu workspacesv1alpha1.WorkspaceGPU) *workspacesv1alpha1.Workspace {
		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-gpu",
			Namespace: "gpu-tenant",
			UID:       "00000000-0000-0000-0000-000000000001",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("10Gi")},
				GPU:     &gpu,
			},
		}
		if runtimeClassName != "" {
			ws.Spec.RuntimeClassName = &runtimeClassName
		}

		return ws
	}

	limitOf := func(limits corev1.ResourceList, name corev1.ResourceName) int64 {
		quantity := limits[name]

		return quantity.Value()
	}

	decidedGPUMode := func(t *testing.T, resolved *ResolvedWorkspace) string {
		t.Helper()

		features := resolved.RuntimeDef.Resolution.Runtime().Features
		gpu, ok := lo.Find(features, func(f runtimedef.EnabledFeature) bool { return f.Name == runtimedef.FeatureGPU })
		require.True(t, ok, "status.runtime.features has a GPU Feature: %v", features)

		return gpu.Mode
	}

	t.Run("gVisor nvproxy requests the device-plugin GPU under runsc", func(t *testing.T) {
		t.Parallel()

		resolved, pod := buildTestRuntimePod(t, runtimeImages, newGPUWorkspace("runsc", workspacesv1alpha1.WorkspaceGPU{Count: 1}))

		assert.Equal(t, string(runtimedef.GPUModeNVProxy), decidedGPUMode(t, resolved))
		assert.Equal(t, "runsc", lo.FromPtr(pod.Spec.RuntimeClassName))
		assert.Equal(t, int64(1), limitOf(pod.Spec.Containers[0].Resources.Limits, "nvidia.com/gpu"))
		assert.Empty(t, pod.Spec.ResourceClaims, "the device-plugin path renders no DRA claim")
		assert.Equal(t, &podmanifest.GPU{Mode: runtimedef.GPUModeNVProxy}, runtimeManifest(t, pod).GPU)
	})

	t.Run("gVisor nvproxy with DRA gets the host-device DRA claim", func(t *testing.T) {
		t.Parallel()

		resolved, pod := buildTestRuntimePod(t, runtimeImages+`
gpu:
  mode: DRA
  dra:
    deviceClassName: gpu.example.com
`, newGPUWorkspace("runsc", workspacesv1alpha1.WorkspaceGPU{Count: 1}))

		assert.Equal(t, string(runtimedef.GPUModeNVProxy), decidedGPUMode(t, resolved))
		assert.Equal(t, "runsc", lo.FromPtr(pod.Spec.RuntimeClassName))
		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, WorkspaceGPUClaimName, pod.Spec.ResourceClaims[0].Name)
		assert.Equal(t, []corev1.ResourceClaim{{Name: WorkspaceGPUClaimName}}, pod.Spec.Containers[0].Resources.Claims)
		require.NotNil(t, resolved.GPUPlan.DesiredTemplate)
		assert.Equal(t, "gpu.example.com", resolved.GPUPlan.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly.DeviceClassName)
		assert.NotContains(t, pod.Spec.Containers[0].Resources.Limits, corev1.ResourceName("nvidia.com/gpu"))
		assert.Equal(t, &podmanifest.GPU{Mode: runtimedef.GPUModeNVProxy}, runtimeManifest(t, pod).GPU, "without Docker no sidecar writes a CDI spec")
	})

	t.Run("HAMi vGPU on runc requests the HAMi count, memory, and cores", func(t *testing.T) {
		t.Parallel()

		memory := resource.MustParse("3000Mi")
		resolved, pod := buildTestRuntimePod(t, runtimeImages, newGPUWorkspace("", workspacesv1alpha1.WorkspaceGPU{
			Count:  1,
			Memory: &memory,
			Cores:  new(int32(30)),
		}))

		assert.Equal(t, string(runtimedef.GPUModeHostDevice), decidedGPUMode(t, resolved))
		assert.Nil(t, pod.Spec.RuntimeClassName)

		limits := pod.Spec.Containers[0].Resources.Limits
		assert.Equal(t, int64(1), limitOf(limits, "nvidia.com/gpu"))
		assert.Equal(t, int64(3000), limitOf(limits, "nvidia.com/gpumem"), "HAMi counts device memory in MiB")
		assert.Equal(t, int64(30), limitOf(limits, "nvidia.com/gpucores"))
		assert.Empty(t, pod.Spec.ResourceClaims)
		assert.Equal(t, &podmanifest.GPU{Mode: runtimedef.GPUModeHostDevice}, runtimeManifest(t, pod).GPU)
	})

	t.Run("resolves no GPU mode that the configured DRA driver cannot serve", func(t *testing.T) {
		t.Parallel()

		ws := newGPUWorkspace("kata-qemu", workspacesv1alpha1.WorkspaceGPU{Count: 1})
		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{}, []byte(runtimeImages+`
gpu:
  mode: DRA
  dra:
    deviceClassName: gpu.example.com
`), "test")
		require.NoError(t, err)

		target, err := store.ResolveForWorkspace(t.Context(), ws, nil)
		require.NoError(t, err)

		resolved, err := PlanPlatform(ws, ReconcileHomeConfig(target, archiveobj.Config{}))
		require.NoError(t, err)
		require.NoError(t, PlanBlankWorkspace(ws, resolved))

		// Kata provides only VFIO, which the host-device DRA driver cannot
		// serve, so the request and the rendering use one table and the
		// resolver already refuses the Workspace.
		err = resolved.ResolveRuntime(ws, nil, nil, false)
		rej, ok := conditions.AsBlockedError(err)
		require.True(t, ok, "expected a blocking condition, got %v", err)
		assert.Equal(t, ReasonIncompatibleRuntimeCapabilities, rej.Reason)
	})
}

// runtimeManifest returns the Pod Manifest of the runtime container of pod.
func runtimeManifest(t *testing.T, pod *corev1.Pod) *podmanifest.Manifest {
	t.Helper()

	manifest, err := podspec.DecodeManifest(pod, podmanifest.RuntimeContainerName)
	require.NoError(t, err)

	return manifest
}

// TestComputePlanFingerprint checks decision R1 of the Pod Modules design:
// every setting the Pod Manifest takes from manager config, and not from a
// Feature mode, is a plan fingerprint input, so a change follows the update
// policy.
func TestComputePlanFingerprint(t *testing.T) {
	t.Parallel()

	linux, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	require.NoError(t, err)

	workspace := &workspacesv1alpha1.Workspace{
		Name:      "ws-fingerprint",
		Namespace: testPlannerNamespace,
	}

	base := func() *ResolvedWorkspace {
		return &ResolvedWorkspace{
			Runtime: linux,
			Image:   "registry.example.com/rc/runner:test",
			DataPlane: &dataplane.Intent{
				SPIFFESocketDir:      "/spiffe-workload-api",
				SPIFFESocketFile:     "spire-agent.sock",
				GatewaySPIFFEID:      "spiffe://example.com/ns/rc-system/sa/rc-gateway",
				PodCertificateSigner: "example.com/signer",
			},
			Docker: &podspec.WorkspaceDockerPodConfig{Image: "docker:28-dind"},
		}
	}

	want, err := ComputePlanFingerprint(workspace, base())
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		mutate func(resolved *ResolvedWorkspace)
	}{
		{name: "docker lazy", mutate: func(r *ResolvedWorkspace) { r.Docker.Lazy = true }},
		{name: "docker Block volume", mutate: func(r *ResolvedWorkspace) { r.Docker.BlockVolume = true }},
		{name: "docker registry mirror", mutate: func(r *ResolvedWorkspace) { r.Docker.RegistryMirror = "https://mirror.example.com" }},
		{
			name:   "Data Plane gateway SPIFFE ID",
			mutate: func(r *ResolvedWorkspace) { r.DataPlane.GatewaySPIFFEID = "spiffe://example.com/ns/rc-system/sa/other" },
		},
		{name: "Data Plane SPIFFE socket directory", mutate: func(r *ResolvedWorkspace) { r.DataPlane.SPIFFESocketDir = "/run/spiffe" }},
		{name: "Data Plane SPIFFE socket file", mutate: func(r *ResolvedWorkspace) { r.DataPlane.SPIFFESocketFile = "agent.sock" }},
		{name: "Data Plane PodCertificate signer", mutate: func(r *ResolvedWorkspace) { r.DataPlane.PodCertificateSigner = "example.com/other" }},
		{name: "Data Plane SSH listener", mutate: func(r *ResolvedWorkspace) { r.DataPlane.EnableSSH = true }},
		{name: "Data Plane execd port", mutate: func(r *ResolvedWorkspace) { r.DataPlane.ExecdPort = 44773 }},
		{name: "Data Plane envd listener", mutate: func(r *ResolvedWorkspace) { r.DataPlane.DisableEnvd = true }},
		{name: "insecure Data Plane", mutate: func(r *ResolvedWorkspace) { r.DataPlane.Insecure = true }},
	} {
		t.Run("changes with the "+tc.name, func(t *testing.T) {
			t.Parallel()

			resolved := base()
			tc.mutate(resolved)

			got, err := ComputePlanFingerprint(workspace, resolved)
			require.NoError(t, err)
			assert.NotEqual(t, want, got)
		})
	}
}

const (
	testInitializerName        = "rc-initialize-0"
	testCrashLoopBackOffReason = "CrashLoopBackOff"
)

func TestWorkspaceInitializationAndSidecarFailure(t *testing.T) {
	t.Parallel()

	moduleFailureReport := &podmanifest.ModuleReport{
		Cause: "dockerd",
		Modules: []podmanifest.ModuleStatus{
			{
				Name:    "dockerd",
				State:   podmanifest.ModuleFailed,
				Reason:  podmanifest.ReasonStartFailed,
				Message: "docker daemon exited before socket ready",
			},
		},
	}

	nonAlways := corev1.ContainerRestartPolicy("Never")

	cases := []struct {
		name               string
		pod                *corev1.Pod
		wantInitReason     string
		wantInitMessage    string
		wantSidecarReason  string
		wantSidecarMessage string
	}{
		{
			name: "nil pod reports no failure",
			pod:  nil,
		},
		{
			name: "one-shot initContainer with nil restartPolicy exiting non-zero reports InitializationFailed",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name: testInitializerName,
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testInitializerName,
							State: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 17,
								},
							},
						},
					},
				},
			},
			wantInitReason:  ReasonInitializationFailed,
			wantInitMessage: "Workspace initializer rc-initialize-0 exited with code 17",
		},
		{
			name: "one-shot initContainer with non-Always restartPolicy in CrashLoopBackOff reports InitializationFailed",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          testInitializerName,
							RestartPolicy: &nonAlways,
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: testInitializerName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: testCrashLoopBackOffReason,
								},
							},
							LastTerminationState: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 2,
								},
							},
						},
					},
				},
			},
			wantInitReason:  ReasonInitializationFailed,
			wantInitMessage: "Workspace initializer rc-initialize-0 exited with code 2",
		},
		{
			name: "one-shot initContainer exiting 0 reports no failure",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name: testInitializerName,
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:  testInitializerName,
							Ready: true,
							State: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 0,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "native sidecar running and ready with prior non-zero exit reports no failure",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:  podspec.DockerContainerName,
							Ready: true,
							State: corev1.ContainerState{
								Running: &corev1.ContainerStateRunning{},
							},
							LastTerminationState: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 137,
									Reason:   "OOMKilled",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "native sidecar running after restart before readiness reports no failure",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:  podspec.DockerContainerName,
							Ready: false,
							State: corev1.ContainerState{
								Running: &corev1.ContainerStateRunning{},
							},
							LastTerminationState: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 137,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "native sidecar waiting on initial start reports no failure",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: podspec.DockerContainerName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: "PodInitializing",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "native sidecar in CrashLoopBackOff reports SidecarFailed and not InitializationFailed",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: podspec.DockerContainerName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: testCrashLoopBackOffReason,
								},
							},
							LastTerminationState: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 137,
									Reason:   "OOMKilled",
								},
							},
						},
					},
				},
			},
			wantSidecarReason:  ReasonSidecarFailed,
			wantSidecarMessage: "Workspace sidecar docker exited with code 137",
		},
		{
			name: "native sidecar terminated non-zero reports SidecarFailed and not InitializationFailed",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          "mount-home",
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: "mount-home",
							State: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 1,
									Reason:   "Error",
								},
							},
						},
					},
				},
			},
			wantSidecarReason:  ReasonSidecarFailed,
			wantSidecarMessage: "Workspace sidecar mount-home exited with code 1",
		},
		{
			name: "native sidecar terminated with Module table includes Module failure diagnosis",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: podspec.DockerContainerName,
							State: corev1.ContainerState{
								Waiting: &corev1.ContainerStateWaiting{
									Reason: testCrashLoopBackOffReason,
								},
							},
							LastTerminationState: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 2,
									Message:  string(moduleFailureReport.EncodeTerminationMessage()),
								},
							},
						},
					},
				},
			},
			wantSidecarReason:  ReasonSidecarFailed,
			wantSidecarMessage: "Workspace sidecar docker exited with code 2: Module dockerd is Failed (StartFailed): docker daemon exited before socket ready",
		},
		{
			name: "native sidecar exited 0 reports no failure",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name: podspec.DockerContainerName,
							State: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 0,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "healthy native sidecar with prior crash does not mask failing one-shot initializer",
			pod: &corev1.Pod{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{
							Name:          podspec.DockerContainerName,
							RestartPolicy: new(corev1.ContainerRestartPolicyAlways),
						},
						{
							Name: testInitializerName,
						},
					},
				},
				Status: corev1.PodStatus{
					InitContainerStatuses: []corev1.ContainerStatus{
						{
							Name:  podspec.DockerContainerName,
							Ready: true,
							State: corev1.ContainerState{
								Running: &corev1.ContainerStateRunning{},
							},
							LastTerminationState: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 137,
								},
							},
						},
						{
							Name: testInitializerName,
							State: corev1.ContainerState{
								Terminated: &corev1.ContainerStateTerminated{
									ExitCode: 9,
								},
							},
						},
					},
				},
			},
			wantInitReason:  ReasonInitializationFailed,
			wantInitMessage: "Workspace initializer rc-initialize-0 exited with code 9",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			initReason, initMessage := WorkspaceInitializationFailure(tc.pod)
			assert.Equal(t, tc.wantInitReason, initReason)
			assert.Equal(t, tc.wantInitMessage, initMessage)

			sidecarReason, sidecarMessage := WorkspaceSidecarFailure(tc.pod)
			assert.Equal(t, tc.wantSidecarReason, sidecarReason)
			assert.Equal(t, tc.wantSidecarMessage, sidecarMessage)
		})
	}
}

func BenchmarkComputePlanFingerprint(b *testing.B) {
	linux, err := podspec.Resolve(podspec.Target{OS: corev1.Linux})
	require.NoError(b, err)

	resolved := &ResolvedWorkspace{Runtime: linux, Image: "registry.example.com/runner:test"}

	for _, count := range []int{0, 16} {
		b.Run(fmt.Sprintf("mounts=%d", count), func(b *testing.B) {
			ws := &workspacesv1alpha1.Workspace{Name: "ws", Namespace: testPlannerNamespace}
			for i := range count {
				name := fmt.Sprintf("repo-%d", i)
				ws.Spec.Mounts = append(ws.Spec.Mounts, workspacesv1alpha1.WorkspaceMount{
					Name:          name,
					Path:          name,
					RepositoryRef: &workspacesv1alpha1.LocalReference{Name: name},
					ReadOnly:      true,
				})
			}

			b.ReportAllocs()

			for b.Loop() {
				_, err := ComputePlanFingerprint(ws, resolved)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
