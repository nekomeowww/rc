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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

const (
	testDRADeviceClass = "gpu.example.com"
	testDRANamespace   = "dra-ns"
)

func TestPlanWorkspaceGPU(t *testing.T) {
	t.Parallel()

	t.Run("synthesizes DRA template, merges user claims, and produces order-independent hash", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		wsA := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-dra",
			UID:       types.UID("uid-a"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:  1,
					Memory: &mem,
					Cores:  ptr.To(int32(25)),
				},
				ResourceClaims: []corev1.PodResourceClaim{
					{Name: "nic-a", ResourceClaimName: ptr.To("claim-a")},
					{Name: "nic-b", ResourceClaimName: ptr.To("claim-b")},
				},
			},
		}

		wsB := wsA.DeepCopy()
		wsB.Spec.ResourceClaims = []corev1.PodResourceClaim{
			{Name: "nic-b", ResourceClaimName: ptr.To("claim-b")},
			{Name: "nic-a", ResourceClaimName: ptr.To("claim-a")},
		}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		planA, rejA := planWorkspaceGPU(wsA, cfg)
		require.Nil(t, rejA)
		require.NotNil(t, planA.DesiredTemplate)
		assert.Empty(t, planA.Resources.Limits, "DRA mode must not emit extended GPU resources")
		require.Len(t, planA.PodClaims, 3)
		require.Len(t, planA.ContainerClaims, 3)

		planB, rejB := planWorkspaceGPU(wsB, cfg)
		require.Nil(t, rejB)
		assert.Equal(t, planA.ClaimsHash, planB.ClaimsHash, "claims hash must be order-independent")
	})

	t.Run("emits cores 0 in DRA mode for best-effort SM sharing and omits cores when nil", func(t *testing.T) {
		t.Parallel()

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		wsZero := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-dra-zero-cores",
			UID:       types.UID("uid-zero-cores"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count: 1,
					Cores: ptr.To(int32(0)),
				},
			},
		}
		planZero, rej := planWorkspaceGPU(wsZero, cfg)
		require.Nil(t, rej)
		require.NotNil(t, planZero.DesiredTemplate)
		reqZero := planZero.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly
		require.NotNil(t, reqZero.Capacity)
		coresQty, exists := reqZero.Capacity.Requests["cores"]
		require.True(t, exists, "cores=0 must emit cores capacity entry in DRA mode")
		assert.Equal(t, "0", coresQty.String())

		wsNil := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-dra-nil-cores",
			UID:       types.UID("uid-nil-cores"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count: 1,
				},
			},
		}
		planNil, rej := planWorkspaceGPU(wsNil, cfg)
		require.Nil(t, rej)
		require.NotNil(t, planNil.DesiredTemplate)
		reqNil := planNil.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly
		assert.Nil(t, reqNil.Capacity, "nil cores must omit capacity when memory is also unset")
	})

	t.Run("rejects missing deviceClassName when gpu.mode is DRA", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name: "ws-no-class", UID: types.UID("uid-nc"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}

		_, rej := planWorkspaceGPU(ws, managerconfig.GPUConfig{Mode: managerconfig.GPUModeDRA})
		require.NotNil(t, rej)
		assert.Equal(t, reasonDRAPlanInvalid, rej.Reason)
	})
}

func TestReconcileWorkspaceDRA(t *testing.T) {
	t.Parallel()

	extendedCfg := managerconfig.DefaultConfig().GPU
	extendedCfg.Mode = managerconfig.GPUModeExtended

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, resourcev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	t.Run("creates template, fans claims to runtime and docker containers, and GCs owned stale templates only", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-sysbox",
			UID:       types.UID("uid-sysbox"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				RuntimeClassName: ptr.To("sysbox-runc"),
				Docker:           &workspacesv1alpha1.WorkspaceDockerSpec{Enabled: true},
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:  1,
					Memory: &mem,
				},
			},
		}

		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testDRANamespace,
			Name:            "ws-sysbox-gpu-00000000",
			Labels:          map[string]string{workspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}
		foreignLabeled := &resourcev1.ResourceClaimTemplate{
			Namespace: testDRANamespace,
			Name:      "foreign-template",
			Labels:    map[string]string{workspaceManagedByLabel: ws.Name},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, ownedStale, foreignLabeled).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, rej := planWorkspaceGPU(ws, cfg)
		require.Nil(t, rej)

		rej, err := reconciler.reconcileWorkspaceDRA(context.Background(), ws, gpuPlan)
		require.NoError(t, err)
		require.Nil(t, rej)

		var list resourcev1.ResourceClaimTemplateList
		require.NoError(t, fakeClient.List(context.Background(), &list))

		names := make([]string, 0, len(list.Items))
		for i := range list.Items {
			names = append(names, list.Items[i].Name)
		}

		assert.Contains(t, names, gpuPlan.DesiredTemplate.Name)
		assert.NotContains(t, names, ownedStale.Name, "owned stale template must be GC'd")
		assert.Contains(t, names, foreignLabeled.Name, "foreign template with matching label must never be deleted")

		// Verify single-pass Pod rendering attaches claims to both runtime and docker containers.
		platform, err := rcplatform.Resolve(rcplatform.Target{
			OS:        corev1.Linux,
			Placement: rcplatform.Placement{RuntimeClassName: ptr.To("sysbox-runc")},
		})
		require.NoError(t, err)

		pod, err := platform.WorkspacePod(rcplatform.WorkspacePodIntent{
			Metadata:                metav1.ObjectMeta{Name: ws.Name, Namespace: ws.Namespace},
			Image:                   "registry.example.com/runner:v1",
			HomeClaim:               "ws-home",
			RCKubeImage:             "registry.example.com/rc-kube:v1",
			HostUsers:               ptr.To(false),
			PodResourceClaims:       gpuPlan.PodClaims,
			ContainerResourceClaims: gpuPlan.ContainerClaims,
			Docker: &rcplatform.WorkspaceDockerPodConfig{
				Image:        "docker:29-dind",
				Unprivileged: true,
			},
		})
		require.NoError(t, err)
		require.NotNil(t, pod.Spec.HostUsers)
		assert.False(t, *pod.Spec.HostUsers)
		require.Len(t, pod.Spec.ResourceClaims, 1)
		assert.Equal(t, gpuPlan.ContainerClaims, pod.Spec.Containers[0].Resources.Claims)

		var dockerSidecar *corev1.Container

		for i := range pod.Spec.InitContainers {
			if pod.Spec.InitContainers[i].Name == rcplatform.DockerContainerName {
				dockerSidecar = &pod.Spec.InitContainers[i]
				break
			}
		}

		require.NotNil(t, dockerSidecar)
		assert.Nil(t, dockerSidecar.SecurityContext.Privileged)
		assert.Equal(t, gpuPlan.ContainerClaims, dockerSidecar.Resources.Claims)
	})

	t.Run("collects owned template when switching from DRA back to Extended", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-mode-flip",
			UID:       types.UID("uid-mode-flip"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}

		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testDRANamespace,
			Name:            "ws-mode-flip-gpu-12345678",
			Labels:          map[string]string{workspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, ownedStale).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		gpuPlan, rej := planWorkspaceGPU(ws, extendedCfg)
		require.Nil(t, rej)
		assert.Nil(t, gpuPlan.DesiredTemplate)

		rej, err := reconciler.reconcileWorkspaceDRA(context.Background(), ws, gpuPlan)
		require.NoError(t, err)
		require.Nil(t, rej)

		var list resourcev1.ResourceClaimTemplateList
		require.NoError(t, fakeClient.List(context.Background(), &list))
		assert.Empty(t, list.Items, "owned template must be collected after switching from DRA to Extended")
	})

	t.Run("rejects foreign-owned template with matching name", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-conflict",
			UID:       types.UID("uid-conflict"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, rej := planWorkspaceGPU(ws, cfg)
		require.Nil(t, rej)

		foreign := &resourcev1.ResourceClaimTemplate{
			Namespace: testDRANamespace,
			Name:      gpuPlan.DesiredTemplate.Name,
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		rej, err := reconciler.reconcileWorkspaceDRA(context.Background(), ws, gpuPlan)
		require.NoError(t, err)
		require.NotNil(t, rej)
		assert.Equal(t, reasonDRATemplateFailed, rej.Reason)
	})

	t.Run("defers GC while live runtime Pod still exists even if status RuntimePodName is empty", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-pod-alive",
			UID:       types.UID("uid-pod-alive"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		livePod := &corev1.Pod{
			Namespace: testDRANamespace,
			Name:      ws.Name,
		}
		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testDRANamespace,
			Name:            "ws-pod-alive-gpu-oldhash1",
			Labels:          map[string]string{workspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, livePod, ownedStale).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		gpuPlan, rej := planWorkspaceGPU(ws, extendedCfg)
		require.Nil(t, rej)

		rej, err := reconciler.reconcileWorkspaceDRA(context.Background(), ws, gpuPlan)
		require.NoError(t, err)
		require.Nil(t, rej)

		var stillThere resourcev1.ResourceClaimTemplate
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{
			Namespace: ownedStale.Namespace,
			Name:      ownedStale.Name,
		}, &stillThere))
	})

	t.Run("returns retryable rejection when owned template is terminating", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-term",
			UID:       types.UID("uid-term"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:           1,
					DeviceClassName: "custom.gpu.example.io",
				},
			},
		}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		}

		gpuPlan, rej := planWorkspaceGPU(ws, cfg)
		require.Nil(t, rej)
		assert.Equal(t, "custom.gpu.example.io", gpuPlan.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly.DeviceClassName)

		now := metav1.Now()
		terminating := gpuPlan.DesiredTemplate.DeepCopy()
		terminating.DeletionTimestamp = &now
		terminating.Finalizers = []string{"test.rc.ayaka.io/hold"}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, terminating).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		rej, err := reconciler.reconcileWorkspaceDRA(context.Background(), ws, gpuPlan)
		require.NoError(t, err)
		require.NotNil(t, rej)
		assert.True(t, rej.Retryable)
		assert.Equal(t, reasonDRATemplateFailed, rej.Reason)
	})

	t.Run("rejects DRA GPU plan when deviceClassName is unset or user claim collides with rc-gpu", func(t *testing.T) {
		t.Parallel()

		wsMissingClass := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-no-class",
			UID:       types.UID("uid-no-class"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		_, rej := planWorkspaceGPU(wsMissingClass, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
		})
		require.NotNil(t, rej)
		assert.False(t, rej.Retryable)
		assert.Equal(t, reasonDRAPlanInvalid, rej.Reason)

		wsCollide := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-collide",
			UID:       types.UID("uid-collide"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
				ResourceClaims: []corev1.PodResourceClaim{
					{Name: workspaceGPUClaimName, ResourceClaimName: ptr.To("user-claim")},
				},
			},
		}
		_, rej = planWorkspaceGPU(wsCollide, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		})
		require.NotNil(t, rej)
		assert.Equal(t, reasonDRAPlanInvalid, rej.Reason)
		assert.Contains(t, rej.Message, "conflicts with synthesized claim")
	})

	t.Run("rounds sub-MiB GPU memory up in Extended mode and handles nil reader in runtimePodAbsent", func(t *testing.T) {
		t.Parallel()

		subMiB := resource.MustParse("1500Ki")
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-extended-roundup",
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{
					Count:  1,
					Memory: &subMiB,
					Cores:  ptr.To(int32(25)),
				},
			},
		}
		names := DefaultGPUResourceNames()
		gpuPlan, rej := planWorkspaceGPU(ws, managerconfig.GPUConfig{
			Mode:           managerconfig.GPUModeExtended,
			Resource:       string(names.Count),
			MemoryResource: string(names.Memory),
			CoresResource:  string(names.Cores),
		})
		require.Nil(t, rej)
		assert.Nil(t, gpuPlan.DesiredTemplate)
		memQty := gpuPlan.Resources.Requests[names.Memory]
		coresQty := gpuPlan.Resources.Limits[names.Cores]

		assert.Equal(t, int64(2), memQty.Value())
		assert.Equal(t, int64(25), coresQty.Value())

		nilReaderReconciler := &WorkspaceReconciler{}
		absent, err := nilReaderReconciler.runtimePodAbsent(context.Background(), ws)
		require.NoError(t, err)
		assert.True(t, absent)

		ws.Status.RuntimePodName = "running-pod"
		absent, err = nilReaderReconciler.runtimePodAbsent(context.Background(), ws)
		require.NoError(t, err)
		assert.False(t, absent)
	})
}
