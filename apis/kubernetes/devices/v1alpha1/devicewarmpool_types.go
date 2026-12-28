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

	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// DeviceWarmPoolSpec defines a pool of pre-booted, paused Device Pods and
// writable state PVCs ready for sub-second adoption by new Devices.
type DeviceWarmPoolSpec struct {
	// DefinitionRef selects the DeviceDefinition pre-warmed by this pool.
	// +kubebuilder:validation:Required
	DefinitionRef DeviceDefinitionRef `json:"definitionRef"`

	// Replicas is the target number of available (unclaimed) pre-warmed Device Pods.
	// +kubebuilder:validation:Minimum=0
	Replicas int32 `json:"replicas"`

	// PauseWhenReady freezes each warm simulator at 0% CPU once booted to home screen
	// so claiming Devices can resume in under 300ms without cold booting.
	// +kubebuilder:default=true
	// +optional
	PauseWhenReady *bool `json:"pauseWhenReady,omitempty"`

	// Image optionally overrides the runtime container image from DeviceDefinition.
	// +optional
	Image string `json:"image,omitempty"`

	// RuntimeClassName optionally overrides the Kubernetes RuntimeClass for warm Pods,
	// evaluated against cluster-wide RuntimeDefinition policies.
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`

	// DriverOverride optionally overrides driver-specific tunables for warm Pods
	// using the same DriverConfig oneof branch as DeviceDefinition.spec.driver.
	// +optional
	DriverOverride *devicedef.DriverConfig `json:"driverOverride,omitempty"`

	// Resources optionally overrides CPU, memory, and extended resources for warm Pods.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// GPU optionally overrides GPU acceleration settings for warm Pods.
	// +optional
	GPU *DeviceGPU `json:"gpu,omitempty"`

	// Storage configures the writable state PVC pre-provisioned for each warm Pod.
	// +optional
	Storage *DeviceStorageSpec `json:"storage,omitempty"`

	// Pod describes Pod-level security and scheduling overlays (hostUsers,
	// nodeSelector, affinity, tolerations) applied on top of DeviceDefinition defaults.
	// +optional
	Pod *runtimedef.PodRequirements `json:"pod,omitempty"`

	// ServiceAccountName selects the ServiceAccount for warm Pods.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`

	// ImagePullSecrets lists Secrets used to pull runtime and ImageVolume assets.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
}

// Condition types a DeviceWarmPool reports. Ready is derived from them: it
// copies the first one that is not True.
const (
	// DeviceWarmPoolConditionDefinitionResolved reports whether the
	// referenced DeviceDefinition exists.
	DeviceWarmPoolConditionDefinitionResolved = "DefinitionResolved"
	// DeviceWarmPoolConditionRuntimeResolved reports whether the pool's
	// runtime resolved through the RuntimeDefinition resolver.
	DeviceWarmPoolConditionRuntimeResolved = "RuntimeResolved"
	// DeviceWarmPoolConditionReplicasReady reports whether spec.replicas
	// available warm Pods are Ready.
	DeviceWarmPoolConditionReplicasReady = "ReplicasReady"
)

// DeviceWarmPoolStatus reports the live capacity of a DeviceWarmPool.
type DeviceWarmPoolStatus struct {
	// ObservedGeneration is the latest spec generation processed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// TotalReplicas is the number of currently available (unclaimed) warm Pods.
	// +optional
	TotalReplicas int32 `json:"totalReplicas,omitempty"`

	// ReadyReplicas is the number of available warm Pods currently Ready for instant claim.
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`

	// Conditions reflects pool readiness and provisioning status.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=dwp
// +kubebuilder:printcolumn:name="Definition",type=string,JSONPath=".spec.definitionRef.name"
// +kubebuilder:printcolumn:name="Desired",type=integer,JSONPath=".spec.replicas"
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=".status.totalReplicas"
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=".status.readyReplicas"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// DeviceWarmPool keeps pre-booted Device Pods of one DeviceDefinition ready,
// paused once booted when spec.pauseWhenReady is set. A Device that names the
// pool in spec.warmPoolName claims one of these Pods instead of booting a new
// one.
type DeviceWarmPool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitzero"`

	Spec   DeviceWarmPoolSpec   `json:"spec"`
	Status DeviceWarmPoolStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// DeviceWarmPoolList contains a list of DeviceWarmPool.
type DeviceWarmPoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []DeviceWarmPool `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &DeviceWarmPool{}, &DeviceWarmPoolList{})

		return nil
	})
}
