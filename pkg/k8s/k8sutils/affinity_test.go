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

package k8sutils_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
)

func TestPinAffinityToNode(t *testing.T) {
	t.Parallel()

	expectedReq := func(node string) corev1.NodeSelectorRequirement {
		return corev1.NodeSelectorRequirement{
			Key:      corev1.LabelHostname,
			Operator: corev1.NodeSelectorOpIn,
			Values: []string{
				node,
			},
		}
	}

	t.Run("creates required hostname NodeAffinity when input is nil", func(t *testing.T) {
		t.Parallel()

		got := k8sutils.PinAffinityToNode(nil, "node-a")
		require.NotNil(t, got)
		require.NotNil(t, got.NodeAffinity)
		require.NotNil(t, got.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution)
		assert.Equal(
			t,
			[]corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						expectedReq("node-a"),
					},
				},
			},
			got.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms,
		)
	})

	t.Run("intersects every existing NodeSelectorTerm without mutating input or dropping other affinity rules", func(t *testing.T) {
		t.Parallel()

		in := &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{
					{
						Weight: 50,
						PodAffinityTerm: corev1.PodAffinityTerm{
							TopologyKey: corev1.LabelHostname,
						},
					},
				},
			},
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "pool",
									Operator: corev1.NodeSelectorOpIn,
									Values: []string{
										"gpu",
									},
								},
							},
						},
						{
							MatchFields: []corev1.NodeSelectorRequirement{
								{
									Key:      "metadata.name",
									Operator: corev1.NodeSelectorOpIn,
									Values: []string{
										"node-b",
									},
								},
							},
						},
					},
				},
			},
		}
		snapshot := in.DeepCopy()

		got := k8sutils.PinAffinityToNode(in, "node-b")
		assert.Equal(t, snapshot, in, "input affinity must not be mutated")
		assert.Equal(t, snapshot.PodAntiAffinity, got.PodAntiAffinity)

		terms := got.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		require.Len(t, terms, 2)
		assert.Len(t, terms[0].MatchExpressions, 2)
		assert.Contains(t, terms[0].MatchExpressions, expectedReq("node-b"))
		assert.Equal(t, snapshot.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[1].MatchFields, terms[1].MatchFields)
		assert.Equal(t, []corev1.NodeSelectorRequirement{expectedReq("node-b")}, terms[1].MatchExpressions)
	})

	t.Run("deduplicates identical hostname requirements across repeated calls", func(t *testing.T) {
		t.Parallel()

		once := k8sutils.PinAffinityToNode(nil, "node-c")
		twice := k8sutils.PinAffinityToNode(once, "node-c")

		assert.Equal(t, once, twice)
		require.Len(t, twice.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms, 1)
		assert.Len(t, twice.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchExpressions, 1)
	})

	t.Run("returns unchanged deep copy when nodeName is empty", func(t *testing.T) {
		t.Parallel()

		assert.Nil(t, k8sutils.PinAffinityToNode(nil, ""))

		in := &corev1.Affinity{
			NodeAffinity: &corev1.NodeAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{
					{
						Weight: 10,
					},
				},
			},
		}
		got := k8sutils.PinAffinityToNode(in, "")
		assert.Equal(t, in, got)
		assert.NotSame(t, in, got)
	})
}
