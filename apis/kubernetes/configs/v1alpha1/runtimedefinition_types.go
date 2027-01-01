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
	// context (name, uid, os, runtimeClass, labels, annotations, env, hasGPU,
	// hasResourceClaims, workspace — including workspace.namespace).
	// +optional
	When string `json:"when,omitempty"`
}

// RuntimeDefinitionUpdatePolicy decides what a change to the applied
// RuntimeDefinition, or to a Feature Gate its plan used, does to a workload
// that already has a Pod.
// +kubebuilder:validation:Enum=ReplaceWhenIdle;Pin
type RuntimeDefinitionUpdatePolicy string

const (
	// RuntimeDefinitionUpdatePolicyReplaceWhenIdle marks the workload Outdated
	// and replaces its Pod when it has no active processes.
	RuntimeDefinitionUpdatePolicyReplaceWhenIdle RuntimeDefinitionUpdatePolicy = "ReplaceWhenIdle"
	// RuntimeDefinitionUpdatePolicyPin marks the workload Outdated and keeps
	// its Pod. The change applies the next time a Pod is created for another
	// reason.
	RuntimeDefinitionUpdatePolicyPin RuntimeDefinitionUpdatePolicy = "Pin"
)

const (
	// RuntimeDefinitionConditionAccepted reports whether a RuntimeDefinition
	// is valid and therefore a candidate for the workloads it selects. Only
	// Accepted=True at the current generation makes a definition a candidate.
	RuntimeDefinitionConditionAccepted = "Accepted"
	// RuntimeDefinitionConditionReady is derived from Accepted.
	RuntimeDefinitionConditionReady = "Ready"
)

const (
	// RuntimeDefinitionReasonAccepted is the reason of Accepted=True.
	RuntimeDefinitionReasonAccepted = "Accepted"
	// RuntimeDefinitionReasonInvalid is the reason of Accepted=False. The
	// message lists every invalid field, for example a match.when expression
	// that does not compile against the manager's CEL environment.
	RuntimeDefinitionReasonInvalid = "Invalid"
)

// RuntimeDefinitionSpec defines the desired state of RuntimeDefinition.
type RuntimeDefinitionSpec struct {
	// priority chooses between the RuntimeDefinitions that select a workload.
	// Exactly one applies: the one with the highest priority. Two or more
	// definitions at the highest priority fail resolution for that workload.
	// +optional
	Priority int32 `json:"priority,omitempty"`

	// updatePolicy decides what a change to this definition does to a workload
	// that already has a Pod. ReplaceWhenIdle replaces the Pod when the
	// workload has no active processes; Pin keeps the Pod until it is
	// recreated for another reason.
	// +kubebuilder:default=ReplaceWhenIdle
	// +optional
	UpdatePolicy RuntimeDefinitionUpdatePolicy `json:"updatePolicy,omitempty"`

	// match selects which Workspaces and WorkspaceWarmPools this
	// RuntimeDefinition is a candidate for.
	// +optional
	Match RuntimeDefinitionMatch `json:"match,omitempty"`

	// pod describes Pod-level security and scheduling requirements using
	// native Kubernetes corev1 field names and types (hostUsers, nodeSelector,
	// affinity, tolerations). They combine with the workload's own settings by
	// one rule per field: nodeSelector keys join and the same key with
	// different values is a conflict; tolerations join without duplicates;
	// affinity and hostUsers belong to whichever side sets them, and setting
	// them on both sides is a conflict.
	// +optional
	Pod *runtimedef.PodRequirements `json:"pod,omitempty"`

	// capabilities describes RuntimeClass capabilities using Protobuf
	// oneof-compatible unions and supported mode lists. Absent sub-fields
	// come only from the built-in preset of the runtime build.
	// +optional
	Capabilities *runtimedef.Capabilities `json:"capabilities,omitempty"`
}

// ToDefinition converts the Pod requirements and capabilities of s into a runtimedef.Definition.
func (s *RuntimeDefinitionSpec) ToDefinition() runtimedef.Definition {
	if s == nil {
		return runtimedef.Definition{}
	}

	return runtimedef.Definition{
		Pod:          s.Pod.DeepCopy(),
		Capabilities: s.Capabilities.DeepCopy(),
	}
}

// EffectiveUpdatePolicy returns spec.updatePolicy, or ReplaceWhenIdle when it
// is empty.
func (s *RuntimeDefinitionSpec) EffectiveUpdatePolicy() RuntimeDefinitionUpdatePolicy {
	if s == nil || s.UpdatePolicy == "" {
		return RuntimeDefinitionUpdatePolicyReplaceWhenIdle
	}

	return s.UpdatePolicy
}

// RuntimeDefinitionStatus defines the observed state of RuntimeDefinition.
type RuntimeDefinitionStatus struct {
	// conditions represent the current state of the RuntimeDefinition
	// resource. The RuntimeDefinition controller sets Accepted. Accepted=True
	// at the current generation means the definition is valid and is a
	// candidate for the workloads it selects. Ready is derived from Accepted.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=rdef;runtimedef
// +kubebuilder:printcolumn:name="Priority",type=integer,JSONPath=".spec.priority"
// +kubebuilder:printcolumn:name="Update Policy",type=string,JSONPath=".spec.updatePolicy"
// +kubebuilder:printcolumn:name="Accepted",type=string,JSONPath=".status.conditions[?(@.type=='Accepted')].status"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// RuntimeDefinition declares cluster-wide RuntimeClass capabilities and Pod
// requirements. It selects Workspaces, WorkspaceWarmPools, and Devices by
// RuntimeClass, namespace, labels, annotations, or a CEL expression. Exactly one
// RuntimeDefinition, the selecting one with the highest priority, applies to a
// workload, on top of the built-in preset of its RuntimeClass.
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
