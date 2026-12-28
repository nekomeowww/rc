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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// WorkspaceWarmPoolSpec defines a pool of pre-warmed Linux Workspace runtime
// Pods and Home PVCs ready for sub-second adoption by new Workspaces.
type WorkspaceWarmPoolSpec struct {
	// replicas is the target number of available pre-warmed runtime Pods kept
	// ready in the pool.
	// +kubebuilder:validation:Minimum=0
	Replicas int32 `json:"replicas"`

	// image is the Linux Workspace runtime image pre-warmed by the pool.
	// When omitted, the controller's default runner image is used.
	// +optional
	Image string `json:"image,omitempty"`

	// storage configures the Home PersistentVolumeClaim pre-provisioned for
	// each warm Pod.
	Storage PersistentStorageSpec `json:"storage"`

	// resources configures the default CPU and memory requests/limits for each
	// warm Pod. Claiming Workspaces with different CPU/memory within the same
	// QoS class resize the adopted Pod in place via pods/resize.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// docker enables an isolated per-Pod DinD sidecar in each warm Pod.
	// +optional
	Docker *WorkspaceDockerSpec `json:"docker,omitempty"`

	// runtimeClassName overrides the Kubernetes RuntimeClassName on warm Pods.
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`
}

// Condition types a WorkspaceWarmPool reports. Ready is derived from them: it
// copies the first one that is not True.
const (
	// WorkspaceWarmPoolConditionRuntimeResolved reports whether the pool's
	// runtime resolved through the RuntimeDefinition resolver.
	WorkspaceWarmPoolConditionRuntimeResolved = "RuntimeResolved"
	// WorkspaceWarmPoolConditionReplicasReady reports whether spec.replicas
	// available warm Pods are Ready.
	WorkspaceWarmPoolConditionReplicasReady = "ReplicasReady"
)

// WorkspaceWarmPoolStatus reports the live capacity of a WorkspaceWarmPool.
type WorkspaceWarmPoolStatus struct {
	// observedGeneration is the latest spec generation processed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// totalReplicas is the number of currently available (unclaimed) warm Pods.
	// +optional
	TotalReplicas int32 `json:"totalReplicas,omitempty"`

	// readyReplicas is the number of available warm Pods currently Ready.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// conditions represent the latest available observations of the pool's state.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=wwp
// +kubebuilder:printcolumn:name="Desired",type=integer,JSONPath=`.spec.replicas`
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=`.status.totalReplicas`
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyReplicas`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// WorkspaceWarmPool keeps pre-booted Linux Workspace runtime Pods and their
// home PVCs ready. A new Workspace that names the pool in spec.warmPoolRef
// claims one of them instead of starting cold.
type WorkspaceWarmPool struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired warm pool configuration.
	// +required
	Spec WorkspaceWarmPoolSpec `json:"spec"`

	// status defines the observed warm pool capacity.
	// +optional
	Status WorkspaceWarmPoolStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceWarmPoolList contains a list of WorkspaceWarmPool.
type WorkspaceWarmPoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`

	Items []WorkspaceWarmPool `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(scheme *runtime.Scheme) error {
		scheme.AddKnownTypes(SchemeGroupVersion, &WorkspaceWarmPool{}, &WorkspaceWarmPoolList{})
		return nil
	})
}
