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

// Package devicedef defines virtual and physical Device driver configurations,
// native endpoint declarations, OCI ImageVolume asset descriptors, and form
// factor metadata using Protobuf oneof-compatible discriminated unions.
// +kubebuilder:object:generate=true
package devicedef

import (
	"errors"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// ErrDriverMismatch is returned by DriverConfig.ApplyOverride when the override
// selects a different driver branch than the base DeviceDefinition.
var ErrDriverMismatch = errors.New("driver override kind does not match base driver")

// DriverKind identifies the active branch of a DriverConfig oneof union.
// +kubebuilder:validation:Enum="";x86Sim;peachSim;android;qemu;external
type DriverKind string

const (
	DriverKindUnset    DriverKind = ""
	DriverKindX86Sim   DriverKind = "x86Sim"
	DriverKindPeachSim DriverKind = "peachSim"
	DriverKindAndroid  DriverKind = "android"
	DriverKindQEMU     DriverKind = "qemu"
	DriverKindExternal DriverKind = "external"
)

// Fidelity selects rendering quality for graphics-accelerated simulator drivers.
// +kubebuilder:validation:Enum=Fast;High
type Fidelity string

const (
	FidelityFast Fidelity = "Fast"
	FidelityHigh Fidelity = "High"
)

// X86SimDriverConfig configures the rootless, KVM-free Apple iOS x86sim driver.
type X86SimDriverConfig struct {
	// Model is the exact x86sim device model name passed to `x86sim device create --model`
	// (for example "iPhone Duo" or "iPhone 17"). Falls back to DeviceDefinition.spec.model when omitted.
	// +optional
	Model string `json:"model,omitempty"`

	// RuntimeBuild is the simulator runtime build identifier passed to `x86sim runtime fetch`
	// (for example "24B91016s"). Falls back to DeviceDefinition.spec.os.build when omitted.
	// +optional
	RuntimeBuild string `json:"runtimeBuild,omitempty"`

	// Fidelity selects Fast or High rendering quality.
	// +kubebuilder:default=Fast
	// +optional
	Fidelity Fidelity `json:"fidelity,omitempty"`

	// DisplayPort is the in-Pod port serving x86sim's native display/input stream (default 7380).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	DisplayPort int32 `json:"displayPort,omitempty"`

	// NonRoot enforces unprivileged execution (X86SIM_DARLING_MODE=nonroot). Defaults to true.
	// +optional
	NonRoot *bool `json:"nonRoot,omitempty"`
}

// PeachSimDriverConfig configures the PeachSim iOS simulator driver.
type PeachSimDriverConfig struct {
	// Fidelity selects Fast or High rendering quality.
	// +kubebuilder:default=Fast
	// +optional
	Fidelity Fidelity `json:"fidelity,omitempty"`
}

// AndroidDriverConfig configures an Android emulator driver.
type AndroidDriverConfig struct {
	// RequireKVM specifies whether the runtime Pod requires /dev/kvm acceleration. Defaults to true.
	// +optional
	RequireKVM *bool `json:"requireKvm,omitempty"`

	// AVDProfile names the Android Virtual Device hardware profile.
	// +optional
	AVDProfile string `json:"avdProfile,omitempty"`

	// ADBPort is the in-Pod ADB TCP port (default 5555).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	ADBPort int32 `json:"adbPort,omitempty"`
}

// QEMUDriverConfig configures a QEMU virtual machine driver (for example LinuxVM or RaspberryPi).
type QEMUDriverConfig struct {
	// RequireKVM specifies whether the runtime Pod requires /dev/kvm acceleration. Defaults to true.
	// +optional
	RequireKVM *bool `json:"requireKvm,omitempty"`

	// Machine selects the QEMU machine type (for example "q35" or "raspi4b").
	// +optional
	Machine string `json:"machine,omitempty"`

	// VNCPort is the in-Pod VNC/RFB port (default 5900).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	VNCPort int32 `json:"vncPort,omitempty"`
}

// ExternalDriverConfig references an externally managed physical or remote device.
type ExternalDriverConfig struct {
	// Address is the host:port or URI of the externally managed device.
	// +optional
	Address string `json:"address,omitempty"`
}

// DriverConfig is a Protobuf oneof-compatible discriminated union selecting the
// execution backend for a Device. Exactly one branch MUST be set on
// DeviceDefinition; at most one branch MAY be set on Device.spec.driverOverride.
type DriverConfig struct {
	// X86Sim configures the rootless, KVM-free Apple iOS x86sim backend.
	// +optional
	X86Sim *X86SimDriverConfig `json:"x86Sim,omitempty"`

	// PeachSim configures the PeachSim iOS simulator backend.
	// +optional
	PeachSim *PeachSimDriverConfig `json:"peachSim,omitempty"`

	// Android configures an Android emulator backend.
	// +optional
	Android *AndroidDriverConfig `json:"android,omitempty"`

	// QEMU configures a QEMU virtual machine backend.
	// +optional
	QEMU *QEMUDriverConfig `json:"qemu,omitempty"`

	// External references an externally managed device.
	// +optional
	External *ExternalDriverConfig `json:"external,omitempty"`
}

// Kind returns the active DriverKind, or DriverKindUnset when zero or multiple
// branches are set.
func (c *DriverConfig) Kind() DriverKind {
	if c == nil {
		return DriverKindUnset
	}

	kinds := c.activeKinds()
	if len(kinds) != 1 {
		return DriverKindUnset
	}

	return kinds[0]
}

// Validate checks that at most one oneof branch is set and validates its fields.
func (c *DriverConfig) Validate(fldPath *field.Path) field.ErrorList {
	if c == nil {
		return nil
	}

	var errs field.ErrorList

	kinds := c.activeKinds()
	if len(kinds) > 1 {
		names := lo.Map(kinds, func(k DriverKind, _ int) string { return string(k) })

		errs = append(errs, field.Invalid(
			fldPath,
			strings.Join(names, ","),
			"at most one driver branch may be set",
		))

		return errs
	}

	if c.X86Sim != nil {
		errs = append(errs, validateOptionalPort(fldPath.Child("x86Sim", "displayPort"), c.X86Sim.DisplayPort)...)
		errs = append(errs, validateOptionalFidelity(fldPath.Child("x86Sim", "fidelity"), c.X86Sim.Fidelity)...)
	}

	if c.PeachSim != nil {
		errs = append(errs, validateOptionalFidelity(fldPath.Child("peachSim", "fidelity"), c.PeachSim.Fidelity)...)
	}

	if c.Android != nil {
		errs = append(errs, validateOptionalPort(fldPath.Child("android", "adbPort"), c.Android.ADBPort)...)
	}

	if c.QEMU != nil {
		errs = append(errs, validateOptionalPort(fldPath.Child("qemu", "vncPort"), c.QEMU.VNCPort)...)
	}

	return errs
}

// ValidateRequired checks that exactly one oneof branch is set and valid.
func (c *DriverConfig) ValidateRequired(fldPath *field.Path) field.ErrorList {
	if c == nil || len(c.activeKinds()) == 0 {
		return field.ErrorList{
			field.Required(fldPath, "exactly one driver branch must be set"),
		}
	}

	return c.Validate(fldPath)
}

// ApplyOverride merges non-zero/non-nil fields from override onto a deep copy
// of c. It returns ErrDriverMismatch when override selects a different driver
// kind than c.
func (c *DriverConfig) ApplyOverride(override *DriverConfig) (DriverConfig, error) {
	var out DriverConfig
	if c != nil {
		out = *c.DeepCopy()
	}

	if override == nil || len(override.activeKinds()) == 0 {
		return out, nil
	}

	baseKind := out.Kind()
	overrideKind := override.Kind()
	if overrideKind == DriverKindUnset || baseKind != overrideKind {
		return DriverConfig{}, fmt.Errorf("%w: base=%q override=%q", ErrDriverMismatch, baseKind, overrideKind)
	}

	overrideCopy := override.DeepCopy()

	switch baseKind {
	case DriverKindX86Sim:
		if overrideCopy.X86Sim.Model != "" {
			out.X86Sim.Model = overrideCopy.X86Sim.Model
		}

		if overrideCopy.X86Sim.RuntimeBuild != "" {
			out.X86Sim.RuntimeBuild = overrideCopy.X86Sim.RuntimeBuild
		}

		if overrideCopy.X86Sim.Fidelity != "" {
			out.X86Sim.Fidelity = overrideCopy.X86Sim.Fidelity
		}

		if overrideCopy.X86Sim.DisplayPort != 0 {
			out.X86Sim.DisplayPort = overrideCopy.X86Sim.DisplayPort
		}

		if overrideCopy.X86Sim.NonRoot != nil {
			out.X86Sim.NonRoot = overrideCopy.X86Sim.NonRoot
		}
	case DriverKindPeachSim:
		if overrideCopy.PeachSim.Fidelity != "" {
			out.PeachSim.Fidelity = overrideCopy.PeachSim.Fidelity
		}
	case DriverKindAndroid:
		if overrideCopy.Android.RequireKVM != nil {
			out.Android.RequireKVM = overrideCopy.Android.RequireKVM
		}

		if overrideCopy.Android.AVDProfile != "" {
			out.Android.AVDProfile = overrideCopy.Android.AVDProfile
		}

		if overrideCopy.Android.ADBPort != 0 {
			out.Android.ADBPort = overrideCopy.Android.ADBPort
		}
	case DriverKindQEMU:
		if overrideCopy.QEMU.RequireKVM != nil {
			out.QEMU.RequireKVM = overrideCopy.QEMU.RequireKVM
		}

		if overrideCopy.QEMU.Machine != "" {
			out.QEMU.Machine = overrideCopy.QEMU.Machine
		}

		if overrideCopy.QEMU.VNCPort != 0 {
			out.QEMU.VNCPort = overrideCopy.QEMU.VNCPort
		}
	case DriverKindExternal:
		if overrideCopy.External.Address != "" {
			out.External.Address = overrideCopy.External.Address
		}
	case DriverKindUnset:
		return DriverConfig{}, fmt.Errorf("%w: base driver is unset", ErrDriverMismatch)
	}

	return out, nil
}

func (c *DriverConfig) activeKinds() []DriverKind {
	var kinds []DriverKind
	if c.X86Sim != nil {
		kinds = append(kinds, DriverKindX86Sim)
	}

	if c.PeachSim != nil {
		kinds = append(kinds, DriverKindPeachSim)
	}

	if c.Android != nil {
		kinds = append(kinds, DriverKindAndroid)
	}

	if c.QEMU != nil {
		kinds = append(kinds, DriverKindQEMU)
	}

	if c.External != nil {
		kinds = append(kinds, DriverKindExternal)
	}

	return kinds
}

func validateOptionalPort(fldPath *field.Path, port int32) field.ErrorList {
	if port == 0 {
		return nil
	}

	if port < 1 || port > 65535 {
		return field.ErrorList{
			field.Invalid(fldPath, port, "port must be between 1 and 65535"),
		}
	}

	return nil
}

func validateOptionalFidelity(fldPath *field.Path, f Fidelity) field.ErrorList {
	if f == "" || f == FidelityFast || f == FidelityHigh {
		return nil
	}

	return field.ErrorList{
		field.NotSupported(fldPath, f, []string{
			string(FidelityFast),
			string(FidelityHigh),
		}),
	}
}
