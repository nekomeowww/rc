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

// DeviceDesiredState selects whether a Device runtime Pod should be Running, Paused (0% CPU, <300ms resume), or Suspended.
// +kubebuilder:validation:Enum=Running;Paused;Suspended
type DeviceDesiredState string

const (
	DeviceDesiredStateRunning   DeviceDesiredState = "Running"
	DeviceDesiredStatePaused    DeviceDesiredState = "Paused"
	DeviceDesiredStateSuspended DeviceDesiredState = "Suspended"
)

// DevicePhase summarizes the high-level runtime lifecycle of a Device.
// +kubebuilder:validation:Enum=Pending;Provisioning;Booting;Running;Paused;Suspending;Suspended;Failed
type DevicePhase string

const (
	DevicePhasePending      DevicePhase = "Pending"
	DevicePhaseProvisioning DevicePhase = "Provisioning"
	DevicePhaseBooting      DevicePhase = "Booting"
	DevicePhaseRunning      DevicePhase = "Running"
	DevicePhasePaused       DevicePhase = "Paused"
	DevicePhaseSuspending   DevicePhase = "Suspending"
	DevicePhaseSuspended    DevicePhase = "Suspended"
	DevicePhaseFailed       DevicePhase = "Failed"
)

// DeviceConditionType identifies standard status condition types on Device objects.
const (
	DeviceConditionReady              = "Ready"
	DeviceConditionDefinitionResolved = "DefinitionResolved"
	DeviceConditionStorageReady       = "StorageReady"
	DeviceConditionRuntimeReady       = "RuntimeReady"
	DeviceConditionEndpointsReady     = "EndpointsReady"
	// DeviceConditionRuntimeResolved reports whether the Device's runtime
	// resolved (ADR 0016): its RuntimeDefinition, Features, scheduling, and
	// driver configuration. False keeps a running Pod and blocks a new one.
	DeviceConditionRuntimeResolved = "RuntimeResolved"
	// DeviceConditionOutdated is True while the Device Pod runs an older
	// Resolved Runtime than the one that resolves now.
	DeviceConditionOutdated = "Outdated"
)

// DeviceDefinitionConditionAccepted reports whether a DeviceDefinition passed
// validation. Devices that reference it resolve against it either way.
const DeviceDefinitionConditionAccepted = "Accepted"

// DeviceDefinitionRef references a cluster-scoped DeviceDefinition by name.
type DeviceDefinitionRef struct {
	// Name is the metadata.name of the target DeviceDefinition.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// DeviceStorageSpec configures the per-Device writable state volume.
type DeviceStorageSpec struct {
	// Size overrides the default writable state PVC capacity.
	// +optional
	Size *resource.Quantity `json:"size,omitempty"`

	// StorageClassName overrides the StorageClass used for the writable state PVC.
	// +optional
	StorageClassName *string `json:"storageClassName,omitempty"`

	// VolumeMode selects Filesystem or Block for the writable state PVC.
	// +optional
	VolumeMode *corev1.PersistentVolumeMode `json:"volumeMode,omitempty"`
}

// DeviceWorkspaceAttachment binds a Device to a same-namespace Workspace for zero-kubeconfig interconnect.
type DeviceWorkspaceAttachment struct {
	// WorkspaceName is the metadata.name of a Workspace in the same namespace.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	WorkspaceName string `json:"workspaceName"`

	// Alias is an optional human-friendly handle exposed under /run/rc/devices/ inside the Workspace.
	// +optional
	Alias string `json:"alias,omitempty"`
}

// DeviceEndpointStatus reports a live native protocol endpoint advertised by a Device.
type DeviceEndpointStatus struct {
	// Name uniquely identifies this endpoint within the Device.
	Name string `json:"name"`

	// Protocol is an advisory hint identifying the native protocol spoken on this port.
	Protocol devicedef.EndpointProtocol `json:"protocol"`

	// Transport identifies how a gateway proxies or tunnels traffic to this endpoint.
	Transport devicedef.EndpointTransport `json:"transport"`

	// Port is the container and Service port serving this endpoint.
	Port int32 `json:"port"`

	// Path is the optional HTTP/WebSocket base path prefix for this endpoint.
	// +optional
	Path string `json:"path,omitempty"`

	// ServiceAddress is the in-cluster host:port address via the Device ClusterIP Service.
	// +optional
	ServiceAddress string `json:"serviceAddress,omitempty"`

	// Ready reports whether this endpoint is accepting connections.
	Ready bool `json:"ready"`
}

// DeviceSpec defines the desired state of a managed virtual or physical Device.
type DeviceSpec struct {
	// DefinitionRef selects the DeviceDefinition blueprint for this Device.
	// +kubebuilder:validation:Required
	DefinitionRef DeviceDefinitionRef `json:"definitionRef"`

	// WarmPoolName optionally names a same-namespace DeviceWarmPool to claim
	// a pre-booted, paused Device Pod from for sub-second startup.
	// +optional
	WarmPoolName string `json:"warmPoolName,omitempty"`

	// DesiredState controls whether the Device Pod is Running, Paused, or Suspended.
	// +kubebuilder:default=Running
	// +optional
	DesiredState DeviceDesiredState `json:"desiredState,omitempty"`

	// Image optionally overrides the runtime container image from DeviceDefinition.
	// +optional
	Image string `json:"image,omitempty"`

	// RuntimeClassName optionally overrides the Kubernetes RuntimeClass for this Device Pod,
	// evaluated against cluster-wide RuntimeDefinition policies.
	// +optional
	RuntimeClassName *string `json:"runtimeClassName,omitempty"`

	// DriverOverride optionally overrides driver-specific tunables using the same
	// DriverConfig oneof branch as DeviceDefinition.spec.driver. Cross-driver
	// overrides fail fast with Reason=DriverMismatch.
	// +optional
	DriverOverride *devicedef.DriverConfig `json:"driverOverride,omitempty"`

	// Resources optionally overrides CPU, memory, and extended resources.
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`

	// GPU optionally overrides GPU acceleration settings (aligned with WorkspaceGPU).
	// +optional
	GPU *DeviceGPU `json:"gpu,omitempty"`

	// ResourceClaims attaches arbitrary Kubernetes DRA PodResourceClaims to the Device Pod.
	// Devices with resourceClaims bypass DeviceWarmPool.
	// +optional
	ResourceClaims []corev1.PodResourceClaim `json:"resourceClaims,omitempty"`

	// Storage configures the per-Device writable state PVC.
	// +optional
	Storage *DeviceStorageSpec `json:"storage,omitempty"`

	// Pod describes per-Device Pod security and scheduling overlays (hostUsers,
	// nodeSelector, affinity, tolerations) applied on top of DeviceDefinition defaults
	// and matching RuntimeDefinitions. Devices with pod overrides bypass DeviceWarmPool.
	// +optional
	Pod *runtimedef.PodRequirements `json:"pod,omitempty"`

	// ServiceAccountName selects the ServiceAccount for the runtime Pod.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`

	// ImagePullSecrets lists Secrets used to pull runtime and ImageVolume assets.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// Attachments dynamically links this Device to one or more same-namespace Workspaces.
	// +optional
	Attachments []DeviceWorkspaceAttachment `json:"attachments,omitempty"`

	// IdleTimeout suspends the Device after this duration with no observed activity.
	// Zero disables automatic idle suspension.
	// +optional
	IdleTimeout *metav1.Duration `json:"idleTimeout,omitempty"`

	// MaxRunDuration suspends the Device this long after starting, even while active.
	// +optional
	MaxRunDuration *metav1.Duration `json:"maxRunDuration,omitempty"`

	// Env specifies additional environment variables injected into the runtime container.
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`

	// EnvFrom specifies Secret or ConfigMap sources injected into the runtime container.
	// +optional
	EnvFrom []corev1.EnvFromSource `json:"envFrom,omitempty"`

	// Sidecars attaches optional auxiliary containers to the Device Pod (for example
	// an outbound-connecting platform device-gateway agent or a computer-use sidecar).
	// Devices with sidecars bypass DeviceWarmPool.
	// +optional
	Sidecars []corev1.Container `json:"sidecars,omitempty"`

	// Endpoints optionally overrides or extends the native protocol endpoints
	// declared by DeviceDefinition.
	// +listType=map
	// +listMapKey=name
	// +optional
	Endpoints []devicedef.EndpointSpec `json:"endpoints,omitempty"`
}

// DeviceStatus reports the observed state of a Device.
type DeviceStatus struct {
	// Phase summarizes the lifecycle stage of the Device.
	// +optional
	Phase DevicePhase `json:"phase,omitempty"`

	// Conditions tracks fine-grained progress for CLI spinners and controllers.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Platform mirrors the resolved DeviceDefinition platform.
	// +optional
	Platform DevicePlatform `json:"platform,omitempty"`

	// DriverKind mirrors the active oneof branch of the resolved DeviceDefinition driver.
	// +optional
	DriverKind devicedef.DriverKind `json:"driverKind,omitempty"`

	// Model mirrors the resolved DeviceDefinition model.
	// +optional
	Model string `json:"model,omitempty"`

	// RuntimePodName is the active runtime Pod name when Running, Booting, or Paused.
	// +optional
	RuntimePodName string `json:"runtimePodName,omitempty"`

	// Runtime is the Resolved Runtime the runtime Pod was created from: the
	// applied RuntimeDefinition, the plan fingerprint, the enabled Features,
	// and the RuntimeDefinitions that were skipped.
	// +optional
	Runtime *runtimedef.ResolvedRuntime `json:"runtime,omitempty"`

	// RuntimePodIP is the Pod IP of the active runtime Pod.
	// +optional
	RuntimePodIP string `json:"runtimePodIP,omitempty"`

	// StateVolumeClaimName is the PVC holding writable per-device state.
	// +optional
	StateVolumeClaimName string `json:"stateVolumeClaimName,omitempty"`

	// AccessTokenSecretName is the Secret storing the scoped bearer token for in-cluster access.
	// +optional
	AccessTokenSecretName string `json:"accessTokenSecretName,omitempty"`

	// ServiceName is the ClusterIP Service exposing advertised endpoints without requiring kubeconfig.
	// +optional
	ServiceName string `json:"serviceName,omitempty"`

	// Endpoints lists the live native protocol endpoints advertised by this Device.
	// +listType=map
	// +listMapKey=name
	// +optional
	Endpoints []DeviceEndpointStatus `json:"endpoints,omitempty"`

	// AttachedWorkspaces lists the currently verified attached Workspace names.
	// +optional
	AttachedWorkspaces []string `json:"attachedWorkspaces,omitempty"`

	// LastActivityTime records the last observed endpoint or stream activity.
	// +optional
	LastActivityTime *metav1.Time `json:"lastActivityTime,omitempty"`

	// RunningSince records when the current runtime session entered Running.
	// +optional
	RunningSince *metav1.Time `json:"runningSince,omitempty"`

	// SuspendedAt records when the Device was last suspended.
	// +optional
	SuspendedAt *metav1.Time `json:"suspendedAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=dev;devs
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Platform",type=string,JSONPath=".status.platform"
// +kubebuilder:printcolumn:name="Driver",type=string,JSONPath=".status.driverKind"
// +kubebuilder:printcolumn:name="Definition",type=string,JSONPath=".spec.definitionRef.name"
// +kubebuilder:printcolumn:name="Pod",type=string,JSONPath=".status.runtimePodName"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"

// Device is a managed virtual or physical device instance created from a
// DeviceDefinition and run in its own Pod. spec.desiredState runs, pauses, or
// suspends it, and Workspaces in the same namespace can be attached to it. A
// Device can claim a pre-booted Pod from a DeviceWarmPool.
type Device struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitzero"`

	Spec   DeviceSpec   `json:"spec"`
	Status DeviceStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// DeviceList contains a list of Device.
type DeviceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`

	Items []Device `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Device{}, &DeviceList{})

		return nil
	})
}
