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
	"path"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	// WorkspaceSetupConditionReady reports whether the WorkspaceSetup revision
	// has a valid spec and can be mounted by Workspaces.
	WorkspaceSetupConditionReady = ConditionReady
	// DefaultWorkspaceSetupMountRoot is the default parent directory under
	// which read-only WorkspaceSetup ImageVolumes are mounted.
	DefaultWorkspaceSetupMountRoot = "/opt/rc/setups"
)

// WorkspaceSetupPlatform describes the target runtime compatibility of a
// WorkspaceSetup image.
type WorkspaceSetupPlatform struct {
	// os is the target operating system for this Setup image. Defaults to linux.
	// +kubebuilder:validation:Enum=linux;windows;darwin
	// +kubebuilder:default=linux
	// +optional
	OS corev1.OSName `json:"os,omitempty"`

	// arch is the optional target CPU architecture (for example amd64 or arm64).
	// +kubebuilder:validation:Enum=amd64;arm64
	// +kubebuilder:validation:MaxLength=16
	// +optional
	Arch string `json:"arch,omitempty"`

	// libc is the optional C library ABI required by binaries in this Setup.
	// +kubebuilder:validation:Enum=glibc;musl
	// +kubebuilder:validation:MaxLength=16
	// +optional
	Libc string `json:"libc,omitempty"`

	// cudaDriverMin is the optional minimum host CUDA driver version required
	// by this Setup (for example "550.54").
	// +kubebuilder:validation:MaxLength=32
	// +kubebuilder:validation:Pattern="^[0-9]+(\\.[0-9]+){0,2}$"
	// +optional
	CUDADriverMin string `json:"cudaDriverMin,omitempty"`
}

// WorkspaceSetupActivation declares process environment activation metadata
// merged into the Workspace runtime's 00-merged.env and 10-hooks.sh files.
type WorkspaceSetupActivation struct {
	// pathPrepend lists directories prepended to PATH in declaration order.
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=256
	// +optional
	PathPrepend []string `json:"pathPrepend,omitempty"`

	// env declares static environment variables exported by this Setup.
	// Conflicting values across Setups fail closed unless the Workspace
	// explicitly opts in via allowEnvOverride.
	// +kubebuilder:validation:MaxProperties=128
	// +kubebuilder:validation:XValidation:rule="self.all(k, size(k) >= 1 && size(k) <= 128 && size(self[k]) <= 4096)",message="activation env keys must be 1..128 bytes and values at most 4096 bytes"
	// +optional
	Env map[string]string `json:"env,omitempty"`

	// jupyterPath is an optional directory (for example
	// /opt/rc/setups/py/share/jupyter) appended to JUPYTER_PATH so kernels
	// from multiple Setups coexist without shadowing system kernels.
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern="^/[a-zA-Z0-9._/-]+$"
	// +kubebuilder:validation:XValidation:rule="!self.contains('..')",message="jupyterPath must not contain '..'"
	// +optional
	JupyterPath string `json:"jupyterPath,omitempty"`

	// shellHookPath is an optional POSIX shell script sourced by interactive
	// and login shells via 10-hooks.sh.
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern="^/[a-zA-Z0-9._/-]+$"
	// +kubebuilder:validation:XValidation:rule="!self.contains('..')",message="shellHookPath must not contain '..'"
	// +optional
	ShellHookPath string `json:"shellHookPath,omitempty"`
}

// WorkspaceSetupSpec defines an immutable, reusable read-only capability bundle
// backed by an OCI image digest mounted via Kubernetes ImageVolume.
type WorkspaceSetupSpec struct {
	// image is the immutable OCI image digest reference (for example
	// registry.example.com/setups/python@sha256:...).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern="^.+@sha256:[a-f0-9]{64}$"
	// +required
	Image string `json:"image"`

	// revision is the monotonically increasing revision number of this Setup.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=1
	// +optional
	Revision int64 `json:"revision,omitempty"`

	// platform declares OS, architecture, libc, and optional CUDA driver
	// compatibility constraints validated when a Workspace resolves this Setup.
	// +optional
	Platform WorkspaceSetupPlatform `json:"platform,omitempty"`

	// mountPath is the absolute container path where this Setup is mounted
	// read-only. Defaults to /opt/rc/setups/<name>.
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:Pattern="^/[a-zA-Z0-9._/-]+$"
	// +kubebuilder:validation:XValidation:rule="!self.contains('..')",message="mountPath must not contain '..'"
	// +optional
	MountPath string `json:"mountPath,omitempty"`

	// subPath selects a real directory inside the Setup OCI image to mount at
	// mountPath. It must be a clean relative path without leading '/' or '..'.
	// +kubebuilder:validation:MaxLength=256
	// +kubebuilder:validation:XValidation:rule="!self.startsWith('/') && !self.contains('..') && !self.contains('\\\\')",message="subPath must be a clean relative directory path without leading '/' or '..'"
	// +optional
	SubPath string `json:"subPath,omitempty"`

	// activation declares PATH, environment, Jupyter, and shell-hook metadata
	// merged into the Workspace runtime activation files.
	// +optional
	Activation *WorkspaceSetupActivation `json:"activation,omitempty"`
}

// DefaultWorkspaceSetupMountPath returns the canonical read-only mount path
// for a WorkspaceSetup with the given metadata name.
func DefaultWorkspaceSetupMountPath(name string) string {
	return path.Join(DefaultWorkspaceSetupMountRoot, name)
}

// EffectiveRevision returns spec.revision, defaulting to 1 when unset.
func (spec WorkspaceSetupSpec) EffectiveRevision() int64 {
	if spec.Revision == 0 {
		return 1
	}

	return spec.Revision
}

// EffectiveOS returns spec.platform.os, defaulting to linux when unset.
func (spec WorkspaceSetupSpec) EffectiveOS() corev1.OSName {
	if spec.Platform.OS == "" {
		return corev1.Linux
	}

	return spec.Platform.OS
}

// EffectiveMountPath returns spec.mountPath, defaulting to
// /opt/rc/setups/<name> when unset.
func (spec WorkspaceSetupSpec) EffectiveMountPath(name string) string {
	if spec.MountPath != "" {
		return spec.MountPath
	}

	return DefaultWorkspaceSetupMountPath(name)
}

// WorkspaceSetupStatus defines the observed state of WorkspaceSetup.
type WorkspaceSetupStatus struct {
	// observedGeneration is the latest generation reflected by status.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// resolvedRevision is the validated revision number of this Setup.
	// +optional
	ResolvedRevision int64 `json:"resolvedRevision,omitempty"`

	// resolvedImage is the validated OCI digest reference of this Setup.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	ResolvedImage string `json:"resolvedImage,omitempty"`

	// resolvedMountPath is the effective read-only mount path of this Setup.
	// +kubebuilder:validation:MaxLength=256
	// +optional
	ResolvedMountPath string `json:"resolvedMountPath,omitempty"`

	// conditions represent the current state of the WorkspaceSetup resource.
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=16
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=setup
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Revision",type=integer,JSONPath=".status.resolvedRevision"
// +kubebuilder:printcolumn:name="MountPath",type=string,JSONPath=".status.resolvedMountPath"
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=".status.resolvedImage",priority=1

// WorkspaceSetup is the Schema for the workspacesetups API.
type WorkspaceSetup struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of WorkspaceSetup.
	// +required
	Spec WorkspaceSetupSpec `json:"spec"`

	// status defines the observed state of WorkspaceSetup.
	// +optional
	Status WorkspaceSetupStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceSetupList contains a list of WorkspaceSetup.
type WorkspaceSetupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []WorkspaceSetup `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &WorkspaceSetup{}, &WorkspaceSetupList{})
		return nil
	})
}
