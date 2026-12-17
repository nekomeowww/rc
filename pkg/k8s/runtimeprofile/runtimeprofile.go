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

// Package runtimeprofile describes Kubernetes RuntimeClass capability profiles
// (runc, gVisor, Sysbox, Kata Containers) and resolves ordered, declarative
// policy rules into an effective Profile.
package runtimeprofile

import (
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/utils/ptr"
)

// DinDMode describes how Docker-in-Docker is supported by a RuntimeClass.
type DinDMode string

const (
	// DinDModeNone indicates Docker-in-Docker is not supported.
	DinDModeNone DinDMode = "None"
	// DinDModeUnprivileged indicates unprivileged DinD via user namespaces (e.g. Sysbox).
	DinDModeUnprivileged DinDMode = "Unprivileged"
	// DinDModePrivileged indicates privileged DinD inside a VM-isolated runtime (e.g. Kata).
	DinDModePrivileged DinDMode = "Privileged"
	// DinDModeUnsafePrivileged indicates privileged DinD on the host kernel (opt-in only).
	DinDModeUnsafePrivileged DinDMode = "UnsafePrivileged"
)

// GPUMode describes how GPUs are exposed to containers under a RuntimeClass.
type GPUMode string

const (
	// GPUModeNone indicates GPUs are not supported.
	GPUModeNone GPUMode = "None"
	// GPUModeHostDevice indicates host GPU device nodes/CDI injection (runc, Sysbox).
	GPUModeHostDevice GPUMode = "HostDevice"
	// GPUModeNVProxy indicates gVisor Sentry nvproxy CUDA compute pass-through.
	GPUModeNVProxy GPUMode = "NVProxy"
	// GPUModeVFIO indicates PCIe VFIO GPU pass-through into a guest VM (Kata).
	GPUModeVFIO GPUMode = "VFIO"
)

// SPIFFETransport describes which SPIFFE workload identity transports work under a RuntimeClass.
type SPIFFETransport string

const (
	// SPIFFETransportCSIOrPCR supports both SPIFFE CSI driver mounts and PodCertificateRequest.
	SPIFFETransportCSIOrPCR SPIFFETransport = "CSIOrPCR"
	// SPIFFETransportPCROnly requires PodCertificateRequest (e.g. VM runtimes where host CSI sockets cannot cross the VM boundary).
	SPIFFETransportPCROnly SPIFFETransport = "PCROnly"
)

// Profile describes the resolved capabilities and Pod placement defaults of a RuntimeClass.
type Profile struct {
	HostUsers       *bool
	DinD            DinDMode
	BlockVolumes    bool
	InPlaceResize   bool
	GPU             GPUMode
	SPIFFETransport SPIFFETransport
	LXCFS           bool
	NodeSelector    map[string]string
	Tolerations     []corev1.Toleration
}

// Matcher selects which RuntimeClasses a Rule applies to.
// A RuntimeClass matches if any configured selector matches (OR semantics).
type Matcher struct {
	// DefaultRuntime matches workloads with no RuntimeClassName set.
	DefaultRuntime bool `json:"defaultRuntime,omitempty"`
	// RuntimeClasses matches exact RuntimeClass names (e.g. "kata-clh-runtime-rs").
	RuntimeClasses []string `json:"runtimeClasses,omitempty"`
	// Prefixes matches RuntimeClass names starting with any listed prefix (e.g. "kata-", "sysbox-").
	Prefixes []string `json:"prefixes,omitempty"`
}

// Matches reports whether runtimeClassName satisfies m.
func (m Matcher) Matches(runtimeClassName string) bool {
	className := strings.TrimSpace(runtimeClassName)
	if className == "" {
		return m.DefaultRuntime
	}

	if slices.Contains(m.RuntimeClasses, className) {
		return true
	}

	for _, prefix := range m.Prefixes {
		if prefix != "" && strings.HasPrefix(className, prefix) {
			return true
		}
	}

	return false
}

// IsEmpty reports whether m specifies no match conditions.
func (m Matcher) IsEmpty() bool {
	return !m.DefaultRuntime && len(m.RuntimeClasses) == 0 && len(m.Prefixes) == 0
}

// Validate checks that m defines at least one non-empty selector.
func (m Matcher) Validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if m.IsEmpty() {
		errs = append(errs, field.Required(fldPath, "at least one of defaultRuntime, runtimeClasses, or prefixes must be set"))
	}

	for i, name := range m.RuntimeClasses {
		if strings.TrimSpace(name) == "" {
			errs = append(errs, field.Invalid(fldPath.Child("runtimeClasses").Index(i), name, "must not be empty"))
		}
	}

	for i, prefix := range m.Prefixes {
		if strings.TrimSpace(prefix) == "" {
			errs = append(errs, field.Invalid(fldPath.Child("prefixes").Index(i), prefix, "must not be empty"))
		}
	}

	return errs
}

// Clone returns a deep copy of m.
func (m Matcher) Clone() Matcher {
	return Matcher{
		DefaultRuntime: m.DefaultRuntime,
		RuntimeClasses: slices.Clone(m.RuntimeClasses),
		Prefixes:       slices.Clone(m.Prefixes),
	}
}

// Override selectively overrides fields of a built-in Profile.
type Override struct {
	HostUsers       *bool               `json:"hostUsers,omitempty"`
	DinD            DinDMode            `json:"dind,omitempty"`
	BlockVolumes    *bool               `json:"blockVolumes,omitempty"`
	InPlaceResize   *bool               `json:"inPlaceResize,omitempty"`
	GPU             GPUMode             `json:"gpu,omitempty"`
	SPIFFETransport SPIFFETransport     `json:"spiffeTransport,omitempty"`
	LXCFS           *bool               `json:"lxcfs,omitempty"`
	NodeSelector    map[string]string   `json:"nodeSelector,omitempty"`
	Tolerations     []corev1.Toleration `json:"tolerations,omitempty"`
}

// Rule is a named, ordered profile override rule evaluated top-to-bottom.
// Later matching rules override fields set by earlier matching rules.
type Rule struct {
	Override

	Name  string  `json:"name"`
	Match Matcher `json:"match"`
}

// Validate checks the rule name, matcher, and override enum values.
func (r Rule) Validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if strings.TrimSpace(r.Name) == "" {
		errs = append(errs, field.Required(fldPath.Child("name"), "rule name is required"))
	}

	errs = append(errs, r.Match.Validate(fldPath.Child("match"))...)
	errs = append(errs, r.Override.Validate(fldPath)...)

	return errs
}

// Clone returns a deep copy of r.
func (r Rule) Clone() Rule {
	return Rule{
		Name:     r.Name,
		Match:    r.Match.Clone(),
		Override: r.Override.Clone(),
	}
}

// Resolve returns the effective Profile for runtimeClassName by starting from
// ResolveDefault(runtimeClassName) and applying matching rules in declaration order.
func Resolve(runtimeClassName string, rules []Rule) Profile {
	base := ResolveDefault(runtimeClassName)

	for i := range rules {
		if rules[i].Match.Matches(runtimeClassName) {
			base = base.ApplyOverride(rules[i].Override)
		}
	}

	return base
}

// ResolveDefault infers the built-in capability Profile for runtimeClassName.
//
// Reference:
//   - Sysbox user-namespace isolation & unprivileged DinD: https://github.com/nestybox/sysbox/blob/v0.6.7/docs/user-guide/k8s.md
//   - Kata Containers VFIO GPU passthrough & VM isolation: https://github.com/kata-containers/kata-containers/blob/3.16.0/docs/how-to/how-to-use-k8s-with-kata-containers.md
//   - gVisor nvproxy GPU support: https://gvisor.dev/docs/user_guide/gpu/
func ResolveDefault(runtimeClassName string) Profile {
	className := strings.ToLower(strings.TrimSpace(runtimeClassName))

	switch {
	case strings.HasPrefix(className, "sysbox"):
		return Profile{
			HostUsers:       ptr.To(false),
			DinD:            DinDModeUnprivileged,
			BlockVolumes:    false,
			InPlaceResize:   false,
			GPU:             GPUModeHostDevice,
			SPIFFETransport: SPIFFETransportCSIOrPCR,
			LXCFS:           false,
		}
	case strings.HasPrefix(className, "kata"):
		return Profile{
			DinD:            DinDModePrivileged,
			BlockVolumes:    true,
			InPlaceResize:   false,
			GPU:             GPUModeVFIO,
			SPIFFETransport: SPIFFETransportPCROnly,
			LXCFS:           false,
		}
	case strings.HasPrefix(className, "gvisor") || strings.HasPrefix(className, "runsc"):
		return Profile{
			DinD:            DinDModeNone,
			BlockVolumes:    true,
			InPlaceResize:   false,
			GPU:             GPUModeNVProxy,
			SPIFFETransport: SPIFFETransportCSIOrPCR,
			LXCFS:           false,
		}
	default:
		return Profile{
			DinD:            DinDModeUnsafePrivileged,
			BlockVolumes:    true,
			InPlaceResize:   true,
			GPU:             GPUModeHostDevice,
			SPIFFETransport: SPIFFETransportCSIOrPCR,
			LXCFS:           true,
		}
	}
}

// ApplyOverride returns a copy of p with all non-zero / non-nil fields from o applied.
func (p Profile) ApplyOverride(override Override) Profile {
	if override.HostUsers != nil {
		p.HostUsers = ptr.To(*override.HostUsers)
	}

	if override.DinD != "" {
		p.DinD = override.DinD
	}

	if override.BlockVolumes != nil {
		p.BlockVolumes = *override.BlockVolumes
	}

	if override.InPlaceResize != nil {
		p.InPlaceResize = *override.InPlaceResize
	}

	if override.GPU != "" {
		p.GPU = override.GPU
	}

	if override.SPIFFETransport != "" {
		p.SPIFFETransport = override.SPIFFETransport
	}

	if override.LXCFS != nil {
		p.LXCFS = *override.LXCFS
	}

	if len(override.NodeSelector) > 0 {
		p.NodeSelector = maps.Clone(override.NodeSelector)
	}

	if len(override.Tolerations) > 0 {
		p.Tolerations = cloneTolerations(override.Tolerations)
	}

	return p
}

// Validate checks enum values on o and returns any field errors under fldPath.
func (o Override) Validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if o.DinD != "" {
		switch o.DinD {
		case DinDModeNone, DinDModeUnprivileged, DinDModePrivileged, DinDModeUnsafePrivileged:
		default:
			errs = append(errs, field.NotSupported(fldPath.Child("dind"), string(o.DinD), []string{
				string(DinDModeNone),
				string(DinDModeUnprivileged),
				string(DinDModePrivileged),
				string(DinDModeUnsafePrivileged),
			}))
		}
	}

	if o.GPU != "" {
		switch o.GPU {
		case GPUModeNone, GPUModeHostDevice, GPUModeNVProxy, GPUModeVFIO:
		default:
			errs = append(errs, field.NotSupported(fldPath.Child("gpu"), string(o.GPU), []string{
				string(GPUModeNone),
				string(GPUModeHostDevice),
				string(GPUModeNVProxy),
				string(GPUModeVFIO),
			}))
		}
	}

	if o.SPIFFETransport != "" {
		switch o.SPIFFETransport {
		case SPIFFETransportCSIOrPCR, SPIFFETransportPCROnly:
		default:
			errs = append(errs, field.NotSupported(fldPath.Child("spiffeTransport"), string(o.SPIFFETransport), []string{
				string(SPIFFETransportCSIOrPCR),
				string(SPIFFETransportPCROnly),
			}))
		}
	}

	return errs
}

// Clone returns a deep copy of o.
func (o Override) Clone() Override {
	return Override{
		HostUsers:       cloneBoolPtr(o.HostUsers),
		DinD:            o.DinD,
		BlockVolumes:    cloneBoolPtr(o.BlockVolumes),
		InPlaceResize:   cloneBoolPtr(o.InPlaceResize),
		GPU:             o.GPU,
		SPIFFETransport: o.SPIFFETransport,
		LXCFS:           cloneBoolPtr(o.LXCFS),
		NodeSelector:    maps.Clone(o.NodeSelector),
		Tolerations:     cloneTolerations(o.Tolerations),
	}
}

// ValidateRules validates every Rule in rules and checks for duplicate rule names.
func ValidateRules(rules []Rule, fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	seen := make(map[string]struct{}, len(rules))

	for i := range rules {
		itemPath := fldPath.Index(i)
		errs = append(errs, rules[i].Validate(itemPath)...)

		name := strings.TrimSpace(rules[i].Name)
		if name != "" {
			if _, exists := seen[name]; exists {
				errs = append(errs, field.Duplicate(itemPath.Child("name"), name))
			}

			seen[name] = struct{}{}
		}
	}

	return errs
}

// CloneRules returns a deep copy of in, or nil when in is empty.
func CloneRules(in []Rule) []Rule {
	if len(in) == 0 {
		return nil
	}

	out := make([]Rule, len(in))
	for i := range in {
		out[i] = in[i].Clone()
	}

	return out
}

func cloneBoolPtr(in *bool) *bool {
	if in == nil {
		return nil
	}

	return ptr.To(*in)
}

func cloneTolerations(in []corev1.Toleration) []corev1.Toleration {
	if len(in) == 0 {
		return nil
	}

	out := make([]corev1.Toleration, len(in))
	for i := range in {
		out[i] = *in[i].DeepCopy()
	}

	return out
}
