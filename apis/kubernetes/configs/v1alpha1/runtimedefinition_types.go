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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// RuntimeDefinitionMatch selects which Workspaces and WorkspaceWarmPools a
// RuntimeDefinition applies to. All specified fields are combined with AND
// semantics; empty fields match all workloads.
type RuntimeDefinitionMatch struct {
	// runtimeClasses matches effective RuntimeClass names using path.Match
	// glob patterns (for example "sysbox-*", "kata-*", or "" for the default
	// container runtime).
	// +optional
	RuntimeClasses []string `json:"runtimeClasses,omitempty"`

	// namespaces matches workload namespaces using path.Match glob patterns.
	// +optional
	Namespaces []string `json:"namespaces,omitempty"`

	// labels requires all listed label key/value pairs to match the workload.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// annotations requires all listed annotation key/value pairs to match the
	// workload.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`

	// when is an optional CEL boolean expression evaluated against the workload
	// context (name, uid, runtimeClass, labels, annotations, env, hasGPU,
	// hasResourceClaims, workspace — including workspace.namespace).
	// +optional
	When string `json:"when,omitempty"`
}

// RuntimeDefinitionSpec defines the desired state of RuntimeDefinition.
type RuntimeDefinitionSpec struct {
	// priority controls evaluation order when multiple RuntimeDefinitions match
	// a workload. Lower values are applied first so higher-priority definitions
	// can override earlier ones; ties are broken lexicographically by
	// metadata.name.
	// +optional
	Priority int32 `json:"priority,omitempty"`

	// match selects which Workspaces and WorkspaceWarmPools this
	// RuntimeDefinition overlays.
	// +optional
	Match RuntimeDefinitionMatch `json:"match,omitempty"`

	// pod describes Pod-level security and scheduling overlays using native
	// Kubernetes corev1 field names and types (hostUsers, nodeSelector,
	// affinity, tolerations).
	// +optional
	Pod *runtimedef.PodRequirements `json:"pod,omitempty"`

	// capabilities describes RuntimeClass capabilities using Protobuf
	// oneof-compatible unions and supported mode lists. Absent sub-fields
	// inherit from built-in defaults or earlier matching RuntimeDefinitions.
	// +optional
	Capabilities *runtimedef.Capabilities `json:"capabilities,omitempty"`
}

// ToDefinition converts the overlay portion of s into a runtimedef.Definition.
func (s *RuntimeDefinitionSpec) ToDefinition() runtimedef.Definition {
	if s == nil {
		return runtimedef.Definition{}
	}

	return runtimedef.Definition{
		Pod:          s.Pod.DeepCopy(),
		Capabilities: s.Capabilities.DeepCopy(),
	}
}

// RuntimeDefinitionStatus defines the observed state of RuntimeDefinition.
// TODO: populate Accepted/Ready status conditions from a dedicated
// RuntimeDefinition validation reconciler once admission/status reporting is
// wired; deferred so policy consumption lands independently of status writing.
type RuntimeDefinitionStatus struct {
	// conditions represent the current state of the RuntimeDefinition resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=rdef;runtimedef
// +kubebuilder:printcolumn:name="Priority",type=integer,JSONPath=".spec.priority"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// RuntimeDefinition declares cluster-wide RuntimeClass capabilities and Pod
// scheduling overlays watched by rc controllers.
type RuntimeDefinition struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the matching rules, Pod overlays, and runtime capabilities.
	// +required
	Spec RuntimeDefinitionSpec `json:"spec"`

	// status defines the observed state of RuntimeDefinition.
	// +optional
	Status RuntimeDefinitionStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// RuntimeDefinitionList contains a list of RuntimeDefinition.
type RuntimeDefinitionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []RuntimeDefinition `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &RuntimeDefinition{}, &RuntimeDefinitionList{})
		return nil
	})
}
