package workspaces

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// testGPUResources stands in for a HAMi install configured with its own
// resource-name prefix.
var testGPUResources = GPUResourceNames{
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
		if container.Name == runtimeContainerName {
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

func TestWorkspaceResourcesRoundsGPUMemoryUpToMebibytes(t *testing.T) {
	t.Parallel()

	spec := workspacesv1alpha1.WorkspaceSpec{GPU: &workspacesv1alpha1.WorkspaceGPU{Memory: new(resource.MustParse("2G"))}}

	defaults := DefaultGPUResourceNames()
	resources := workspaceResources(spec, defaults)

	// 2G is 2,000,000,000 bytes, 1907.35 MiB.
	assert.Equal(t, "1908", new(resources.Limits[defaults.Memory]).String())
	assert.NotContains(t, resources.Limits, defaults.Count, "request only the GPU fields that are set")
}

func TestWorkspaceResourcesWithoutGPUKeepsTheTopologyHash(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{Spec: workspacesv1alpha1.WorkspaceSpec{Resources: corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
	}}}
	before, err := workspaceTopologyHash(workspace, &resolvedWorkspace{})
	require.NoError(t, err)

	after, err := workspaceTopologyHash(workspace, &resolvedWorkspace{gpuResources: testGPUResources})
	require.NoError(t, err)

	assert.Equal(t, before, after, "configuring GPU resource names does not replace Pods without spec.gpu")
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
	assert.Equal(t, reasonStarting, fixture.ready(t).Reason, "a scheduled Pod is starting again")
}
