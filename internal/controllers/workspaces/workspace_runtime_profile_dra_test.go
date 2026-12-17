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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
)

const (
	testHAMIDeviceClass = "hami-core-gpu.project-hami.io"
	testDRANamespace    = "dra-test-ns"
)

func TestValidateWorkspaceRuntimeCapabilities(t *testing.T) {
	t.Parallel()

	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	t.Run("rejects sysbox with Block home volume", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("sysbox-runc"),
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					VolumeMode: ptr.To(corev1.PersistentVolumeBlock),
				},
			},
		}
		resolved := &resolvedWorkspace{
			runtime: platform,
			storage: *ws.Spec.Storage,
		}
		mgrCfg := reconciledManagerConfig{}

		rcName, profile := resolveWorkspaceRuntimeProfile(ws, mgrCfg)
		reason, msg := validateWorkspaceRuntimeCapabilities(ws, resolved, mgrCfg, rcName, profile)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, reason)
		assert.Contains(t, msg, "volumeMode=Block")
	})

	t.Run("accepts sysbox DinD when global docker storageVolumeMode is block", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("sysbox-runc"),
				Storage: &workspacesv1alpha1.PersistentStorageSpec{
					VolumeMode: ptr.To(corev1.PersistentVolumeFilesystem),
				},
				Docker: &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			},
		}
		resolved := &resolvedWorkspace{
			runtime: platform,
			storage: *ws.Spec.Storage,
		}
		mgrCfg := reconciledManagerConfig{
			docker: DockerConfig{
				StorageVolumeMode: DockerStorageVolumeModeBlock,
			},
		}

		rcName, profile := resolveWorkspaceRuntimeProfile(ws, mgrCfg)
		reason, msg := validateWorkspaceRuntimeCapabilities(ws, resolved, mgrCfg, rcName, profile)
		assert.Empty(t, reason, msg)
	})

	t.Run("rejects kata with host-device DRA GPU", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("kata-clh-runtime-rs"),
				GPU:              &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		resolved := &resolvedWorkspace{runtime: platform}
		mgrCfg := reconciledManagerConfig{
			gpuMode: managerconfig.GPUModeDRA,
			gpuDRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testHAMIDeviceClass,
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		rcName, profile := resolveWorkspaceRuntimeProfile(ws, mgrCfg)
		reason, msg := validateWorkspaceRuntimeCapabilities(ws, resolved, mgrCfg, rcName, profile)
		assert.Equal(t, reasonIncompatibleRuntimeCapabilities, reason)
		assert.Contains(t, msg, "VFIO")
	})

	t.Run("accepts gvisor nvproxy with host-device DRA GPU without DinD", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("gvisor"),
				GPU:              &workspacesv1alpha1.WorkspaceGPU{Count: 1},
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: false},
			},
		}
		resolved := &resolvedWorkspace{runtime: platform}
		mgrCfg := reconciledManagerConfig{
			gpuMode: managerconfig.GPUModeDRA,
			gpuDRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testHAMIDeviceClass,
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		rcName, profile := resolveWorkspaceRuntimeProfile(ws, mgrCfg)
		reason, _ := validateWorkspaceRuntimeCapabilities(ws, resolved, mgrCfg, rcName, profile)
		assert.Empty(t, reason)
	})

	t.Run("accepts sysbox unprivileged DinD and sets hostUsers=false", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("sysbox-runc"),
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				GPU:              &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		resolved := &resolvedWorkspace{runtime: platform, lxcfsDir: testLXCFSDir}
		mgrCfg := reconciledManagerConfig{
			gpuMode: managerconfig.GPUModeDRA,
			gpuDRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testHAMIDeviceClass,
				DriverType:      managerconfig.DRADriverTypeHostDevice,
			},
		}

		rcName, profile := resolveWorkspaceRuntimeProfile(ws, mgrCfg)
		reason, _ := validateWorkspaceRuntimeCapabilities(ws, resolved, mgrCfg, rcName, profile)
		assert.Empty(t, reason)
		require.NotNil(t, resolved.hostUsers)
		assert.False(t, *resolved.hostUsers)
		assert.Empty(t, resolved.lxcfsDir)
	})
}

func TestReconcileWorkspaceDRAAndPodClaimsFanOut(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, resourcev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	cli := fake.NewClientBuilder().WithScheme(scheme).Build()
	reconciler := &WorkspaceReconciler{
		Client:    cli,
		APIReader: cli,
		Scheme:    scheme,
	}

	mem := resource.MustParse("2048Mi")
	ws := &workspacesv1alpha1.Workspace{
		Name:      "gpu-ws",
		Namespace: testDRANamespace,
		UID:       types.UID("uid-gpu-ws"),
		Spec: workspacesv1alpha1.WorkspaceSpec{
			RuntimeClassName: ptr.To("sysbox-runc"),
			Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
			GPU: &workspacesv1alpha1.WorkspaceGPU{
				Count:  1,
				Memory: &mem,
				Cores:  25,
			},
			ResourceClaims: []corev1.PodResourceClaim{
				{Name: "extra-dev", ResourceClaimName: ptr.To("shared-dev")},
			},
		},
	}

	platform, err := rcplatform.Resolve(rcplatform.Target{
		OS:        corev1.Linux,
		Placement: rcplatform.Placement{RuntimeClassName: ptr.To("sysbox-runc")},
	})
	require.NoError(t, err)

	resolved := &resolvedWorkspace{
		runtime:           platform,
		image:             testRunnerImage,
		rcKubeImage:       "ghcr.io/nekomeowww/rc/rc-kube:0.54.0",
		homeClaimName:     "workspace-gpu-ws-home",
		podLevelResources: true,
		gpuMode:           managerconfig.GPUModeDRA,
		hostUsers:         ptr.To(false),
		docker: &rcplatform.WorkspaceDockerPodConfig{
			Image:        "docker:29-dind",
			Unprivileged: true,
		},
	}

	mgrCfg := reconciledManagerConfig{
		gpuMode: managerconfig.GPUModeDRA,
		gpuDRA: &managerconfig.GPUDRAConfig{
			DeviceClassName: "hami-core-gpu.project-hami.io",
		},
	}

	reason, msg, err := reconciler.reconcileWorkspaceDRA(context.Background(), ws, resolved, mgrCfg)
	require.NoError(t, err)
	assert.Empty(t, reason, msg)
	require.Len(t, resolved.podResourceClaims, 2)
	assert.Equal(t, resourceclaim.ReservedWorkspaceGPUClaimName, resolved.podResourceClaims[0].Name)
	assert.NotEmpty(t, resolved.activeGPUTemplateName)

	// Verify ResourceClaimTemplate was created with OwnerReference.
	tmpl := &resourcev1.ResourceClaimTemplate{}
	require.NoError(t, cli.Get(context.Background(), types.NamespacedName{
		Namespace: testDRANamespace,
		Name:      resolved.activeGPUTemplateName,
	}, tmpl))
	require.Len(t, tmpl.OwnerReferences, 1)
	assert.Equal(t, "gpu-ws", tmpl.OwnerReferences[0].Name)

	// Build runtime Pod and verify claims fan out to BOTH rc-kube and unprivileged docker sidecar.
	pod, err := workspaceRuntimePod(ws, resolved)
	require.NoError(t, err)
	require.NotNil(t, pod.Spec.HostUsers)
	assert.False(t, *pod.Spec.HostUsers)
	require.Len(t, pod.Spec.ResourceClaims, 2)
	assert.Len(t, pod.Spec.Containers[0].Resources.Claims, 2)

	var dockerContainer *corev1.Container

	for i := range pod.Spec.InitContainers {
		if pod.Spec.InitContainers[i].Name == rcplatform.DockerContainerName {
			dockerContainer = &pod.Spec.InitContainers[i]
		}
	}

	require.NotNil(t, dockerContainer)
	assert.Nil(t, dockerContainer.SecurityContext.Privileged, "sysbox DinD sidecar must not be privileged")
	assert.Len(t, dockerContainer.Resources.Claims, 2, "DinD sidecar must also receive DRA claims")
}

func TestWarmPoolRuntimeClassMismatchAndDRABypass(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	// warmPodMatchesWorkspace previously ignored RuntimeClassName, allowing a
	// Workspace requesting sysbox-runc to adopt a Kata warm Pod.
	candidate := &corev1.Pod{
		Spec: corev1.PodSpec{
			RuntimeClassName: ptr.To("kata-clh-runtime-rs"),
			Containers: []corev1.Container{
				{Name: "rc-kube", Image: testRunnerImage},
			},
		},
	}
	ws := &workspacesv1alpha1.Workspace{
		Spec: workspacesv1alpha1.WorkspaceSpec{
			RuntimeClassName: ptr.To("sysbox-runc"),
		},
	}
	resolved := &resolvedWorkspace{image: testRunnerImage}

	assert.False(t, warmPodMatchesWorkspace(candidate, ws, resolved, corev1.ResourceRequirements{}, reconciledManagerConfig{}))

	// Generic spec.resourceClaims must bypass WarmPool.
	platform, err := rcplatform.Resolve(rcplatform.Target{OS: corev1.Linux})
	require.NoError(t, err)

	wsWithClaim := &workspacesv1alpha1.Workspace{
		Spec: workspacesv1alpha1.WorkspaceSpec{
			WarmPoolRef: &workspacesv1alpha1.LocalReference{Name: "pool-1"},
			ResourceClaims: []corev1.PodResourceClaim{
				{Name: "extra", ResourceClaimName: ptr.To("claim-1")},
			},
		},
	}
	assert.False(t, workspaceEligibleForWarmPool(wsWithClaim, &resolvedWorkspace{runtime: platform}, ""))
}
