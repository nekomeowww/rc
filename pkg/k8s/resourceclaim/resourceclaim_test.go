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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func TestBuildGPUTemplate(t *testing.T) {
	t.Parallel()

	ownerRef := metav1.OwnerReference{
		APIVersion: "workspaces.rc.ayaka.io/v1alpha1",
		Kind:       "Workspace",
		Name:       "dev-gpu",
		UID:        "uid-1",
	}

	t.Run("builds deterministic hash-suffixed template with memory and cores", func(t *testing.T) {
		t.Parallel()

		mem := resource.MustParse("2048Mi")
		tmpl1, err := BuildGPUTemplate("rc-dev", "dev-gpu", ownerRef, GPURequest{
			DeviceClassName: "hami-core-gpu.project-hami.io",
			Count:           1,
			Memory:          &mem,
			Cores:           25,
		}, map[string]string{"app": "rc"})
		require.NoError(t, err)
		assert.Equal(t, "rc-dev", tmpl1.Namespace)
		assert.Regexp(t, `^dev-gpu-gpu-[0-9a-f]{8}$`, tmpl1.Name)
		require.Len(t, tmpl1.OwnerReferences, 1)
		require.Len(t, tmpl1.Spec.Spec.Devices.Requests, 1)

		req := tmpl1.Spec.Spec.Devices.Requests[0].Exactly
		require.NotNil(t, req)
		assert.Equal(t, "hami-core-gpu.project-hami.io", req.DeviceClassName)
		assert.Equal(t, int64(1), req.Count)
		require.NotNil(t, req.Capacity)
		assert.True(t, mem.Equal(req.Capacity.Requests["memory"]))
		assert.True(t, resource.MustParse("25").Equal(req.Capacity.Requests["cores"]))

		// Changing memory produces a distinct immutable template name.
		mem4G := resource.MustParse("4096Mi")
		tmpl2, err := BuildGPUTemplate("rc-dev", "dev-gpu", ownerRef, GPURequest{
			DeviceClassName: "hami-core-gpu.project-hami.io",
			Count:           1,
			Memory:          &mem4G,
			Cores:           25,
		}, nil)
		require.NoError(t, err)
		assert.NotEqual(t, tmpl1.Name, tmpl2.Name)
	})

	t.Run("rejects empty deviceClassName or non-positive count", func(t *testing.T) {
		t.Parallel()

		_, err := BuildGPUTemplate("ns", "ws", ownerRef, GPURequest{Count: 1}, nil)
		require.Error(t, err)

		_, err = BuildGPUTemplate("ns", "ws", ownerRef, GPURequest{DeviceClassName: "gpu", Count: 0}, nil)
		require.Error(t, err)
	})
}

func TestMergePodClaimsAndHashing(t *testing.T) {
	t.Parallel()

	synth := &corev1.PodResourceClaim{
		Name:                      ReservedWorkspaceGPUClaimName,
		ResourceClaimTemplateName: ptr.To("ws-gpu-12345678"),
	}

	t.Run("merges synthesized and user claims", func(t *testing.T) {
		t.Parallel()

		merged, err := MergePodClaims(synth, []corev1.PodResourceClaim{
			{Name: "extra", ResourceClaimName: ptr.To("my-claim")},
		})
		require.NoError(t, err)
		require.Len(t, merged, 2)

		containerClaims := BuildContainerClaims(merged)
		assert.Equal(t, []corev1.ResourceClaim{
			{Name: ReservedWorkspaceGPUClaimName},
			{Name: "extra"},
		}, containerClaims)

		h1, err := ComputePodClaimsHash(merged)
		require.NoError(t, err)
		assert.NotEmpty(t, h1)

		// Order-independent hash.
		h2, err := ComputePodClaimsHash([]corev1.PodResourceClaim{merged[1], merged[0]})
		require.NoError(t, err)
		assert.Equal(t, h1, h2)
	})

	t.Run("rejects collision with reserved rc-gpu name", func(t *testing.T) {
		t.Parallel()

		_, err := MergePodClaims(synth, []corev1.PodResourceClaim{
			{Name: ReservedWorkspaceGPUClaimName, ResourceClaimName: ptr.To("custom")},
		})
		require.ErrorContains(t, err, "reserved")
	})

	t.Run("rejects duplicate user claim names", func(t *testing.T) {
		t.Parallel()

		_, err := MergePodClaims(nil, []corev1.PodResourceClaim{
			{Name: "dup", ResourceClaimName: ptr.To("a")},
			{Name: "dup", ResourceClaimName: ptr.To("b")},
		})
		require.ErrorContains(t, err, "duplicate")
	})
}

func TestListStaleTemplates(t *testing.T) {
	t.Parallel()

	owned := []resourcev1.ResourceClaimTemplate{
		{Name: "ws-gpu-aaaa1111"},
		{Name: "ws-gpu-bbbb2222"},
	}

	stale := ListStaleTemplates(owned, "ws-gpu-bbbb2222")
	require.Len(t, stale, 1)
	assert.Equal(t, "ws-gpu-aaaa1111", stale[0].Name)
}
