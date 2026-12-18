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

package resourceclaim

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

const (
	testDeviceClass = "gpu.example.com"
	testSynthClaim  = "workload-gpu"
	testOwnerName   = "ws-gpu"
	testNamespace   = "dev"
)

func TestBuildGPUTemplate(t *testing.T) {
	t.Parallel()

	ownerRef := metav1.OwnerReference{
		APIVersion: "example.com/v1alpha1",
		Kind:       "Workload",
		Name:       testOwnerName,
		UID:        "uid-1",
		Controller: ptr.To(true),
	}

	t.Run("builds deterministic template with memory and cores capacity", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		spec := GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request: GPURequest{
				DeviceClassName: testDeviceClass,
				Count:           1,
				Memory:          &mem,
				Cores:           ptr.To(int64(25)),
			},
			Labels: map[string]string{
				"app": "ws-gpu",
			},
		}

		tmpl1, err := BuildGPUTemplate(spec)
		require.NoError(t, err)

		tmpl2, err := BuildGPUTemplate(spec)
		require.NoError(t, err)

		assert.Equal(t, tmpl1.Name, tmpl2.Name)
		assert.Contains(t, tmpl1.Name, "ws-gpu-gpu-")
		assert.Equal(t, testNamespace, tmpl1.Namespace)
		assert.Equal(t, []metav1.OwnerReference{ownerRef}, tmpl1.OwnerReferences)

		req := tmpl1.Spec.Spec.Devices.Requests[0].Exactly
		require.NotNil(t, req)
		assert.Equal(t, testDeviceClass, req.DeviceClassName)
		assert.Equal(t, int64(1), req.Count)
		require.NotNil(t, req.Capacity)
		assert.True(t, req.Capacity.Requests["memory"].Equal(resource.MustParse("2048Mi")))
		assert.True(t, req.Capacity.Requests["cores"].Equal(resource.MustParse("25")))
	})

	t.Run("emits cores 0 when explicitly set and omits cores when nil", func(t *testing.T) {
		t.Parallel()

		withZero, err := BuildGPUTemplate(GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request: GPURequest{
				DeviceClassName: testDeviceClass,
				Count:           1,
				Cores:           ptr.To(int64(0)),
			},
		})
		require.NoError(t, err)

		zeroReq := withZero.Spec.Spec.Devices.Requests[0].Exactly
		require.NotNil(t, zeroReq)
		require.NotNil(t, zeroReq.Capacity)
		coresQty, exists := zeroReq.Capacity.Requests["cores"]
		require.True(t, exists, "explicit cores=0 must emit cores capacity request")
		assert.True(t, coresQty.Equal(resource.MustParse("0")))

		withNil, err := BuildGPUTemplate(GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request: GPURequest{
				DeviceClassName: testDeviceClass,
				Count:           1,
			},
		})
		require.NoError(t, err)

		nilReq := withNil.Spec.Spec.Devices.Requests[0].Exactly
		require.NotNil(t, nilReq)
		assert.Nil(t, nilReq.Capacity, "nil cores and nil memory must omit capacity")
		assert.NotEqual(t, withZero.Name, withNil.Name, "template hash must distinguish cores=0 from omitted cores")
	})

	t.Run("truncates overly long owner names to 253 DNS subdomain limit", func(t *testing.T) {
		t.Parallel()

		longOwner := strings.Repeat("a", 250)
		tmpl, err := BuildGPUTemplate(GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: longOwner,
			OwnerRef:  ownerRef,
			Request: GPURequest{
				DeviceClassName: testDeviceClass,
				Count:           1,
			},
		})
		require.NoError(t, err)
		assert.LessOrEqual(t, len(tmpl.Name), 253)
	})

	t.Run("changes hash when requested capacity changes", func(t *testing.T) {
		t.Parallel()

		memA := resource.MustParse("2048Mi")
		memB := resource.MustParse("4096Mi")

		a, err := BuildGPUTemplate(GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request:   GPURequest{DeviceClassName: testDeviceClass, Count: 1, Memory: &memA},
		})
		require.NoError(t, err)

		b, err := BuildGPUTemplate(GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request:   GPURequest{DeviceClassName: testDeviceClass, Count: 1, Memory: &memB},
		})
		require.NoError(t, err)

		assert.NotEqual(t, a.Name, b.Name)
	})

	t.Run("rejects missing ownerName, deviceClassName, or non-positive count", func(t *testing.T) {
		t.Parallel()

		_, err := BuildGPUTemplate(GPUTemplateSpec{
			Request: GPURequest{DeviceClassName: testDeviceClass, Count: 1},
		})
		require.Error(t, err)

		_, err = BuildGPUTemplate(GPUTemplateSpec{
			OwnerName: testOwnerName,
			Request:   GPURequest{Count: 1},
		})
		require.Error(t, err)

		_, err = BuildGPUTemplate(GPUTemplateSpec{
			OwnerName: testOwnerName,
			Request:   GPURequest{DeviceClassName: testDeviceClass, Count: 0},
		})
		require.Error(t, err)
	})
}

func TestMergeForPod(t *testing.T) {
	t.Parallel()

	synth := &corev1.PodResourceClaim{
		Name:                      testSynthClaim,
		ResourceClaimTemplateName: ptr.To("ws-gpu-gpu-12345678"),
	}

	t.Run("merges synthesized and user claims and builds container claims", func(t *testing.T) {
		t.Parallel()

		merged, err := MergeForPod(synth, []corev1.PodResourceClaim{
			{
				Name:              "extra-nic",
				ResourceClaimName: ptr.To("nic-claim-0"),
			},
		})
		require.NoError(t, err)
		require.Len(t, merged, 2)

		containerClaims := ForContainers(merged)
		assert.Equal(t, []corev1.ResourceClaim{
			{Name: testSynthClaim},
			{Name: "extra-nic"},
		}, containerClaims)
	})

	t.Run("rejects collision with synthesized claim name", func(t *testing.T) {
		t.Parallel()

		_, err := MergeForPod(synth, []corev1.PodResourceClaim{
			{
				Name:              testSynthClaim,
				ResourceClaimName: ptr.To("other"),
			},
		})
		require.ErrorContains(t, err, "conflicts with synthesized claim")
	})

	t.Run("rejects duplicate user claim names", func(t *testing.T) {
		t.Parallel()

		_, err := MergeForPod(nil, []corev1.PodResourceClaim{
			{Name: "nic", ResourceClaimName: ptr.To("a")},
			{Name: "nic", ResourceClaimName: ptr.To("b")},
		})
		require.ErrorContains(t, err, "duplicate")
	})
}

func TestAttachToContainer(t *testing.T) {
	t.Parallel()

	const (
		existingClaim = "existing-claim"
		newClaim      = "new-claim"
	)

	container := &corev1.Container{
		Name: "runtime",
		Resources: corev1.ResourceRequirements{
			Claims: []corev1.ResourceClaim{
				{Name: existingClaim},
			},
		},
	}

	AttachToContainer(container, []corev1.ResourceClaim{
		{Name: existingClaim},
		{Name: newClaim},
	})

	assert.Equal(t, []corev1.ResourceClaim{
		{Name: existingClaim},
		{Name: newClaim},
	}, container.Resources.Claims)
}

func TestHashForPod(t *testing.T) {
	t.Parallel()

	h1, err := HashForPod([]corev1.PodResourceClaim{
		{Name: "a", ResourceClaimName: ptr.To("ca")},
		{Name: "b", ResourceClaimName: ptr.To("cb")},
	})
	require.NoError(t, err)

	h2, err := HashForPod([]corev1.PodResourceClaim{
		{Name: "b", ResourceClaimName: ptr.To("cb")},
		{Name: "a", ResourceClaimName: ptr.To("ca")},
	})
	require.NoError(t, err)

	assert.NotEmpty(t, h1)
	assert.Equal(t, h1, h2)
}

func TestEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("rejects negative GPU memory and cores", func(t *testing.T) {
		t.Parallel()

		negMem := resource.MustParse("-1Gi")
		err := (GPURequest{
			DeviceClassName: testDeviceClass,
			Count:           1,
			Memory:          &negMem,
		}).Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "memory")

		err = (GPURequest{
			DeviceClassName: testDeviceClass,
			Count:           1,
			Cores:           ptr.To(int64(-10)),
		}).Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cores")
	})

	t.Run("trims whitespace in MergeForPod and detects trimmed collision", func(t *testing.T) {
		t.Parallel()

		synth := &corev1.PodResourceClaim{Name: "  rc-gpu  ", ResourceClaimTemplateName: ptr.To("t1")}
		_, err := MergeForPod(synth, []corev1.PodResourceClaim{
			{Name: "rc-gpu", ResourceClaimName: ptr.To("c1")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicts with synthesized claim")

		merged, err := MergeForPod(synth, []corev1.PodResourceClaim{
			{Name: "  extra  ", ResourceClaimName: ptr.To("c1")},
		})
		require.NoError(t, err)
		require.Len(t, merged, 2)
		assert.Equal(t, "rc-gpu", merged[0].Name)
		assert.Equal(t, "extra", merged[1].Name)
	})

	t.Run("omits empty OwnerRef and avoids leading hyphen in template name", func(t *testing.T) {
		t.Parallel()

		tmpl, err := BuildGPUTemplate(GPUTemplateSpec{
			Namespace: "default",
			OwnerName: "---",
			Request: GPURequest{
				DeviceClassName: testDeviceClass,
				Count:           1,
			},
		})
		require.NoError(t, err)
		assert.Empty(t, tmpl.OwnerReferences)
		assert.True(t, strings.HasPrefix(tmpl.Name, "gpu-"))
	})

	t.Run("AttachToContainer ignores nil container and empty claim names", func(t *testing.T) {
		t.Parallel()

		AttachToContainer(nil, []corev1.ResourceClaim{{Name: "a"}})

		c := &corev1.Container{}
		AttachToContainer(c, []corev1.ResourceClaim{{Name: "  "}, {Name: "a"}})
		require.Len(t, c.Resources.Claims, 1)
		assert.Equal(t, "a", c.Resources.Claims[0].Name)
	})
}

func BenchmarkBuildGPUTemplate(b *testing.B) {
	mem := resource.MustParse("2Gi")
	spec := GPUTemplateSpec{
		Namespace: "default",
		OwnerName: "ws-bench",
		Request: GPURequest{
			DeviceClassName: testDeviceClass,
			Count:           1,
			Memory:          &mem,
			Cores:           ptr.To(int64(50)),
		},
	}

	for b.Loop() {
		_, _ = BuildGPUTemplate(spec)
	}
}

func BenchmarkHashForPod(b *testing.B) {
	claims := []corev1.PodResourceClaim{
		{Name: "rc-gpu", ResourceClaimTemplateName: ptr.To("ws-gpu-12345678")},
		{Name: "extra", ResourceClaimName: ptr.To("preallocated")},
	}

	for b.Loop() {
		_, _ = HashForPod(claims)
	}
}

func TestPlanForPod(t *testing.T) {
	t.Parallel()

	t.Run("merges extended resources and DRA claims and applies to Pod containers", func(t *testing.T) {
		t.Parallel()

		base := corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
		}
		plan, err := PlanForPod(PodPlanInput{
			BaseResources: base,
			ExtendedResources: corev1.ResourceList{
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
			},
			SynthesizedClaim: &corev1.PodResourceClaim{
				Name:                      testSynthClaim,
				ResourceClaimTemplateName: ptr.To("ws-gpu-12345678"),
			},
			UserClaims: []corev1.PodResourceClaim{
				{Name: "custom-nic", ResourceClaimName: ptr.To("nic-0")},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, resource.MustParse("1"), plan.Resources.Requests[corev1.ResourceName("nvidia.com/gpu")])
		assert.Equal(t, resource.MustParse("1"), plan.Resources.Limits[corev1.ResourceName("nvidia.com/gpu")])
		assert.NotContains(t, base.Requests, corev1.ResourceName("nvidia.com/gpu"), "must not mutate BaseResources")
		require.Len(t, plan.PodClaims, 2)
		require.Len(t, plan.ContainerClaims, 2)
		assert.NotEmpty(t, plan.ClaimsHash)

		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				Containers:     []corev1.Container{{Name: "runtime"}, {Name: "sidecar"}},
				InitContainers: []corev1.Container{{Name: "docker"}},
			},
		}
		plan.ApplyToPod(pod, "runtime", "docker")
		assert.Equal(t, plan.PodClaims, pod.Spec.ResourceClaims)
		assert.Equal(t, plan.ContainerClaims, pod.Spec.Containers[0].Resources.Claims)
		assert.Empty(t, pod.Spec.Containers[1].Resources.Claims)
		assert.Equal(t, plan.ContainerClaims, pod.Spec.InitContainers[0].Resources.Claims)

		// Re-applying with no container filter attaches to remaining containers idempotently.
		plan.ApplyToPod(pod)
		assert.Equal(t, plan.ContainerClaims, pod.Spec.Containers[0].Resources.Claims)
		assert.Equal(t, plan.ContainerClaims, pod.Spec.Containers[1].Resources.Claims)
		assert.Equal(t, plan.ContainerClaims, pod.Spec.InitContainers[0].Resources.Claims)

		// Nil pod and empty plan are safe no-ops.
		plan.ApplyToPod(nil)
		PodPlan{}.ApplyToPod(pod)
	})

	t.Run("handles empty input, nil base maps, and duplicate claim errors", func(t *testing.T) {
		t.Parallel()

		emptyPlan, err := PlanForPod(PodPlanInput{})
		require.NoError(t, err)
		assert.Empty(t, emptyPlan.PodClaims)
		assert.Empty(t, emptyPlan.ContainerClaims)
		assert.Empty(t, emptyPlan.ClaimsHash)

		nilBasePlan, err := PlanForPod(PodPlanInput{
			ExtendedResources: corev1.ResourceList{
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("2"),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, resource.MustParse("2"), nilBasePlan.Resources.Requests[corev1.ResourceName("nvidia.com/gpu")])
		assert.Equal(t, resource.MustParse("2"), nilBasePlan.Resources.Limits[corev1.ResourceName("nvidia.com/gpu")])

		_, err = PlanForPod(PodPlanInput{
			SynthesizedClaim: &corev1.PodResourceClaim{Name: testSynthClaim},
			UserClaims:       []corev1.PodResourceClaim{{Name: testSynthClaim}},
		})
		require.ErrorContains(t, err, "conflicts with synthesized claim")
	})
}
