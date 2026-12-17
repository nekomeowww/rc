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

package devicedef

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// EndpointProtocol is an advisory hint naming the native protocol spoken by a
// container port inside the Device Pod. rc does not wrap or translate UI
// automation protocols; it only advertises and forwards native ports.
// +kubebuilder:validation:Enum=stream;adb;idb;webdriver;webrtc;vnc;scrcpy;ssh;execd;envd;serial;qmp;spice;custom
type EndpointProtocol string

const (
	EndpointProtocolStream    EndpointProtocol = "stream"
	EndpointProtocolADB       EndpointProtocol = "adb"
	EndpointProtocolIDB       EndpointProtocol = "idb"
	EndpointProtocolWebDriver EndpointProtocol = "webdriver"
	EndpointProtocolWebRTC    EndpointProtocol = "webrtc"
	EndpointProtocolVNC       EndpointProtocol = "vnc"
	EndpointProtocolScrcpy    EndpointProtocol = "scrcpy"
	EndpointProtocolSSH       EndpointProtocol = "ssh"
	EndpointProtocolExecd     EndpointProtocol = "execd"
	EndpointProtocolEnvd      EndpointProtocol = "envd"
	EndpointProtocolSerial    EndpointProtocol = "serial"
	EndpointProtocolQMP       EndpointProtocol = "qmp"
	EndpointProtocolSpice     EndpointProtocol = "spice"
	EndpointProtocolCustom    EndpointProtocol = "custom"
)

// EndpointTransport identifies how a gateway proxies or tunnels traffic to an endpoint.
// +kubebuilder:validation:Enum=HTTP;WebSocket;TCP;gRPC
type EndpointTransport string

const (
	EndpointTransportHTTP      EndpointTransport = "HTTP"
	EndpointTransportWebSocket EndpointTransport = "WebSocket"
	EndpointTransportTCP       EndpointTransport = "TCP"
	EndpointTransportGRPC      EndpointTransport = "gRPC"
)

// EndpointSpec declares a native protocol endpoint exposed by a Device Pod.
type EndpointSpec struct {
	// Name uniquely identifies this endpoint within a Device (for example "stream", "adb", "ssh").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern="^[a-z0-9]([a-z0-9-]*[a-z0-9])?$"
	Name string `json:"name"`

	// Protocol is an advisory hint identifying the native protocol spoken on this port.
	// +kubebuilder:validation:Required
	Protocol EndpointProtocol `json:"protocol"`

	// Transport selects how traffic is proxied or tunneled (HTTP, WebSocket, TCP, or gRPC).
	// +kubebuilder:validation:Required
	Transport EndpointTransport `json:"transport"`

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

// AssetKind describes the role of an OCI ImageVolume asset mounted into a Device Pod.
// +kubebuilder:validation:Enum=SimulatorParts;DeviceModels;SystemImage;Firmware;Toolchain;Custom
type AssetKind string

const (
	AssetKindSimulatorParts AssetKind = "SimulatorParts"
	AssetKindDeviceModels   AssetKind = "DeviceModels"
	AssetKindSystemImage    AssetKind = "SystemImage"
	AssetKindFirmware       AssetKind = "Firmware"
	AssetKindToolchain      AssetKind = "Toolchain"
	AssetKindCustom         AssetKind = "Custom"
)

// ImageAsset declares an immutable OCI image mounted read-only via Kubernetes ImageVolume.
type ImageAsset struct {
	// Name uniquely identifies this asset volume inside the Device Pod.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:Pattern="^[a-z0-9]([a-z0-9-]*[a-z0-9])?$"
	Name string `json:"name"`

	// Kind categorizes what this asset provides.
	// +kubebuilder:validation:Required
	Kind AssetKind `json:"kind"`

	// Image is the OCI image reference mounted via pod.spec.volumes[].image.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`

	// PullPolicy controls OCI ImageVolume pull behavior.
	// +kubebuilder:default=IfNotPresent
	// +optional
	PullPolicy corev1.PullPolicy `json:"pullPolicy,omitempty"`

	// MountPath is the read-only mount point inside the runtime container.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	MountPath string `json:"mountPath"`

	// SubPath optionally selects a subdirectory inside the OCI image.
	// +optional
	SubPath string `json:"subPath,omitempty"`

	// TargetPath is an optional path expected by the driver where a symlink is created
	// pointing to MountPath (for example /root/.local/share/x86sim/applesim).
	// +optional
	TargetPath string `json:"targetPath,omitempty"`
}

// FormCategory classifies the physical silhouette rendered by UI clients.
// +kubebuilder:validation:Enum=Phone;FoldablePhone;Tablet;Watch;Desktop;SBC;Headless
type FormCategory string

const (
	FormCategoryPhone         FormCategory = "Phone"
	FormCategoryFoldablePhone FormCategory = "FoldablePhone"
	FormCategoryTablet        FormCategory = "Tablet"
	FormCategoryWatch         FormCategory = "Watch"
	FormCategoryDesktop       FormCategory = "Desktop"
	FormCategorySBC           FormCategory = "SBC"
	FormCategoryHeadless      FormCategory = "Headless"
)

// HardwareButton enumerates physical chassis buttons exposed by DeviceHardwareService.
// +kubebuilder:validation:Enum=side;lock;home;volup;voldown;action;mute;back
type HardwareButton string

const (
	HardwareButtonSide       HardwareButton = "side"
	HardwareButtonLock       HardwareButton = "lock"
	HardwareButtonHome       HardwareButton = "home"
	HardwareButtonVolumeUp   HardwareButton = "volup"
	HardwareButtonVolumeDown HardwareButton = "voldown"
	HardwareButtonAction     HardwareButton = "action"
	HardwareButtonMute       HardwareButton = "mute"
	HardwareButtonBack       HardwareButton = "back"
)

// FormFactor describes physical dimensions, folding capability, and chassis buttons
// so web and CLI clients can render an interactive device bezel around the display stream.
type FormFactor struct {
	// Category identifies the device silhouette.
	// +kubebuilder:validation:Required
	Category FormCategory `json:"category"`

	// ScreenWidth is the primary display width in pixels.
	// +kubebuilder:validation:Minimum=0
	// +optional
	ScreenWidth int32 `json:"screenWidth,omitempty"`

	// ScreenHeight is the primary display height in pixels.
	// +kubebuilder:validation:Minimum=0
	// +optional
	ScreenHeight int32 `json:"screenHeight,omitempty"`

	// UnfoldedScreenWidth is the unfolded display width in pixels for foldable devices.
	// +kubebuilder:validation:Minimum=0
	// +optional
	UnfoldedScreenWidth int32 `json:"unfoldedScreenWidth,omitempty"`

	// UnfoldedScreenHeight is the unfolded display height in pixels for foldable devices.
	// +kubebuilder:validation:Minimum=0
	// +optional
	UnfoldedScreenHeight int32 `json:"unfoldedScreenHeight,omitempty"`

	// ScaleFactor is the display pixel density multiplier (for example "3.0").
	// +optional
	ScaleFactor string `json:"scaleFactor,omitempty"`

	// Foldable indicates whether the device supports fold/unfold posture changes.
	// +optional
	Foldable bool `json:"foldable,omitempty"`

	// HingeMinAngle is the minimum supported hinge angle in degrees.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=360
	// +optional
	HingeMinAngle int32 `json:"hingeMinAngle,omitempty"`

	// HingeMaxAngle is the maximum supported hinge angle in degrees.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=360
	// +optional
	HingeMaxAngle int32 `json:"hingeMaxAngle,omitempty"`

	// Buttons lists physical hardware buttons supported by this device.
	// +optional
	Buttons []HardwareButton `json:"buttons,omitempty"`

	// ModelAssetName optionally references an ImageAsset containing a 3D bezel/chassis mesh.
	// +optional
	ModelAssetName string `json:"modelAssetName,omitempty"`
}

// OSInfo describes the guest operating system version and architecture.
type OSInfo struct {
	// Name is the OS name (for example "iOS", "Android", "Debian").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Version is the OS release version (for example "27.2", "15").
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Version string `json:"version"`

	// Build is the OS build identifier (for example "24B91016s").
	// +optional
	Build string `json:"build,omitempty"`

	// Architecture is the guest CPU architecture (for example "arm64", "amd64").
	// +kubebuilder:default=arm64
	// +optional
	Architecture string `json:"architecture,omitempty"`
}

// AssetProvenance records how and where pre-packaged OCI assets were obtained.
type AssetProvenance struct {
	// SourceHostOS records the host operating system used to extract or download the assets.
	// +optional
	SourceHostOS string `json:"sourceHostOs,omitempty"`

	// SourceTool records the toolchain version used (for example "Xcode 27.3").
	// +optional
	SourceTool string `json:"sourceTool,omitempty"`

	// SourceRegistry records the upstream catalog or device hub where the image originated.
	// +optional
	SourceRegistry string `json:"sourceRegistry,omitempty"`

	// Notes records any additional provenance or licensing details.
	// +optional
	Notes string `json:"notes,omitempty"`
}

// NOTICE: reservedInternalLifecyclePort matches
// internal/datad/sandbox/device.DefaultInternalLifecyclePort; pkg/ packages
// cannot import internal/.
const reservedInternalLifecyclePort int32 = 44774

// ValidateEndpoints checks for duplicate endpoint names, duplicate ports,
// out-of-range ports, and conflicts with the reserved internal lifecycle port.
func ValidateEndpoints(fldPath *field.Path, endpoints []EndpointSpec) field.ErrorList {
	var errs field.ErrorList

	seenNames := make(map[string]struct{}, len(endpoints))
	seenPorts := make(map[int32]struct{}, len(endpoints))

	for i, ep := range endpoints {
		p := fldPath.Index(i)
		if ep.Name == "" {
			errs = append(errs, field.Required(p.Child("name"), "endpoint name is required"))
		} else if _, dup := seenNames[ep.Name]; dup {
			errs = append(errs, field.Duplicate(p.Child("name"), ep.Name))
		} else {
			seenNames[ep.Name] = struct{}{}
		}

		switch {
		case ep.Port < 1 || ep.Port > 65535:
			errs = append(errs, field.Invalid(p.Child("port"), ep.Port, "port must be between 1 and 65535"))
		case ep.Port == reservedInternalLifecyclePort:
			errs = append(errs, field.Invalid(p.Child("port"), ep.Port, "port 44774 is reserved for internal device lifecycle"))
		default:
			if _, dup := seenPorts[ep.Port]; dup {
				errs = append(errs, field.Duplicate(p.Child("port"), ep.Port))
			} else {
				seenPorts[ep.Port] = struct{}{}
			}
		}
	}

	return errs
}

// ValidateAssets checks for duplicate asset names, duplicate mount paths, and
// required fields.
func ValidateAssets(fldPath *field.Path, assets []ImageAsset) field.ErrorList {
	var errs field.ErrorList

	seenNames := make(map[string]struct{}, len(assets))
	seenMountPaths := make(map[string]struct{}, len(assets))

	for i, asset := range assets {
		p := fldPath.Index(i)
		if asset.Name == "" {
			errs = append(errs, field.Required(p.Child("name"), "asset name is required"))
		} else if _, dup := seenNames[asset.Name]; dup {
			errs = append(errs, field.Duplicate(p.Child("name"), asset.Name))
		} else {
			seenNames[asset.Name] = struct{}{}
		}

		if asset.Image == "" {
			errs = append(errs, field.Required(p.Child("image"), "asset image is required"))
		}

		if asset.MountPath == "" {
			errs = append(errs, field.Required(p.Child("mountPath"), "asset mountPath is required"))
		} else if _, dup := seenMountPaths[asset.MountPath]; dup {
			errs = append(errs, field.Duplicate(p.Child("mountPath"), asset.MountPath))
		} else {
			seenMountPaths[asset.MountPath] = struct{}{}
		}
	}

	return errs
}
