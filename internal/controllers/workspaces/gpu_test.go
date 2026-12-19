package workspaces

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
)

// testGPUResources stands in for a HAMi install configured with its own
// resource-name prefix.
var testGPUResources = workspaceobj.GPUResourceNames{
	Count:  "gpu.example.com/gpu",
	Memory: "gpu.example.com/gpumem",
	Cores:  "gpu.example.com/gpucores",
}

func TestRuntimePodRequestsGPUThroughConfiguredResourceNames(t *testing.T) {
	t.Parallel()
	fixture := newAdmissionFixture(t, true)
	fixture.reconciler.GPUResources = testGPUResources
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
	assert.Equal(t, pod.Name, fixture.workspace.Status.RuntimePodName, "the Pod exists while it waits for a node")

	pod.Status.Conditions[0].Status = corev1.ConditionTrue
	pod.Status.Conditions[0].Reason = ""
	pod.Status.Conditions[0].Message = ""
	require.NoError(t, fixture.client.Status().Update(fixture.ctx, pod))
	fixture.reconcile(t)
	assert.Equal(t, workspaceobj.ReasonStarting, fixture.ready(t).Reason, "a scheduled Pod is starting again")
}

const (
	testDRADeviceClass = "gpu.example.com"
)

func TestReconcileWorkspaceDRA(t *testing.T) {
	t.Parallel()

	extendedCfg := managerconfig.DefaultConfig().GPU
	extendedCfg.Mode = managerconfig.GPUModeExtended

	t.Run("creates the active template and collects only stale owned templates", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		f := newAdmissionFixture(t, true)
		require.NoError(t, resourcev1.AddToScheme(f.reconciler.Scheme))
		ws := f.workspace
		ws.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{
			Count:  1,
			Memory: &mem,
		}
		require.NoError(t, f.client.Update(f.ctx, ws))

		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testNamespace,
			Name:            "ws-sysbox-gpu-00000000",
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}
		foreignLabeled := &resourcev1.ResourceClaimTemplate{
			Namespace: testNamespace,
			Name:      "foreign-template",
			Labels:    map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
		}

		fakeClient := f.client
		require.NoError(t, fakeClient.Create(f.ctx, ownedStale))
		require.NoError(t, fakeClient.Create(f.ctx, foreignLabeled))

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, rej := workspaceobj.PlanGPU(ws, cfg)
		require.Nil(t, rej)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{Runtime: managerconfig.RuntimeConfig{RunnerImage: testRunnerImage}, GPU: cfg}, nil, "1")
		require.NoError(t, err)

		f.reconciler.Config = store
		f.reconcile(t)

		var list resourcev1.ResourceClaimTemplateList
		require.NoError(t, fakeClient.List(context.Background(), &list))

		names := make([]string, 0, len(list.Items))
		for i := range list.Items {
			names = append(names, list.Items[i].Name)
		}

		assert.Contains(t, names, gpuPlan.DesiredTemplate.Name)
		assert.NotContains(t, names, ownedStale.Name, "owned stale template must be GC'd")
		assert.Contains(t, names, foreignLabeled.Name, "foreign template with matching label must never be deleted")

		podOnCluster := new(corev1.Pod)
		require.NoError(t, f.client.Get(f.ctx, client.ObjectKeyFromObject(ws), podOnCluster))
		require.Len(t, podOnCluster.Spec.ResourceClaims, 1)
		assert.Equal(t, gpuPlan.ContainerClaims, podOnCluster.Spec.Containers[0].Resources.Claims)

		// Also verify the same plan attaches claims to the Docker sidecar.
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

		f := newAdmissionFixture(t, true)
		require.NoError(t, resourcev1.AddToScheme(f.reconciler.Scheme))
		ws := f.workspace
		ws.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{Count: 1}
		require.NoError(t, f.client.Update(f.ctx, ws))

		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testNamespace,
			Name:            "ws-mode-flip-gpu-12345678",
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := f.client
		require.NoError(t, fakeClient.Create(f.ctx, ownedStale))

		gpuPlan, rej := workspaceobj.PlanGPU(ws, extendedCfg)
		require.Nil(t, rej)
		assert.Nil(t, gpuPlan.DesiredTemplate)

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{Runtime: managerconfig.RuntimeConfig{RunnerImage: testRunnerImage}, GPU: extendedCfg}, nil, "1")
		require.NoError(t, err)

		f.reconciler.Config = store
		f.reconcile(t)

		var list resourcev1.ResourceClaimTemplateList
		require.NoError(t, fakeClient.List(context.Background(), &list))
		assert.Empty(t, list.Items, "owned template must be collected after switching from DRA to Extended")
	})

	t.Run("rejects foreign-owned template with matching name", func(t *testing.T) {
		t.Parallel()

		f := newAdmissionFixture(t, true)
		require.NoError(t, resourcev1.AddToScheme(f.reconciler.Scheme))
		ws := f.workspace
		ws.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{Count: 1}
		require.NoError(t, f.client.Update(f.ctx, ws))

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA: &managerconfig.GPUDRAConfig{
				DeviceClassName: testDRADeviceClass,
			},
		}

		gpuPlan, rej := workspaceobj.PlanGPU(ws, cfg)
		require.Nil(t, rej)

		foreign := &resourcev1.ResourceClaimTemplate{
			Namespace: testNamespace,
			Name:      gpuPlan.DesiredTemplate.Name,
		}

		fakeClient := f.client
		require.NoError(t, fakeClient.Create(f.ctx, foreign))

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{Runtime: managerconfig.RuntimeConfig{RunnerImage: testRunnerImage}, GPU: cfg}, nil, "1")
		require.NoError(t, err)

		f.reconciler.Config = store
		result := f.reconcile(t)
		assert.Equal(t, workspaceobj.ReasonDRATemplateFailed, f.ready(t).Reason)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, client.ObjectKeyFromObject(ws), new(corev1.Pod))))
		require.Zero(t, result.RequeueAfter)
	})

	t.Run("defers GC while live runtime Pod still exists even if status RuntimePodName is empty", func(t *testing.T) {
		t.Parallel()

		f := newAdmissionFixture(t, true)
		require.NoError(t, resourcev1.AddToScheme(f.reconciler.Scheme))
		ws := f.workspace
		ws.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{Count: 1}
		require.NoError(t, f.client.Update(f.ctx, ws))
		livePod := &corev1.Pod{
			Namespace: testNamespace,
			Name:      ws.Name,
		}
		ownedStale := &resourcev1.ResourceClaimTemplate{
			Namespace:       testNamespace,
			Name:            "ws-pod-alive-gpu-oldhash1",
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: ws.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ws, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}

		fakeClient := f.client
		require.NoError(t, fakeClient.Create(f.ctx, livePod))
		require.NoError(t, fakeClient.Create(f.ctx, ownedStale))

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{Runtime: managerconfig.RuntimeConfig{RunnerImage: testRunnerImage}, GPU: extendedCfg}, nil, "1")
		require.NoError(t, err)

		f.reconciler.Config = store
		f.reconcile(t)

		var stillThere resourcev1.ResourceClaimTemplate
		require.NoError(t, fakeClient.Get(context.Background(), types.NamespacedName{
			Namespace: ownedStale.Namespace,
			Name:      ownedStale.Name,
		}, &stillThere))
	})

	t.Run("returns retryable rejection when owned template is terminating", func(t *testing.T) {
		t.Parallel()

		f := newAdmissionFixture(t, true)
		require.NoError(t, resourcev1.AddToScheme(f.reconciler.Scheme))
		ws := f.workspace
		ws.Spec.GPU = &workspacesv1alpha1.WorkspaceGPU{
			Count:           1,
			DeviceClassName: "custom.gpu.example.io",
		}
		require.NoError(t, f.client.Update(f.ctx, ws))

		cfg := managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		}

		gpuPlan, rej := workspaceobj.PlanGPU(ws, cfg)
		require.Nil(t, rej)
		assert.Equal(t, "custom.gpu.example.io", gpuPlan.DesiredTemplate.Spec.Spec.Devices.Requests[0].Exactly.DeviceClassName)

		terminating := gpuPlan.DesiredTemplate.DeepCopy()

		terminating.Finalizers = []string{"test.rc.ayaka.io/hold"}

		fakeClient := f.client
		terminating.DeletionTimestamp = nil
		require.NoError(t, fakeClient.Create(f.ctx, terminating))
		require.NoError(t, fakeClient.Delete(f.ctx, terminating))

		store, err := managerconfig.NewStore(managerconfig.ManagerConfig{Runtime: managerconfig.RuntimeConfig{RunnerImage: testRunnerImage}, GPU: cfg}, nil, "1")
		require.NoError(t, err)

		f.reconciler.Config = store
		result := f.reconcile(t)
		assert.Equal(t, workspaceobj.ReasonDRATemplateFailed, f.ready(t).Reason)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, client.ObjectKeyFromObject(ws), new(corev1.Pod))))
		require.Positive(t, result.RequeueAfter)
	})

	t.Run("rejects DRA GPU plan when deviceClassName is unset or user claim collides with rc-gpu", func(t *testing.T) {
		t.Parallel()

		wsMissingClass := &workspacesv1alpha1.Workspace{
			Namespace: testNamespace,
			Name:      "ws-no-class",
			UID:       types.UID("uid-no-class"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
			},
		}
		_, rej := workspaceobj.PlanGPU(wsMissingClass, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
		})
		require.NotNil(t, rej)
		assert.False(t, rej.Retryable)
		assert.Equal(t, workspaceobj.ReasonDRAPlanInvalid, rej.Reason)

		wsCollide := &workspacesv1alpha1.Workspace{
			Namespace: testNamespace,
			Name:      "ws-collide",
			UID:       types.UID("uid-collide"),
			Spec: workspacesv1alpha1.WorkspaceSpec{
				GPU: &workspacesv1alpha1.WorkspaceGPU{Count: 1},
				ResourceClaims: []corev1.PodResourceClaim{
					{Name: workspaceobj.WorkspaceGPUClaimName, ResourceClaimName: ptr.To("user-claim")},
				},
			},
		}
		_, rej = workspaceobj.PlanGPU(wsCollide, managerconfig.GPUConfig{
			Mode: managerconfig.GPUModeDRA,
			DRA:  &managerconfig.GPUDRAConfig{DeviceClassName: testDRADeviceClass},
		})
		require.NotNil(t, rej)
		assert.Equal(t, workspaceobj.ReasonDRAPlanInvalid, rej.Reason)
		assert.Contains(t, rej.Message, "conflicts with synthesized claim")
	})

	t.Run("rounds sub-MiB GPU memory up in Extended mode", func(t *testing.T) {
		t.Parallel()

		subMiB := resource.MustParse("1500Ki")
		ws := &workspacesv1alpha1.Workspace{
			Namespace: testNamespace,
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
		gpuPlan, rej := workspaceobj.PlanGPU(ws, managerconfig.GPUConfig{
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
	})
}

// ROOT CAUSE:
//
// Template GC checked ownership in a list and then deleted by name.
// A replacement could lose its template between those requests. Use
// the observed UID as a delete precondition and retry after conflict.
func TestClaimTemplateDeletion(t *testing.T) {
	t.Parallel()
	t.Run("a replacement survives a stale list", func(t *testing.T) {
		t.Parallel()
		f := newAdmissionFixture(t, true)
		require.NoError(t, resourcev1.AddToScheme(f.reconciler.Scheme))
		stale := &resourcev1.ResourceClaimTemplate{
			Name:            testPreviousName,
			Namespace:       f.workspace.Namespace,
			UID:             "previous-uid",
			Labels:          map[string]string{workspaceobj.WorkspaceManagedByLabel: f.workspace.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(f.workspace, workspacesv1alpha1.SchemeGroupVersion.WithKind("Workspace"))},
		}
		require.NoError(t, f.client.Create(f.ctx, stale))
		key := client.ObjectKeyFromObject(stale)
		f.reconciler.Client = interceptor.NewClient(f.client, interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				require.Equal(t, key, client.ObjectKeyFromObject(obj))
				require.NoError(t, c.Delete(ctx, obj))

				replacement := stale.DeepCopy()
				replacement.UID = testReplacementUID
				replacement.ResourceVersion = ""
				replacement.OwnerReferences = nil
				require.NoError(t, c.Create(ctx, replacement))
				// The fake client does not enforce UID preconditions.
				options := (&client.DeleteOptions{}).ApplyOptions(opts)
				if options.Preconditions != nil && options.Preconditions.UID != nil && *options.Preconditions.UID != replacement.UID {
					return apierrors.NewConflict(resourcev1.Resource("resourceclaimtemplates"), stale.Name, context.Canceled)
				}

				return c.Delete(ctx, obj, opts...)
			},
		})
		req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.workspace)}
		_, err := f.reconciler.Reconcile(f.ctx, req)
		require.True(t, apierrors.IsConflict(err), "replacement must interrupt deletion: %v", err)
		require.True(t, apierrors.IsNotFound(f.client.Get(f.ctx, req.NamespacedName, new(corev1.Pod))))
		f.reconcile(t)
		require.NoError(t, f.client.Get(f.ctx, key, stale))
		require.Equal(t, types.UID(testReplacementUID), stale.UID)
	})
}
