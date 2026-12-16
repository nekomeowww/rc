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

package podresize_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/nekomeowww/rc/pkg/k8s/podresize"
)

func TestComputeContainerQoS(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		resources corev1.ResourceRequirements
		want      corev1.PodQOSClass
	}{
		{
			name: "empty resources are BestEffort",
			want: corev1.PodQOSBestEffort,
		},
		{
			name: "matching cpu and memory requests and limits are Guaranteed",
			resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
			},
			want: corev1.PodQOSGuaranteed,
		},
		{
			name: "only cpu set is Burstable",
			resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("500m")},
			},
			want: corev1.PodQOSBurstable,
		},
		{
			name: "different request and limit is Burstable",
			resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			},
			want: corev1.PodQOSBurstable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, podresize.ComputeContainerQoS(tc.resources))
		})
	}
}

func TestApplyAndCompareInPlaceResources(t *testing.T) {
	t.Parallel()

	target := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:                    resource.MustParse("500m"),
			corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:                    resource.MustParse("1"),
			corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
		},
		Claims: []corev1.ResourceClaim{
			{Name: "rc-gpu"},
		},
	}
	desired := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("4Gi"),
		},
	}

	assert.False(t, podresize.InPlaceResourcesEqual(target, desired))

	podresize.ApplyInPlaceResources(&target, desired)

	assert.True(t, podresize.InPlaceResourcesEqual(target, desired))
	assert.Equal(t, resource.MustParse("1"), target.Limits[corev1.ResourceName("nvidia.com/gpu")])

	nonResizable := podresize.NonResizableResources(target)
	assert.Equal(t, resource.MustParse("1"), nonResizable.Limits[corev1.ResourceName("nvidia.com/gpu")])
	assert.NotContains(t, nonResizable.Limits, corev1.ResourceCPU)
	assert.Equal(t, []corev1.ResourceClaim{{Name: "rc-gpu"}}, nonResizable.Claims)

	resizableOnly := podresize.ResizableOnlyResources(target)
	assert.Empty(t, resizableOnly.Claims)
	assert.Equal(t, resource.MustParse("2"), resizableOnly.Limits[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("4Gi"), resizableOnly.Limits[corev1.ResourceMemory])
	assert.NotContains(t, resizableOnly.Limits, corev1.ResourceName("nvidia.com/gpu"))
}
