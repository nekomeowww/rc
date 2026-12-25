package blockmount

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const (
	testBlockHomeName    = "home"
	testBlockRCKubeImage = "rc-kube:latest"
)

// ROOT CAUSE:
//
// BlockMount.Sidecar previously hardcoded Limits.Memory=128Mi and Requests
// (10m CPU, 32Mi memory). When a Pod had no memory limit under Kata CLH,
// 128Mi became the sole memory limit and capped the entire microVM to ~130MiB.
// When PodLevelResources was active, those hardcoded container resources leaked
// CPU/memory requests and collided with pod.Spec.Resources.
//
// SidecarResourcesForPod and BlockMount.Resources now adapt sidecar container
// resources to the Pod's resource model.
func TestSidecarResourcesForPod(t *testing.T) {
	t.Parallel()

	t.Run("omits memory limit when parent intent has no memory limit", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{}, false)
		assert.Equal(t, resource.MustParse("10m"), res.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), res.Requests[corev1.ResourceMemory])
		assert.Empty(t, res.Limits)
	})

	t.Run("omits memory limit when parent intent has zero memory limit", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("0"),
			},
		}, false)
		assert.Empty(t, res.Limits)
		assert.Equal(t, resource.MustParse("32Mi"), res.Requests[corev1.ResourceMemory])
	})

	t.Run("keeps default 128Mi memory limit when parent intent sets container memory limit", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		}, false)
		assert.Equal(t, DefaultSidecarResources(), res)
	})

	t.Run("clears container CPU and memory when PodLevelResources sets memory only", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("2Gi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
		}, true)
		assert.Empty(t, res.Requests)
		assert.Empty(t, res.Limits)
	})

	t.Run("omits memory limit when PodLevelResources is enabled but parent has no CPU or memory", func(t *testing.T) {
		t.Parallel()

		res := SidecarResourcesForPod(corev1.ResourceRequirements{
			Limits: corev1.ResourceList{
				"nvidia.com/gpu": resource.MustParse("1"),
			},
		}, true)
		assert.Equal(t, resource.MustParse("10m"), res.Requests[corev1.ResourceCPU])
		assert.Equal(t, resource.MustParse("32Mi"), res.Requests[corev1.ResourceMemory])
		assert.Empty(t, res.Limits)
	})
}
