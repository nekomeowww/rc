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

package resourceclaim_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/nekomeowww/rc/pkg/k8s/resourceclaim"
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
		spec := resourceclaim.GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request: resourceclaim.GPURequest{
				DeviceClassName: testDeviceClass,
				Count:           1,
				Memory:          &mem,
				Cores:           25,
			},
			Labels: map[string]string{
				"app": "ws-gpu",
			},
		}

		tmpl1, err := resourceclaim.BuildGPUTemplate(spec)
		require.NoError(t, err)

		tmpl2, err := resourceclaim.BuildGPUTemplate(spec)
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

	t.Run("truncates overly long owner names to 253 DNS subdomain limit", func(t *testing.T) {
		t.Parallel()

		longOwner := strings.Repeat("a", 250)
		tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: longOwner,
			OwnerRef:  ownerRef,
			Request: resourceclaim.GPURequest{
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

		a, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request:   resourceclaim.GPURequest{DeviceClassName: testDeviceClass, Count: 1, Memory: &memA},
		})
		require.NoError(t, err)

		b, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			Namespace: testNamespace,
			OwnerName: testOwnerName,
			OwnerRef:  ownerRef,
			Request:   resourceclaim.GPURequest{DeviceClassName: testDeviceClass, Count: 1, Memory: &memB},
		})
		require.NoError(t, err)

		assert.NotEqual(t, a.Name, b.Name)
	})

	t.Run("rejects missing ownerName, deviceClassName, or non-positive count", func(t *testing.T) {
		t.Parallel()

		_, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			Request: resourceclaim.GPURequest{DeviceClassName: testDeviceClass, Count: 1},
		})
		require.Error(t, err)

		_, err = resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			OwnerName: testOwnerName,
			Request:   resourceclaim.GPURequest{Count: 1},
		})
		require.Error(t, err)

		_, err = resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			OwnerName: testOwnerName,
			Request:   resourceclaim.GPURequest{DeviceClassName: testDeviceClass, Count: 0},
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

		merged, err := resourceclaim.MergeForPod(synth, []corev1.PodResourceClaim{
			{
				Name:              "extra-nic",
				ResourceClaimName: ptr.To("nic-claim-0"),
			},
		})
		require.NoError(t, err)
		require.Len(t, merged, 2)

		containerClaims := resourceclaim.ForContainers(merged)
		assert.Equal(t, []corev1.ResourceClaim{
			{Name: testSynthClaim},
			{Name: "extra-nic"},
		}, containerClaims)
	})

	t.Run("rejects collision with synthesized claim name", func(t *testing.T) {
		t.Parallel()

		_, err := resourceclaim.MergeForPod(synth, []corev1.PodResourceClaim{
			{
				Name:              testSynthClaim,
				ResourceClaimName: ptr.To("other"),
			},
		})
		require.ErrorContains(t, err, "conflicts with synthesized claim")
	})

	t.Run("rejects duplicate user claim names", func(t *testing.T) {
		t.Parallel()

		_, err := resourceclaim.MergeForPod(nil, []corev1.PodResourceClaim{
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

	resourceclaim.AttachToContainer(container, []corev1.ResourceClaim{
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

	h1, err := resourceclaim.HashForPod([]corev1.PodResourceClaim{
		{Name: "a", ResourceClaimName: ptr.To("ca")},
		{Name: "b", ResourceClaimName: ptr.To("cb")},
	})
	require.NoError(t, err)

	h2, err := resourceclaim.HashForPod([]corev1.PodResourceClaim{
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
		err := (resourceclaim.GPURequest{
			DeviceClassName: testDeviceClass,
			Count:           1,
			Memory:          &negMem,
		}).Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "memory")

		err = (resourceclaim.GPURequest{
			DeviceClassName: testDeviceClass,
			Count:           1,
			Cores:           -10,
		}).Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cores")
	})

	t.Run("trims whitespace in MergeForPod and detects trimmed collision", func(t *testing.T) {
		t.Parallel()

		synth := &corev1.PodResourceClaim{Name: "  rc-gpu  ", ResourceClaimTemplateName: ptr.To("t1")}
		_, err := resourceclaim.MergeForPod(synth, []corev1.PodResourceClaim{
			{Name: "rc-gpu", ResourceClaimName: ptr.To("c1")},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicts with synthesized claim")

		merged, err := resourceclaim.MergeForPod(synth, []corev1.PodResourceClaim{
			{Name: "  extra  ", ResourceClaimName: ptr.To("c1")},
		})
		require.NoError(t, err)
		require.Len(t, merged, 2)
		assert.Equal(t, "rc-gpu", merged[0].Name)
		assert.Equal(t, "extra", merged[1].Name)
	})

	t.Run("omits empty OwnerRef and avoids leading hyphen in template name", func(t *testing.T) {
		t.Parallel()

		tmpl, err := resourceclaim.BuildGPUTemplate(resourceclaim.GPUTemplateSpec{
			Namespace: "default",
			OwnerName: "---",
			Request: resourceclaim.GPURequest{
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

		resourceclaim.AttachToContainer(nil, []corev1.ResourceClaim{{Name: "a"}})

		c := &corev1.Container{}
		resourceclaim.AttachToContainer(c, []corev1.ResourceClaim{{Name: "  "}, {Name: "a"}})
		require.Len(t, c.Resources.Claims, 1)
		assert.Equal(t, "a", c.Resources.Claims[0].Name)
	})
}

func BenchmarkBuildGPUTemplate(b *testing.B) {
	mem := resource.MustParse("2Gi")
	spec := resourceclaim.GPUTemplateSpec{
		Namespace: "default",
		OwnerName: "ws-bench",
		Request: resourceclaim.GPURequest{
			DeviceClassName: testDeviceClass,
			Count:           1,
			Memory:          &mem,
			Cores:           50,
		},
	}

	for b.Loop() {
		_, _ = resourceclaim.BuildGPUTemplate(spec)
	}
}

func BenchmarkHashForPod(b *testing.B) {
	claims := []corev1.PodResourceClaim{
		{Name: "rc-gpu", ResourceClaimTemplateName: ptr.To("ws-gpu-12345678")},
		{Name: "extra", ResourceClaimName: ptr.To("preallocated")},
	}

	for b.Loop() {
		_, _ = resourceclaim.HashForPod(claims)
	}
}
