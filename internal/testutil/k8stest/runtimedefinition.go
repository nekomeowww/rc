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

package k8stest

import (
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
)

// AcceptRuntimeDefinition sets Accepted=True at def's current generation, as
// the RuntimeDefinition controller does for a valid definition, so the
// resolver treats def as a candidate. It returns def.
func AcceptRuntimeDefinition(def *configsv1alpha1.RuntimeDefinition) *configsv1alpha1.RuntimeDefinition {
	meta.SetStatusCondition(&def.Status.Conditions, metav1.Condition{
		Type:               configsv1alpha1.RuntimeDefinitionConditionAccepted,
		Status:             metav1.ConditionTrue,
		Reason:             configsv1alpha1.RuntimeDefinitionReasonAccepted,
		Message:            "RuntimeDefinition is valid",
		ObservedGeneration: def.Generation,
	})

	return def
}

// RejectRuntimeDefinition sets Accepted=False at def's current generation
// with message, as the RuntimeDefinition controller does for an invalid
// definition. It returns def.
func RejectRuntimeDefinition(def *configsv1alpha1.RuntimeDefinition, message string) *configsv1alpha1.RuntimeDefinition {
	meta.SetStatusCondition(&def.Status.Conditions, metav1.Condition{
		Type:               configsv1alpha1.RuntimeDefinitionConditionAccepted,
		Status:             metav1.ConditionFalse,
		Reason:             configsv1alpha1.RuntimeDefinitionReasonInvalid,
		Message:            message,
		ObservedGeneration: def.Generation,
	})

	return def
}

// AcceptRuntimeDefinitions returns copies of defs that are each accepted at
// their current generation, as AcceptRuntimeDefinition does.
func AcceptRuntimeDefinitions(defs ...configsv1alpha1.RuntimeDefinition) []configsv1alpha1.RuntimeDefinition {
	out := make([]configsv1alpha1.RuntimeDefinition, 0, len(defs))
	for i := range defs {
		out = append(out, *AcceptRuntimeDefinition(defs[i].DeepCopy()))
	}

	return out
}
