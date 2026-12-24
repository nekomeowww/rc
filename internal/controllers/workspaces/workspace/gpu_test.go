package workspacectrl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

// testGPUResources stands in for a HAMi install configured with its own
// resource-name prefix.
var testGPUResources = workspaceobj.GPUResourceNames{
	Count:  "gpu.example.com/gpu",
	Memory: "gpu.example.com/gpumem",
	Cores:  "gpu.example.com/gpucores",
}

func TestWorkspaceGPU(t *testing.T) {
	t.Parallel()

	t.Run("requests GPUs through the configured resource names", func(t *testing.T) {
		t.Parallel()
		fixture := newAdmissionFixture(t, true)
		fixture.reconciler.Config = newTestManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
			cfg.GPU.Resource = string(testGPUResources.Count)
			cfg.GPU.MemoryResource = string(testGPUResources.Memory)
			cfg.GPU.CoresResource = string(testGPUResources.Cores)
		})
		fixture.workspace.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{
			Count:  1,
			Memory: new(resource.MustParse("1500Mi")),
			Cores:  ptr.To(int32(10)),
		}
		fixture.workspace.Spec.Resources = corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("8Gi")},
		}
		require.NoError(t, fixture.client.Update(fixture.ctx, fixture.workspace))

		fixture.reconcile(t)

		pod := new(corev1.Pod)
		require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

		var resources corev1.ResourceRequirements

		for _, container := range pod.Spec.Containers {
			if container.Name == workspaceobj.RuntimeContainerName {
				resources = container.Resources
			}
		}

		want := corev1.ResourceList{
			testGPUResources.Count:  resource.MustParse("1"),
			testGPUResources.Memory: resource.MustParse("1500"),
			testGPUResources.Cores:  resource.MustParse("10"),
		}
		for name, quantity := range want {
			assert.Zero(t, quantity.Cmp(resources.Limits[name]), "limit %s", name)
			assert.Zero(t, quantity.Cmp(resources.Requests[name]), "request %s", name)
		}

		memory := resource.MustParse("8Gi")
		assert.Zero(t, memory.Cmp(resources.Limits[corev1.ResourceMemory]), "keep spec.resources")
		assert.NotContains(t, resources.Limits, corev1.ResourceName("nvidia.com/gpu"), "use only the configured names")
	})

	t.Run("keeps the plan fingerprint without a GPU", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
		}}}
		before, err := workspaceobj.ComputePlanFingerprint(ws, &workspaceobj.ResolvedWorkspace{})
		require.NoError(t, err)

		after, err := workspaceobj.ComputePlanFingerprint(ws, &workspaceobj.ResolvedWorkspace{GPUResources: testGPUResources})
		require.NoError(t, err)

		assert.Equal(t, before, after, "configuring GPU resource names does not replace Pods without spec.gpu")
	})
}

// ROOT CAUSE:
// A runtime Pod that no node can fit, for example one asking for a GPU
// resource name no node advertises, stayed Pending while the Workspace said
// Starting, so a waiting caller never learned why.
func TestUnschedulableRuntimePodIsReported(t *testing.T) {
	t.Parallel()
	fixture := newAdmissionFixture(t, true)
	fixture.reconcile(t)

	pod := new(corev1.Pod)
	require.NoError(t, fixture.client.Get(fixture.ctx, client.ObjectKeyFromObject(fixture.workspace), pod))

	const schedulerMessage = "0/15 nodes are available: 4 Insufficient nvidia.com/gpu, 11 node(s) had untolerated taint(s)."

	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = []corev1.PodCondition{{
		Type:    corev1.PodScheduled,
		Status:  corev1.ConditionFalse,
		Reason:  corev1.PodReasonUnschedulable,
		Message: schedulerMessage,
	}}
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))

	fixture.reconcile(t)

	ready := fixture.ready(t)
	assert.Equal(t, metav1.ConditionFalse, ready.Status)
	assert.Equal(t, workspacesv1alpha1.WorkspaceReasonUnschedulable, ready.Reason)
	assert.Contains(t, ready.Message, schedulerMessage, "carry the scheduler's explanation")
	assert.Equal(t, pod.Name, fixture.workspace.Status.PodName, "the Pod exists while it waits for a node")

	pod.Status.Conditions[0].Status = corev1.ConditionTrue
	pod.Status.Conditions[0].Reason = ""
	pod.Status.Conditions[0].Message = ""
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
	fixture.reconcile(t)
	assert.Equal(t, workspaceobj.ReasonStarting, fixture.ready(t).Reason, "a scheduled Pod is starting again")
}

const (
	testDRADeviceClass = "gpu.example.com"
	testDRANamespace   = "dra-ns"
)

func TestReconcileWorkspaceDRA(t *testing.T) {
	t.Parallel()

	extendedCfg := managerconfig.DefaultConfig().GPU
	extendedCfg.Mode = managerconfig.GPUModeExtended

	scheme := newTestScheme(t)

	// ROOT CAUSE:
	//
	// SyncGPUClaims read the runtime Pod live whenever the cache showed none,
	// to make sure no Pod used a superseded template before it deleted one. It
	// did so also when there was no superseded template to delete, so every
	// Workspace start, GPU or not, cost one uncached Pod GET.
	//
	// The superseded templates are now looked up in the cache first; without
	// one there is nothing to delete and no live read.
	t.Run("reads nothing live without a superseded template", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{Namespace: testDRANamespace, Name: "ws-no-gpu", UID: types.UID("uid-no-gpu")}
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws).Build()
		live := k8stest.NewCallCounter()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: live.Wrap(fakeClient), Scheme: scheme}

		require.NoError(t, (&workspace.Workspace{
			Raw:  ws,
			Plan: &workspaceobj.ResolvedWorkspace{},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))
		assert.Zero(t, live.Snapshot().Reads())
	})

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
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}
		foreignLabeled := &resourcev1.ResourceClaimTemplate{
			Namespace: testDRANamespace,
			Name:      "foreign-template",
			Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, ownedStale, foreignLabeled).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, err := workspaceobj.PlanGPU(ws, cfg)
		require.NoError(t, err)

		require.NoError(t, (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))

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
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, ownedStale).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		gpuPlan, err := workspaceobj.PlanGPU(ws, extendedCfg)
		require.NoError(t, err)
		assert.Nil(t, gpuPlan.DesiredTemplate)

		require.NoError(t, (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))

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

		gpuPlan, err := workspaceobj.PlanGPU(ws, cfg)
		require.NoError(t, err)

		foreign := &resourcev1.ResourceClaimTemplate{
			Namespace: testDRANamespace,
			Name:      gpuPlan.DesiredTemplate.Name,
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, foreign).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, Scheme: scheme}

		err = (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonDRATemplateFailed, rej.Reason)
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
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, livePod, ownedStale).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		gpuPlan, err := workspaceobj.PlanGPU(ws, extendedCfg)
		require.NoError(t, err)

		require.NoError(t, (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader()))

		var stillThere resourcev1.ResourceClaimTemplate
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{
			Namespace: ownedStale.Namespace,
			Name:      ownedStale.Name,
		}, &stillThere))
	})

	t.Run("blocks while the owned template is terminating", func(t *testing.T) {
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

		gpuPlan, err := workspaceobj.PlanGPU(ws, cfg)
		require.NoError(t, err)
		assert.Equal(t, "custom.gpu.example.io", gpuPlan.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly.DeviceClassName)

		now := metav1.Now()
		terminating := gpuPlan.DesiredTemplate.DeepCopy()
		terminating.DeletionTimestamp = &now
		terminating.Finalizers = []string{"test.rc.ayaka.io/hold"}

		fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, terminating).Build()
		reconciler := &WorkspaceReconciler{Client: fakeClient, APIReader: fakeClient, Scheme: scheme}

		err = (&workspace.Workspace{
			Raw: ws,
			Plan: &workspaceobj.ResolvedWorkspace{
				GPUPlan: gpuPlan,
			},
		}).SyncGPUClaims(context.Background(), reconciler.kube().Client(), reconciler.kube().LiveReader())
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Zero(t, rej.RetryAfter, "the ResourceClaimTemplate watch wakes the Workspace")
		assert.Equal(t, workspaceobj.ReasonDRATemplateFailed, rej.Reason)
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
		_, err := workspaceobj.PlanGPU(wsMissingClass, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
		})
		rej, ok := asRejection(err)
		require.True(t, ok)
		assert.Zero(t, rej.RetryAfter)
		assert.Equal(t, workspaceobj.ReasonDRAPlanInvalid, rej.Reason)

		wsCollide := &workspacesv1alpha1.Workspace{
			Namespace: testDRANamespace,
			Name:      "ws-collide",
			UID:       types.UID("uid-collide"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
				ResourceClaims: []corev1.PodResourceClaim{
					{Name: workspaceobj.WorkspaceGPUClaimName, ResourceClaimName: ptr.To("user-claim")},
				},
			},
		}
		_, err = workspaceobj.PlanGPU(wsCollide, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		})
		rej, ok = asRejection(err)
		require.True(t, ok)
		assert.Equal(t, workspaceobj.ReasonDRAPlanInvalid, rej.Reason)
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
		names := workspaceobj.DefaultGPUResourceNames()
		gpuPlan, err := workspaceobj.PlanGPU(ws, managerconfig.GPUConfig{
			Mode:           managerconfig.GPUModeExtended,
			Resource:       string(names.Count),
			MemoryResource: string(names.Memory),
			CoresResource:  string(names.Cores),
		})
		require.NoError(t, err)
		assert.Nil(t, gpuPlan.DesiredTemplate)
		memQty := gpuPlan.Resources.Requests[names.Memory]
		coresQty := gpuPlan.Resources.Limits[names.Cores]

		assert.Equal(t, int64(2), memQty.Value())
		assert.Equal(t, int64(25), coresQty.Value())
	})
}
