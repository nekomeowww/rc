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

package k8sutils

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
)

// PinAffinityToNode returns a deep copy of affinity intersected with a required
// kubernetes.io/hostname match for nodeName without mutating the input.
// When nodeName is empty, it returns a deep copy of affinity unchanged.
func PinAffinityToNode(affinity *corev1.Affinity, nodeName string) *corev1.Affinity {
	if nodeName == "" {
		if affinity == nil {
			return nil
		}

		return affinity.DeepCopy()
	}

	var out *corev1.Affinity
	if affinity != nil {
		out = affinity.DeepCopy()
	} else {
		out = new(corev1.Affinity)
	}

	if out.NodeAffinity == nil {
		out.NodeAffinity = new(corev1.NodeAffinity)
	}

	requirement := corev1.NodeSelectorRequirement{
		Key:      corev1.LabelHostname,
		Operator: corev1.NodeSelectorOpIn,
		Values: []string{
			nodeName,
		},
	}

	required := out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	if required == nil || len(required.NodeSelectorTerms) == 0 {
		out.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{
				{
					MatchExpressions: []corev1.NodeSelectorRequirement{
						requirement,
					},
				},
			},
		}

		return out
	}

	// NodeSelectorTerms are OR-ed by kube-scheduler, so intersecting with an
	// additional requirement appends it to every term.
	for i := range required.NodeSelectorTerms {
		term := &required.NodeSelectorTerms[i]
		alreadyPinned := slices.ContainsFunc(term.MatchExpressions, func(expr corev1.NodeSelectorRequirement) bool {
			return expr.Key == requirement.Key &&
				expr.Operator == requirement.Operator &&
				slices.Equal(expr.Values, requirement.Values)
		})
		if !alreadyPinned {
			term.MatchExpressions = append(term.MatchExpressions, requirement)
		}
	}

	return out
}
