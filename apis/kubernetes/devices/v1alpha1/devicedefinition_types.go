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

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// DevicePlatform identifies the target operating system / ecosystem of a Device.
// +kubebuilder:validation:Enum=AppleiOS;Android;Linux;Custom
type DevicePlatform string

const (
	DevicePlatformAppleiOS DevicePlatform = "AppleiOS"
	DevicePlatformAndroid  DevicePlatform = "Android"
	DevicePlatformLinux    DevicePlatform = "Linux"
	DevicePlatformCustom   DevicePlatform = "Custom"
)

// DeviceDriver selects the backend runtime implementation that powers a Device.
// +kubebuilder:validation:Enum=Emulatorx86Sim;EmulatorCuttlefish;EmulatorAndroid;PeachSim;HardwareBridge
type DeviceDriver string

const (
	DeviceDriverEmulatorx86Sim     DeviceDriver = "Emulatorx86Sim"
	DeviceDriverEmulatorCuttlefish DeviceDriver = "EmulatorCuttlefish"
	DeviceDriverEmulatorAndroid    DeviceDriver = "EmulatorAndroid"
	DeviceDriverPeachSim           DeviceDriver = "PeachSim"
	DeviceDriverHardwareBridge     DeviceDriver = "HardwareBridge"
)

// DeviceAssetKind classifies an OCI ImageVolume asset mounted into a Device Pod.
// +kubebuilder:validation:Enum=SimulatorParts;Runtime;AOTCache;DeviceModels;Firmware;Custom
type DeviceAssetKind string

const (
	DeviceAssetKindSimulatorParts DeviceAssetKind = "SimulatorParts"
	DeviceAssetKindRuntime        DeviceAssetKind = "Runtime"
	DeviceAssetKindAOTCache       DeviceAssetKind = "AOTCache"
	DeviceAssetKindDeviceModels   DeviceAssetKind = "DeviceModels"
	DeviceAssetKindFirmware       DeviceAssetKind = "Firmware"
	DeviceAssetKindCustom         DeviceAssetKind = "Custom"
)

// DeviceFormCategory classifies the physical silhouette of a Device for UI rendering.
// +kubebuilder:validation:Enum=Phone;FoldablePhone;Tablet;Watch;Desktop;SBC
type DeviceFormCategory string

const (
	DeviceFormCategoryPhone         DeviceFormCategory = "Phone"
	DeviceFormCategoryFoldablePhone DeviceFormCategory = "FoldablePhone"
	DeviceFormCategoryTablet        DeviceFormCategory = "Tablet"
	DeviceFormCategoryWatch         DeviceFormCategory = "Watch"
	DeviceFormCategoryDesktop       DeviceFormCategory = "Desktop"
	DeviceFormCategorySBC           DeviceFormCategory = "SBC"
)

// DeviceHardwareButton names a physical/edge hardware button supported by a Device.
// +kubebuilder:validation:Enum=side;lock;home;volup;voldown;action;siri;wallet;back;mute;power;menu
type DeviceHardwareButton string

const (
	DeviceButtonSide    DeviceHardwareButton = "side"
	DeviceButtonLock    DeviceHardwareButton = "lock"
	DeviceButtonHome    DeviceHardwareButton = "home"
	DeviceButtonVolUp   DeviceHardwareButton = "volup"
	DeviceButtonVolDown DeviceHardwareButton = "voldown"
	DeviceButtonAction  DeviceHardwareButton = "action"
	DeviceButtonSiri    DeviceHardwareButton = "siri"
	DeviceButtonWallet  DeviceHardwareButton = "wallet"
	DeviceButtonBack    DeviceHardwareButton = "back"
	DeviceButtonMute    DeviceHardwareButton = "mute"
	DeviceButtonPower   DeviceHardwareButton = "power"
	DeviceButtonMenu    DeviceHardwareButton = "menu"
)

// DeviceFidelity selects the rendering quality / performance trade-off of a Device.
// +kubebuilder:validation:Enum=Fast;High
type DeviceFidelity string

const (
	DeviceFidelityFast DeviceFidelity = "Fast"
	DeviceFidelityHigh DeviceFidelity = "High"
)

// DeviceOSInfo records the guest operating system metadata provided by a DeviceDefinition.
type DeviceOSInfo struct {
	// Name is the human-readable guest OS name (for example "iOS" or "Android").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Version is the guest OS version (for example "27.2" or "16").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`

	// Build is the OS build identifier (for example "24B91016s").
	// +optional
	Build string `json:"build,omitempty"`

	// Architecture is the guest CPU architecture (for example "arm64" or "x86_64").
	// +optional
	Architecture string `json:"architecture,omitempty"`
}

// DeviceAssetProvenance records where pre-packaged device assets originated.
type DeviceAssetProvenance struct {
	// SourceHostOS records the host OS version used to obtain the assets.
	// +optional
	SourceHostOS string `json:"sourceHostOs,omitempty"`

	// SourceTool records the tool or catalog (for example Xcode version or device hub) used to obtain the assets.
	// +optional
	SourceTool string `json:"sourceTool,omitempty"`

	// SourceURL records an optional reference URL or catalog identifier.
	// +optional
	SourceURL string `json:"sourceURL,omitempty"`

	// RecordedAt records when these assets were captured or packaged.
	// +optional
	RecordedAt *metav1.Time `json:"recordedAt,omitempty"`
}

// DeviceImageAsset describes a read-only OCI image mounted as a Kubernetes ImageVolume.
type DeviceImageAsset struct {
	// Name is a DNS-compatible identifier unique within the DeviceDefinition.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Kind classifies the role of this asset for driver wiring.
	// +kubebuilder:validation:Required
	Kind DeviceAssetKind `json:"kind"`

	// Image is the OCI image reference mounted via Kubernetes ImageVolume.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`

	// PullPolicy controls kubelet pull behavior for the ImageVolume.
	// +kubebuilder:default=IfNotPresent
	// +optional
	PullPolicy corev1.PullPolicy `json:"pullPolicy,omitempty"`

	// MountPath is the read-only mount destination inside the device runtime container.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^/.+`
	MountPath string `json:"mountPath"`

	// SubPath optionally selects a subdirectory within the OCI image.
	// +optional
	SubPath string `json:"subPath,omitempty"`

	// TargetPath is an optional path where the driver expects the asset to appear (for example via symlink).
	// +optional
	TargetPath string `json:"targetPath,omitempty"`
}

// DeviceFormFactor describes the physical appearance and controls of a Device for UI clients.
type DeviceFormFactor struct {
	// Category classifies the device silhouette.
	// +kubebuilder:validation:Required
	Category DeviceFormCategory `json:"category"`

	// ScreenWidth is the primary screen width in pixels.
	// +kubebuilder:validation:Minimum=1
	// +optional
	ScreenWidth int32 `json:"screenWidth,omitempty"`

	// ScreenHeight is the primary screen height in pixels.
	// +kubebuilder:validation:Minimum=1
	// +optional
	ScreenHeight int32 `json:"screenHeight,omitempty"`

	// UnfoldedScreenWidth is the unfolded screen width in pixels for foldable devices.
	// +kubebuilder:validation:Minimum=1
	// +optional
	UnfoldedScreenWidth int32 `json:"unfoldedScreenWidth,omitempty"`

	// UnfoldedScreenHeight is the unfolded screen height in pixels for foldable devices.
	// +kubebuilder:validation:Minimum=1
	// +optional
	UnfoldedScreenHeight int32 `json:"unfoldedScreenHeight,omitempty"`

	// ScaleFactor is the display pixel density multiplier (for example "3.0").
	// +optional
	ScaleFactor string `json:"scaleFactor,omitempty"`

	// Foldable reports whether the device supports folding hinge posture/angle control.
	// +optional
	Foldable bool `json:"foldable,omitempty"`

	// HingeMinAngle is the minimum fold angle in degrees (typically 0).
	// +optional
	HingeMinAngle *int32 `json:"hingeMinAngle,omitempty"`

	// HingeMaxAngle is the maximum fold angle in degrees (typically 180).
	// +optional
	HingeMaxAngle *int32 `json:"hingeMaxAngle,omitempty"`

	// Buttons lists the hardware/edge buttons available on this device.
	// +optional
	Buttons []DeviceHardwareButton `json:"buttons,omitempty"`
}

// DeviceGPU specifies GPU acceleration requirements for a Device Pod.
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

// DeviceEndpointProtocol is an advisory hint naming the native protocol spoken
// by a container port inside the Device Pod. rc does not wrap or translate UI
// automation protocols; it only advertises and forwards native ports.
// +kubebuilder:validation:Enum=stream;adb;idb;webdriver;webrtc;vnc;scrcpy;ssh;execd;envd;serial;qmp;spice;custom
type DeviceEndpointProtocol string

const (
	DeviceEndpointProtocolStream    DeviceEndpointProtocol = "stream"
	DeviceEndpointProtocolADB       DeviceEndpointProtocol = "adb"
	DeviceEndpointProtocolIDB       DeviceEndpointProtocol = "idb"
	DeviceEndpointProtocolWebDriver DeviceEndpointProtocol = "webdriver"
	DeviceEndpointProtocolWebRTC    DeviceEndpointProtocol = "webrtc"
	DeviceEndpointProtocolVNC       DeviceEndpointProtocol = "vnc"
	DeviceEndpointProtocolScrcpy    DeviceEndpointProtocol = "scrcpy"
	DeviceEndpointProtocolSSH       DeviceEndpointProtocol = "ssh"
	DeviceEndpointProtocolExecd     DeviceEndpointProtocol = "execd"
	DeviceEndpointProtocolEnvd      DeviceEndpointProtocol = "envd"
	DeviceEndpointProtocolSerial    DeviceEndpointProtocol = "serial"
	DeviceEndpointProtocolQMP       DeviceEndpointProtocol = "qmp"
	DeviceEndpointProtocolSpice     DeviceEndpointProtocol = "spice"
	DeviceEndpointProtocolCustom    DeviceEndpointProtocol = "custom"
)

// DeviceEndpointTransport identifies how rc-data-plane-gateway proxies or tunnels traffic to an endpoint.
// +kubebuilder:validation:Enum=HTTP;WebSocket;TCP;gRPC
type DeviceEndpointTransport string

const (
	DeviceEndpointTransportHTTP      DeviceEndpointTransport = "HTTP"
	DeviceEndpointTransportWebSocket DeviceEndpointTransport = "WebSocket"
	DeviceEndpointTransportTCP       DeviceEndpointTransport = "TCP"
	DeviceEndpointTransportGRPC      DeviceEndpointTransport = "gRPC"
)

// DeviceEndpointSpec declares a standard protocol endpoint exposed by a Device Pod.
type DeviceEndpointSpec struct {
	// Name uniquely identifies this endpoint within a Device (for example "webdriver", "adb", "webrtc", "ssh").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern="^[a-z0-9]([a-z0-9-]*[a-z0-9])?$"
	Name string `json:"name"`

	// Protocol identifies the standard device protocol spoken on this endpoint.
	// +kubebuilder:validation:Required
	Protocol DeviceEndpointProtocol `json:"protocol"`

	// Transport selects how rc-data-plane-gateway forwards traffic (HTTP, WebSocket, TCP, or gRPC).
	// +kubebuilder:validation:Required
	Transport DeviceEndpointTransport `json:"transport"`

	// Port is the container port serving this endpoint inside the Device Pod.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`

	// Path is an optional base HTTP/WebSocket path prefix served on this port.
	// +optional
	Path string `json:"path,omitempty"`

	// Description optionally explains the purpose of this endpoint.
	// +optional
	Description string `json:"description,omitempty"`
}

// DeviceRuntimeDefaults holds default compute, storage, and placement settings for a DeviceDefinition.
type DeviceRuntimeDefaults struct {
	// RuntimeClassName optionally selects the Kubernetes RuntimeClass for Device Pods,
	// resolved through rc's RuntimeProfile capability model.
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

	// Fidelity selects the default rendering quality mode.
	// +kubebuilder:default=Fast
	// +optional
	Fidelity DeviceFidelity `json:"fidelity,omitempty"`

	// IdleTimeout specifies the default inactivity duration before automatic suspension.
	// +optional
	IdleTimeout *metav1.Duration `json:"idleTimeout,omitempty"`
}

// DeviceDefinitionSpec declares a reusable device catalog entry supported by the cluster.
type DeviceDefinitionSpec struct {
	// Platform identifies the target OS ecosystem.
	// +kubebuilder:validation:Required
	Platform DevicePlatform `json:"platform"`

	// Driver identifies the runtime backend that drives this device.
	// +kubebuilder:validation:Required
	Driver DeviceDriver `json:"driver"`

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
	OS DeviceOSInfo `json:"os"`

	// Provenance records where the pre-packaged assets came from.
	// +optional
	Provenance *DeviceAssetProvenance `json:"provenance,omitempty"`

	// Image is the default runtime container image that executes the driver.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`

	// Assets lists read-only OCI ImageVolumes mounted into the Device Pod.
	// +optional
	Assets []DeviceImageAsset `json:"assets,omitempty"`

	// Endpoints lists the standard protocol endpoints exposed by Devices using this definition.
	// +listType=map
	// +listMapKey=name
	// +optional
	Endpoints []DeviceEndpointSpec `json:"endpoints,omitempty"`

	// FormFactor describes physical dimensions and hardware buttons for UI clients.
	// +kubebuilder:validation:Required
	FormFactor DeviceFormFactor `json:"formFactor"`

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
// +kubebuilder:printcolumn:name="Driver",type=string,JSONPath=".spec.driver"
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=".spec.model"
// +kubebuilder:printcolumn:name="OS",type=string,JSONPath=".spec.os.version"
// +kubebuilder:printcolumn:name="Build",type=string,JSONPath=".spec.os.build"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// DeviceDefinition declares a supported virtual or physical device configuration and its pre-packaged assets.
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
