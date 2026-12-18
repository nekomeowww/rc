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

// Package runtimedef defines Kubernetes RuntimeClass capability definitions
// (runc, gVisor, Sysbox, Kata Containers) using Protobuf oneof-compatible
// discriminated unions and native Kubernetes corev1 scheduling types.
// +kubebuilder:object:generate=true
package runtimedef

import (
	"slices"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// SPIFFEMode identifies a SPIFFE workload identity transport mechanism.
// +kubebuilder:validation:Enum=CSI;PodCertificate
type SPIFFEMode string

const (
	// SPIFFEModeCSI delivers SPIFFE identities via the SPIFFE CSI driver socket.
	SPIFFEModeCSI SPIFFEMode = "CSI"
	// SPIFFEModePodCertificate delivers SPIFFE identities via Kubernetes PodCertificateRequest.
	SPIFFEModePodCertificate SPIFFEMode = "PodCertificate"
)

// DockerMode identifies the active branch of a DockerCapability oneof union.
type DockerMode string

const (
	// DockerModeUnset indicates no DockerCapability branch is set.
	DockerModeUnset DockerMode = ""
	// DockerModeDisabled indicates Docker-in-Docker is disabled.
	DockerModeDisabled DockerMode = "Disabled"
	// DockerModeUnprivileged indicates unprivileged DinD via user namespaces.
	DockerModeUnprivileged DockerMode = "Unprivileged"
	// DockerModePrivileged indicates VM-isolated privileged DinD.
	DockerModePrivileged DockerMode = "Privileged"
	// DockerModeUnsafePrivileged indicates host-kernel privileged DinD.
	DockerModeUnsafePrivileged DockerMode = "UnsafePrivileged"
)

// DockerCapabilityDisabled indicates Docker-in-Docker is not supported.
type DockerCapabilityDisabled struct{}

// DockerCapabilityUnprivileged indicates unprivileged DinD via user namespaces (e.g. Sysbox).
type DockerCapabilityUnprivileged struct{}

// DockerCapabilityPrivileged indicates privileged DinD inside a VM-isolated runtime (e.g. Kata).
type DockerCapabilityPrivileged struct{}

// DockerCapabilityUnsafePrivileged indicates privileged DinD on the host kernel (opt-in only).
type DockerCapabilityUnsafePrivileged struct{}

// DockerCapability is a Protobuf oneof-compatible union describing how
// Docker-in-Docker is supported by a RuntimeClass. At most one field may be set.
// +kubebuilder:validation:XValidation:rule="[has(self.disabled), has(self.unprivileged), has(self.privileged), has(self.unsafePrivileged)].filter(x, x).size() <= 1",message="at most one of disabled, unprivileged, privileged, unsafePrivileged may be set"
type DockerCapability struct {
	Disabled         *DockerCapabilityDisabled         `json:"disabled,omitempty"`
	Unprivileged     *DockerCapabilityUnprivileged     `json:"unprivileged,omitempty"`
	Privileged       *DockerCapabilityPrivileged       `json:"privileged,omitempty"`
	UnsafePrivileged *DockerCapabilityUnsafePrivileged `json:"unsafePrivileged,omitempty"`
}

// NewDockerCapabilityDisabled returns a DockerCapability with DinD disabled.
func NewDockerCapabilityDisabled() *DockerCapability {
	return &DockerCapability{Disabled: &DockerCapabilityDisabled{}}
}

// NewDockerCapabilityUnprivileged returns a DockerCapability for unprivileged DinD.
func NewDockerCapabilityUnprivileged() *DockerCapability {
	return &DockerCapability{Unprivileged: &DockerCapabilityUnprivileged{}}
}

// NewDockerCapabilityPrivileged returns a DockerCapability for VM-isolated privileged DinD.
func NewDockerCapabilityPrivileged() *DockerCapability {
	return &DockerCapability{Privileged: &DockerCapabilityPrivileged{}}
}

// NewDockerCapabilityUnsafePrivileged returns a DockerCapability for host-kernel privileged DinD.
func NewDockerCapabilityUnsafePrivileged() *DockerCapability {
	return &DockerCapability{UnsafePrivileged: &DockerCapabilityUnsafePrivileged{}}
}

// IsSet reports whether any oneof branch is configured.
func (c *DockerCapability) IsSet() bool {
	return c.Mode() != DockerModeUnset
}

// Mode returns the active DockerMode branch or DockerModeUnset when unset.
func (c *DockerCapability) Mode() DockerMode {
	if c == nil {
		return DockerModeUnset
	}

	switch {
	case c.Disabled != nil:
		return DockerModeDisabled
	case c.Unprivileged != nil:
		return DockerModeUnprivileged
	case c.Privileged != nil:
		return DockerModePrivileged
	case c.UnsafePrivileged != nil:
		return DockerModeUnsafePrivileged
	default:
		return DockerModeUnset
	}
}

// Validate enforces that at most one DockerCapability branch is set.
func (c *DockerCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return validateOneOf(fldPath,
		namedPresence{name: "disabled", present: c.Disabled != nil},
		namedPresence{name: "unprivileged", present: c.Unprivileged != nil},
		namedPresence{name: "privileged", present: c.Privileged != nil},
		namedPresence{name: "unsafePrivileged", present: c.UnsafePrivileged != nil},
	)
}

// SPIFFECapability lists the SPIFFE workload identity transports supported by a RuntimeClass.
type SPIFFECapability struct {
	// +listType=set
	Modes []SPIFFEMode `json:"modes,omitempty"`
}

// NewSPIFFECapability returns a SPIFFECapability advertising modes.
func NewSPIFFECapability(modes ...SPIFFEMode) *SPIFFECapability {
	return &SPIFFECapability{Modes: slices.Clone(modes)}
}

// Supports reports whether mode is present in c.Modes.
func (c *SPIFFECapability) Supports(mode SPIFFEMode) bool {
	return c != nil && slices.Contains(c.Modes, mode)
}

// Validate checks every mode in c.Modes and rejects duplicates.
func (c *SPIFFECapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return validateUniqueModes(fldPath.Child("modes"), c.Modes,
		SPIFFEModeCSI,
		SPIFFEModePodCertificate,
	)
}

// TrustCapability groups workload identity and trust capabilities.
type TrustCapability struct {
	SPIFFE *SPIFFECapability `json:"spiffe,omitempty"`
}

// Validate checks nested trust capability fields.
func (c *TrustCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return c.SPIFFE.Validate(fldPath.Child("spiffe"))
}

func (c *TrustCapability) applyOverride(src *TrustCapability) {
	if src.SPIFFE != nil {
		c.SPIFFE = src.SPIFFE.DeepCopy()
	}
}

// GPUMode identifies the active branch of a GPUCapability oneof union.
type GPUMode string

const (
	// GPUModeUnset indicates no GPUCapability branch is set.
	GPUModeUnset GPUMode = ""
	// GPUModeDisabled indicates GPUs are disabled.
	GPUModeDisabled GPUMode = "Disabled"
	// GPUModeHostDevice indicates host-device / CDI GPU injection.
	GPUModeHostDevice GPUMode = "HostDevice"
	// GPUModeNVProxy indicates gVisor nvproxy GPU pass-through.
	GPUModeNVProxy GPUMode = "NVProxy"
	// GPUModeVFIO indicates PCIe VFIO GPU pass-through.
	GPUModeVFIO GPUMode = "VFIO"
)

// GPUCapabilityDisabled indicates GPUs are not supported.
type GPUCapabilityDisabled struct{}

// GPUCapabilityHostDevice indicates host GPU device nodes/CDI injection (runc, Sysbox).
type GPUCapabilityHostDevice struct{}

// GPUCapabilityNVProxy indicates gVisor Sentry nvproxy CUDA compute pass-through.
type GPUCapabilityNVProxy struct{}

// GPUCapabilityVFIO indicates PCIe VFIO GPU pass-through into a guest VM (Kata).
type GPUCapabilityVFIO struct{}

// GPUCapability is a Protobuf oneof-compatible union describing how GPUs are
// exposed under a RuntimeClass. At most one field may be set.
// +kubebuilder:validation:XValidation:rule="[has(self.disabled), has(self.hostDevice), has(self.nvproxy), has(self.vfio)].filter(x, x).size() <= 1",message="at most one of disabled, hostDevice, nvproxy, vfio may be set"
type GPUCapability struct {
	Disabled   *GPUCapabilityDisabled   `json:"disabled,omitempty"`
	HostDevice *GPUCapabilityHostDevice `json:"hostDevice,omitempty"`
	NVProxy    *GPUCapabilityNVProxy    `json:"nvproxy,omitempty"`
	VFIO       *GPUCapabilityVFIO       `json:"vfio,omitempty"`
}

// NewGPUCapabilityDisabled returns a GPUCapability with GPU support disabled.
func NewGPUCapabilityDisabled() *GPUCapability {
	return &GPUCapability{Disabled: &GPUCapabilityDisabled{}}
}

// NewGPUCapabilityHostDevice returns a GPUCapability for host-device / CDI GPU injection.
func NewGPUCapabilityHostDevice() *GPUCapability {
	return &GPUCapability{HostDevice: &GPUCapabilityHostDevice{}}
}

// NewGPUCapabilityNVProxy returns a GPUCapability for gVisor nvproxy GPU pass-through.
func NewGPUCapabilityNVProxy() *GPUCapability {
	return &GPUCapability{NVProxy: &GPUCapabilityNVProxy{}}
}

// NewGPUCapabilityVFIO returns a GPUCapability for VFIO GPU pass-through.
func NewGPUCapabilityVFIO() *GPUCapability {
	return &GPUCapability{VFIO: &GPUCapabilityVFIO{}}
}

// IsSet reports whether any oneof branch is configured.
func (c *GPUCapability) IsSet() bool {
	return c.Mode() != GPUModeUnset
}

// Mode returns the active GPUMode branch or GPUModeUnset when unset.
func (c *GPUCapability) Mode() GPUMode {
	if c == nil {
		return GPUModeUnset
	}

	switch {
	case c.Disabled != nil:
		return GPUModeDisabled
	case c.HostDevice != nil:
		return GPUModeHostDevice
	case c.NVProxy != nil:
		return GPUModeNVProxy
	case c.VFIO != nil:
		return GPUModeVFIO
	default:
		return GPUModeUnset
	}
}

// Validate enforces that at most one GPUCapability branch is set.
func (c *GPUCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return validateOneOf(fldPath,
		namedPresence{name: "disabled", present: c.Disabled != nil},
		namedPresence{name: "hostDevice", present: c.HostDevice != nil},
		namedPresence{name: "nvproxy", present: c.NVProxy != nil},
		namedPresence{name: "vfio", present: c.VFIO != nil},
	)
}

// ResizeMode identifies the active branch of a ResourceResizeBehavior oneof union.
type ResizeMode string

const (
	// ResizeModeUnset indicates no ResourceResizeBehavior branch is set.
	ResizeModeUnset ResizeMode = ""
	// ResizeModeInPlace indicates in-place pods/resize is supported.
	ResizeModeInPlace ResizeMode = "InPlace"
	// ResizeModeRebuild indicates Pod replacement is required to resize.
	ResizeModeRebuild ResizeMode = "Rebuild"
)

// ResourceResizeBehaviorInPlace applies resource updates in place via pods/resize.
type ResourceResizeBehaviorInPlace struct{}

// ResourceResizeBehaviorRebuild requires replacing the Pod to apply resource updates.
type ResourceResizeBehaviorRebuild struct{}

// ResourceResizeBehavior is a Protobuf oneof-compatible union describing how a
// compute resource handles resize requests. At most one field may be set.
// +kubebuilder:validation:XValidation:rule="[has(self.inPlace), has(self.rebuild)].filter(x, x).size() <= 1",message="at most one of inPlace, rebuild may be set"
type ResourceResizeBehavior struct {
	InPlace *ResourceResizeBehaviorInPlace `json:"inPlace,omitempty"`
	Rebuild *ResourceResizeBehaviorRebuild `json:"rebuild,omitempty"`
}

// NewResourceResizeBehaviorInPlace returns a ResourceResizeBehavior for in-place pods/resize.
func NewResourceResizeBehaviorInPlace() *ResourceResizeBehavior {
	return &ResourceResizeBehavior{InPlace: &ResourceResizeBehaviorInPlace{}}
}

// NewResourceResizeBehaviorRebuild returns a ResourceResizeBehavior requiring Pod replacement.
func NewResourceResizeBehaviorRebuild() *ResourceResizeBehavior {
	return &ResourceResizeBehavior{Rebuild: &ResourceResizeBehaviorRebuild{}}
}

// IsSet reports whether any oneof branch is configured.
func (b *ResourceResizeBehavior) IsSet() bool {
	return b.Mode() != ResizeModeUnset
}

// Mode returns the active ResizeMode branch or ResizeModeUnset when unset.
func (b *ResourceResizeBehavior) Mode() ResizeMode {
	if b == nil {
		return ResizeModeUnset
	}

	switch {
	case b.InPlace != nil:
		return ResizeModeInPlace
	case b.Rebuild != nil:
		return ResizeModeRebuild
	default:
		return ResizeModeUnset
	}
}

// IsInPlace reports whether this resize behavior supports in-place pods/resize.
func (b *ResourceResizeBehavior) IsInPlace() bool {
	return b.Mode() == ResizeModeInPlace
}

// Validate enforces that at most one ResourceResizeBehavior branch is set.
func (b *ResourceResizeBehavior) Validate(fldPath *field.Path) field.ErrorList {
	if b == nil {
		return nil
	}

	return validateOneOf(fldPath,
		namedPresence{name: "inPlace", present: b.InPlace != nil},
		namedPresence{name: "rebuild", present: b.Rebuild != nil},
	)
}

// ResourceResizeCapability wraps the resizeBehavior union for a compute resource.
type ResourceResizeCapability struct {
	ResizeBehavior *ResourceResizeBehavior `json:"resizeBehavior,omitempty"`
}

// Validate checks ResizeBehavior.
func (c *ResourceResizeCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return c.ResizeBehavior.Validate(fldPath.Child("resizeBehavior"))
}

// ResourcesCapability groups GPU, CPU, and memory capabilities.
type ResourcesCapability struct {
	GPU    *GPUCapability            `json:"gpu,omitempty"`
	CPU    *ResourceResizeCapability `json:"cpu,omitempty"`
	Memory *ResourceResizeCapability `json:"memory,omitempty"`
}

// SupportsInPlaceResize reports whether both CPU and memory support in-place pods/resize.
func (c *ResourcesCapability) SupportsInPlaceResize() bool {
	if c == nil || c.CPU == nil || c.Memory == nil {
		return false
	}

	return c.CPU.ResizeBehavior.IsInPlace() && c.Memory.ResizeBehavior.IsInPlace()
}

// Validate checks nested GPU, CPU, and memory capability fields.
func (c *ResourcesCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	errs := make(field.ErrorList, 0, 3)

	errs = append(errs, c.GPU.Validate(fldPath.Child("gpu"))...)
	errs = append(errs, c.CPU.Validate(fldPath.Child("cpu"))...)
	errs = append(errs, c.Memory.Validate(fldPath.Child("memory"))...)

	return errs
}

func (c *ResourcesCapability) applyOverride(src *ResourcesCapability) {
	overrideUnion(&c.GPU, src.GPU)

	if src.CPU != nil && src.CPU.ResizeBehavior.IsSet() {
		c.CPU = src.CPU.DeepCopy()
	}

	if src.Memory != nil && src.Memory.ResizeBehavior.IsSet() {
		c.Memory = src.Memory.DeepCopy()
	}
}

// ToggleCapability represents an optional boolean capability toggle.
type ToggleCapability struct {
	Supported *bool `json:"supported,omitempty"`
}

// NewToggleCapability returns a ToggleCapability with Supported set to supported.
func NewToggleCapability(supported bool) *ToggleCapability {
	return &ToggleCapability{Supported: lo.ToPtr(supported)}
}

// IsSupported reports whether Supported is explicitly true.
func (c *ToggleCapability) IsSupported() bool {
	return c != nil && lo.FromPtr(c.Supported)
}

// StorageVolumeCapability lists supported Kubernetes PersistentVolumeModes.
type StorageVolumeCapability struct {
	// +listType=set
	// +kubebuilder:validation:items:Enum=Filesystem;Block
	Modes []corev1.PersistentVolumeMode `json:"modes,omitempty"`
}

// NewStorageVolumeCapability returns a StorageVolumeCapability advertising modes.
func NewStorageVolumeCapability(modes ...corev1.PersistentVolumeMode) *StorageVolumeCapability {
	return &StorageVolumeCapability{Modes: slices.Clone(modes)}
}

// Supports reports whether mode is present in c.Modes.
func (c *StorageVolumeCapability) Supports(mode corev1.PersistentVolumeMode) bool {
	return c != nil && slices.Contains(c.Modes, mode)
}

// SelectFallback returns a supported PersistentVolumeMode for callers falling
// back from an unsupported default: Filesystem when supported, otherwise the
// first advertised mode, or empty string when no modes are declared.
func (c *StorageVolumeCapability) SelectFallback() (corev1.PersistentVolumeMode, bool) {
	if c == nil || len(c.Modes) == 0 {
		return "", false
	}

	if slices.Contains(c.Modes, corev1.PersistentVolumeFilesystem) {
		return corev1.PersistentVolumeFilesystem, true
	}

	return c.Modes[0], true
}

// Validate checks every PersistentVolumeMode in c.Modes and rejects duplicates.
func (c *StorageVolumeCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return validateUniqueModes(fldPath.Child("modes"), c.Modes,
		corev1.PersistentVolumeFilesystem,
		corev1.PersistentVolumeBlock,
	)
}

// StorageCapability groups PersistentVolume and LXCFS capabilities.
type StorageCapability struct {
	Volume *StorageVolumeCapability `json:"volume,omitempty"`
	LXCFS  *ToggleCapability        `json:"lxcfs,omitempty"`
}

// Validate checks nested storage capability fields.
func (c *StorageCapability) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	return c.Volume.Validate(fldPath.Child("volume"))
}

func (c *StorageCapability) applyOverride(src *StorageCapability) {
	if src.Volume != nil {
		c.Volume = src.Volume.DeepCopy()
	}

	if src.LXCFS != nil && src.LXCFS.Supported != nil {
		c.LXCFS = src.LXCFS.DeepCopy()
	}
}

// Capabilities describes what kernel, storage, device, and identity features a
// RuntimeClass supports.
type Capabilities struct {
	Docker    *DockerCapability    `json:"docker,omitempty"`
	Trust     *TrustCapability     `json:"trust,omitempty"`
	Resources *ResourcesCapability `json:"resources,omitempty"`
	Storage   *StorageCapability   `json:"storage,omitempty"`
}

// Validate checks every configured capability group under fldPath.
func (c *Capabilities) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	errs := make(field.ErrorList, 0, 4)

	errs = append(errs, c.Docker.Validate(fldPath.Child("docker"))...)
	errs = append(errs, c.Trust.Validate(fldPath.Child("trust"))...)
	errs = append(errs, c.Resources.Validate(fldPath.Child("resources"))...)
	errs = append(errs, c.Storage.Validate(fldPath.Child("storage"))...)

	return errs
}

func (c *Capabilities) applyOverride(src *Capabilities) {
	overrideUnion(&c.Docker, src.Docker)
	mergeSub(&c.Trust, src.Trust, (*TrustCapability).applyOverride)
	mergeSub(&c.Resources, src.Resources, (*ResourcesCapability).applyOverride)
	mergeSub(&c.Storage, src.Storage, (*StorageCapability).applyOverride)
}

type settableUnion[T any] interface {
	IsSet() bool
	DeepCopy() T
}

func overrideUnion[T settableUnion[T]](dst *T, src T) {
	if src.IsSet() {
		*dst = src.DeepCopy()
	}
}

func mergeSub[T any](dst **T, src *T, apply func(*T, *T)) {
	if src == nil {
		return
	}

	if *dst == nil {
		*dst = new(T)
	}

	apply(*dst, src)
}

type namedPresence struct {
	name    string
	present bool
}

func validateOneOf(fldPath *field.Path, branches ...namedPresence) field.ErrorList {
	set := lo.FilterMap(branches, func(branch namedPresence, _ int) (string, bool) {
		return branch.name, branch.present
	})
	if len(set) <= 1 {
		return nil
	}

	all := lo.Map(branches, func(branch namedPresence, _ int) string {
		return branch.name
	})

	return field.ErrorList{
		field.Invalid(
			fldPath,
			strings.Join(set, ", "),
			"at most one of "+strings.Join(all, ", ")+" may be set",
		),
	}
}

func validateUniqueModes[T ~string](fldPath *field.Path, modes []T, allowed ...T) field.ErrorList {
	var errs field.ErrorList

	allowedStrs := lo.Map(allowed, func(item T, _ int) string {
		return string(item)
	})
	seen := make(map[T]struct{}, len(modes))

	for i, mode := range modes {
		modePath := fldPath.Index(i)
		if !slices.Contains(allowed, mode) {
			errs = append(errs, field.NotSupported(modePath, string(mode), allowedStrs))
		}

		if _, exists := seen[mode]; exists {
			errs = append(errs, field.Duplicate(modePath, string(mode)))
		}

		seen[mode] = struct{}{}
	}

	return errs
}
