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

package runtimedef

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// PodRequirements describes Pod-level security and scheduling requirements
// dictated by a RuntimeClass using native Kubernetes corev1 field names and types.
type PodRequirements struct {
	HostUsers    *bool               `json:"hostUsers,omitempty"`
	NodeSelector map[string]string   `json:"nodeSelector,omitempty"`
	Affinity     *corev1.Affinity    `json:"affinity,omitempty"`
	Tolerations  []corev1.Toleration `json:"tolerations,omitempty"`
}

// Definition is the Protobuf-compatible Pod-requirement and capability contract
// of a RuntimeClass. The same type represents both a resolved definition and a
// partial rule override (absent sub-messages inherit from the base definition).
type Definition struct {
	Pod          *PodRequirements `json:"pod,omitempty"`
	Capabilities *Capabilities    `json:"capabilities,omitempty"`
}

// Validate validates all configured capability fields under fldPath.
// Pod scheduling fields use native corev1 types validated by the Kubernetes API server.
func (d *Definition) Validate(fldPath *field.Path) field.ErrorList {
	if d == nil {
		return nil
	}

	return d.Capabilities.Validate(fldPath.Child("capabilities"))
}

// DockerMode returns the active DockerMode or DockerModeUnset when unset.
func (d *Definition) DockerMode() DockerMode {
	if d == nil || d.Capabilities == nil {
		return DockerModeUnset
	}

	return d.Capabilities.Docker.Mode()
}

// GPUMode returns the active GPUMode or GPUModeUnset when unset.
func (d *Definition) GPUMode() GPUMode {
	if d == nil || d.Capabilities == nil || d.Capabilities.Resources == nil {
		return GPUModeUnset
	}

	return d.Capabilities.Resources.GPU.Mode()
}

// SupportsVolumeMode reports whether the resolved Definition supports mode.
func (d *Definition) SupportsVolumeMode(mode corev1.PersistentVolumeMode) bool {
	return d != nil && d.Capabilities != nil && d.Capabilities.Storage != nil && d.Capabilities.Storage.Volume.Supports(mode)
}

// SelectFallbackVolumeMode returns a supported PersistentVolumeMode when an
// inherited default is not supported by d: Filesystem when supported,
// otherwise the first advertised mode. Returns false when no modes are declared.
func (d *Definition) SelectFallbackVolumeMode() (corev1.PersistentVolumeMode, bool) {
	if d == nil || d.Capabilities == nil || d.Capabilities.Storage == nil {
		return "", false
	}

	return d.Capabilities.Storage.Volume.SelectFallback()
}

// SupportsSPIFFEMode reports whether the resolved Definition supports mode.
func (d *Definition) SupportsSPIFFEMode(mode SPIFFEMode) bool {
	return d != nil && d.Capabilities != nil && d.Capabilities.Trust != nil && d.Capabilities.Trust.SPIFFE.Supports(mode)
}

// SupportsInPlaceResize reports whether both CPU and memory support in-place resize.
func (d *Definition) SupportsInPlaceResize() bool {
	return d != nil && d.Capabilities != nil && d.Capabilities.Resources.SupportsInPlaceResize()
}

// LXCFSSupported reports whether LXCFS bind mounts are supported.
func (d *Definition) LXCFSSupported() bool {
	return d != nil && d.Capabilities != nil && d.Capabilities.Storage != nil && d.Capabilities.Storage.LXCFS.IsSupported()
}

// HotMountSupported reports whether Worktree hot mounts are supported.
func (d *Definition) HotMountSupported() bool {
	return d != nil && d.Capabilities != nil && d.Capabilities.Storage != nil && d.Capabilities.Storage.HotMount.IsSupported()
}

// ApplyOverride returns a deep-copied Definition with all configured fields from
// override applied on top of d. Setting a oneof union replaces that entire union.
func (d *Definition) ApplyOverride(override Definition) Definition {
	var out Definition
	if d != nil {
		out = *d.DeepCopy()
	}

	mergeSub(&out.Pod, override.Pod, (*PodRequirements).applyOverride)
	mergeSub(&out.Capabilities, override.Capabilities, (*Capabilities).applyOverride)

	return out
}

// Empty scheduling collections inherit the base. Non-empty ones replace it.
func (p *PodRequirements) applyOverride(src *PodRequirements) {
	copied := src.DeepCopy()

	if copied.HostUsers != nil {
		p.HostUsers = copied.HostUsers
	}

	if len(copied.NodeSelector) > 0 {
		p.NodeSelector = copied.NodeSelector
	}

	if copied.Affinity != nil {
		p.Affinity = copied.Affinity
	}

	if len(copied.Tolerations) > 0 {
		p.Tolerations = copied.Tolerations
	}
}

func (c *Capabilities) applyOverride(src *Capabilities) {
	overrideUnion(&c.Docker, src.Docker)
	mergeSub(&c.Trust, src.Trust, (*TrustCapability).applyOverride)
	mergeSub(&c.Resources, src.Resources, (*ResourcesCapability).applyOverride)
	mergeSub(&c.Storage, src.Storage, (*StorageCapability).applyOverride)
}

func (c *TrustCapability) applyOverride(src *TrustCapability) {
	if src.SPIFFE != nil {
		c.SPIFFE = src.SPIFFE.DeepCopy()
	}
}

func (c *ResourcesCapability) applyOverride(src *ResourcesCapability) {
	overrideUnion(&c.GPU, src.GPU)
	overrideUnion(&c.CPU, src.CPU)
	overrideUnion(&c.Memory, src.Memory)
}

func (c *StorageCapability) applyOverride(src *StorageCapability) {
	if src.Volume != nil {
		c.Volume = src.Volume.DeepCopy()
	}

	if src.LXCFS != nil && src.LXCFS.Supported != nil {
		c.LXCFS = src.LXCFS.DeepCopy()
	}

	if src.HotMount != nil && src.HotMount.Supported != nil {
		c.HotMount = src.HotMount.DeepCopy()
	}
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
