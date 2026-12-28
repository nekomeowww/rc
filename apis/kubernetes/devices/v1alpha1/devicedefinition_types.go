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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// DevicePlatform identifies the target OS family of a DeviceDefinition.
// +kubebuilder:validation:Enum=AppleiOS;Android;LinuxVM;RaspberryPi;Custom
type DevicePlatform string

const (
	DevicePlatformAppleiOS    DevicePlatform = "AppleiOS"
	DevicePlatformAndroid     DevicePlatform = "Android"
	DevicePlatformLinuxVM     DevicePlatform = "LinuxVM"
	DevicePlatformRaspberryPi DevicePlatform = "RaspberryPi"
	DevicePlatformCustom      DevicePlatform = "Custom"
)

// DeviceGPU requests GPU acceleration for a Device Pod (aligned with WorkspaceGPU).
type DeviceGPU struct {
	// Count is the number of GPUs requested.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Count uint32 `json:"count,omitempty"`

	// Memory is the per-GPU device memory limit (for example "3Gi").
	// +optional
	Memory *resource.Quantity `json:"memory,omitempty"`

	// Cores is the optional percentage of GPU compute cores (1-100).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	Cores uint32 `json:"cores,omitempty"`

	// DeviceClassName overrides managerConfig.gpu.dra.deviceClassName when
	// gpu.mode is "dra". Ignored in "extended" mode.
	// +optional
	DeviceClassName string `json:"deviceClassName,omitempty"`
}

// DeviceRuntimeDefaults holds default compute, storage, and placement settings for a DeviceDefinition.
type DeviceRuntimeDefaults struct {
	// RuntimeClassName optionally selects the Kubernetes RuntimeClass for Device Pods,
	// evaluated against cluster-wide RuntimeDefinition policies.
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`

	// Resources specifies default CPU, memory, and extended device requests/limits.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// GPU specifies default GPU acceleration settings (aligned with WorkspaceGPU).
	// +optional
	GPU *DeviceGPU `json:"gpu,omitempty"`

	// ResourceClaims attaches arbitrary Kubernetes DRA PodResourceClaims to the Device Pod.
	// +optional
	ResourceClaims []corev1.PodResourceClaim `json:"resourceClaims,omitempty"`

	// StorageSize specifies the default writable state volume size for each Device instance.
	// +optional
	StorageSize *resource.Quantity `json:"storageSize,omitempty"`

	// StorageClassName specifies the recommended StorageClass (prefer local NVMe for emulators).
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// VolumeMode specifies Filesystem or Block for the writable state PVC.
	// +optional
	VolumeMode *corev1.PersistentVolumeMode `json:"volumeMode,omitempty"`

	// Pod describes default Pod-level security and scheduling overlays using
	// native Kubernetes corev1 fields (hostUsers, nodeSelector, affinity, tolerations),
	// matching RuntimeDefinitionSpec.Pod.
	// +optional
	Pod *runtimedef.PodRequirements `json:"pod,omitempty"`

	// Env specifies additional environment variables injected into the runtime container.
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`

	// ImagePullSecrets specifies default image pull secrets for the runtime image
	// and OCI ImageVolume assets declared on this DeviceDefinition.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// IdleTimeout specifies the default inactivity duration before automatic suspension.
	// +optional
	IdleTimeout *metav1.Duration `json:"idleTimeout,omitempty"`
}

// DeviceDefinitionSpec declares a reusable device catalog entry supported by the cluster.
type DeviceDefinitionSpec struct {
	// Platform identifies the target OS ecosystem.
	// +kubebuilder:validation:Required
	Platform DevicePlatform `json:"platform"`

	// Driver configures the execution backend using a Protobuf oneof-compatible
	// discriminated union. Exactly one branch must be set.
	// +kubebuilder:validation:Required
	Driver devicedef.DriverConfig `json:"driver"`

	// DisplayName is a human-readable label shown in CLI tables and UI pickers.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	DisplayName string `json:"displayName"`

	// Description optionally explains the capabilities or caveats of this definition.
	// +optional
	Description string `json:"description,omitempty"`

	// Model is the driver-specific device model or preset name (for example "iphone-duo").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Model string `json:"model"`

	// OS records the guest OS version and build details.
	// +kubebuilder:validation:Required
	OS devicedef.OSInfo `json:"os"`

	// Provenance records where the pre-packaged assets came from.
	// +optional
	Provenance *devicedef.AssetProvenance `json:"provenance,omitempty"`

	// Image is the default runtime container image that executes the driver.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`

	// Assets lists read-only OCI ImageVolumes mounted into the Device Pod.
	// +optional
	Assets []devicedef.ImageAsset `json:"assets,omitempty"`

	// Endpoints lists the native protocol endpoints exposed by Devices using this definition.
	// +listType=map
	// +listMapKey=name
	// +optional
	Endpoints []devicedef.EndpointSpec `json:"endpoints,omitempty"`

	// FormFactor describes physical dimensions and hardware buttons for UI clients.
	// +kubebuilder:validation:Required
	FormFactor devicedef.FormFactor `json:"formFactor"`

	// Defaults provides default compute, GPU, storage, and placement settings.
	// +optional
	Defaults DeviceRuntimeDefaults `json:"defaults,omitempty"`
}

// DeviceDefinitionStatus reports readiness of a DeviceDefinition.
type DeviceDefinitionStatus struct {
	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions reflects validation and availability status.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=devdef;devdefs
// +kubebuilder:printcolumn:name="Platform",type=string,JSONPath=".spec.platform"
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=".spec.model"
// +kubebuilder:printcolumn:name="OS",type=string,JSONPath=".spec.os.version"
// +kubebuilder:printcolumn:name="Build",type=string,JSONPath=".spec.os.build"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// DeviceDefinition is a cluster-scoped description of a supported virtual or
// physical device: its platform, model, guest operating system, driver, runtime
// image, form factor, and pre-packaged assets. Devices and DeviceWarmPools
// reference it in spec.definitionRef and can override parts of it.
type DeviceDefinition struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitzero"`

	Spec   DeviceDefinitionSpec   `json:"spec"`
	Status DeviceDefinitionStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// DeviceDefinitionList contains a list of DeviceDefinition.
type DeviceDefinitionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []DeviceDefinition `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &DeviceDefinition{}, &DeviceDefinitionList{})

		return nil
	})
}
