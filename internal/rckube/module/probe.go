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

package module

import (
	"context"
	"errors"
	"slices"

	"github.com/samber/lo"
)

// ProbeName identifies one Probe in the catalogue.
type ProbeName string

// ProbeStatus says whether a Probe found what it checks.
type ProbeStatus string

const (
	// ProbeAvailable: the host provides what the Probe checks.
	ProbeAvailable ProbeStatus = "Available"
	// ProbeUnavailable: the host does not provide it, or the Probe could not
	// tell. Reason says which.
	ProbeUnavailable ProbeStatus = "Unavailable"
)

// ProbeReason explains an Unavailable Probe. The set is closed.
type ProbeReason string

const (
	// ReasonCapabilityMissing: the Probe ran and the host does not provide
	// what it checks.
	ReasonCapabilityMissing ProbeReason = "CapabilityMissing"
	// ReasonProbeFailed: the Probe could not read what it needs, for example
	// a file it may not open. The claim is neither confirmed nor
	// contradicted.
	ReasonProbeFailed ProbeReason = "ProbeFailed"
	// ReasonUnsupportedOS: the check has no meaning on this operating system.
	ReasonUnsupportedOS ProbeReason = "UnsupportedOS"
)

// Facts are what a Probe observed, in the node-feature-discovery shape:
// flags (names that are present), attributes (key to value), and instances
// (one attribute set per object, for example per device node). Facts never
// hold secret material, only names, paths, and numbers.
//
// Source: https://github.com/kubernetes-sigs/node-feature-discovery/blob/c02da109d29b02633a8c81a4c5e648f19909dbb8/docs/usage/customization-guide.md#L99-L111
type Facts struct {
	Flags      []string            `json:"flags,omitempty"`
	Attributes map[string]string   `json:"attributes,omitempty"`
	Instances  []map[string]string `json:"instances,omitempty"`
}

// CapabilityMissingError says which RuntimeDefinition claim the host does not
// provide. Path is a runtimedef capability path, empty when the Probe serves
// several paths; Fact is what the Probe observed instead.
type CapabilityMissingError struct {
	Path string
	Fact string
}

func (e *CapabilityMissingError) Error() string {
	if e.Path == "" {
		return e.Fact
	}

	return e.Path + ": " + e.Fact
}

// missing returns a CapabilityMissingError for fact.
func missing(fact string) error {
	return &CapabilityMissingError{Fact: fact}
}

// Probe is one read-only check of the catalogue. It never changes the host
// and never runs a helper binary other than rc-kube itself.
type Probe struct {
	// Name identifies the Probe.
	Name ProbeName
	// Claims lists the capability paths an Available result confirms and a
	// CapabilityMissing result contradicts.
	Claims []Claim
	check  func(ctx context.Context, host *Host) (Facts, error)
}

// ProbeResult is the outcome of one Probe.
type ProbeResult struct {
	Name    ProbeName   `json:"name"`
	Status  ProbeStatus `json:"status"`
	Reason  ProbeReason `json:"reason,omitempty"`
	Message string      `json:"message,omitempty"`
	// Claims lists the capability paths this Probe confirms or contradicts.
	Claims []Claim `json:"claims,omitempty"`
	Facts  Facts   `json:"facts"`
}

// Confirms returns the claims an Available result confirms.
func (r ProbeResult) Confirms() []Claim {
	if r.Status != ProbeAvailable {
		return nil
	}

	return r.Claims
}

// Contradicts returns the claims a CapabilityMissing result contradicts.
func (r ProbeResult) Contradicts() []Claim {
	if r.Reason != ReasonCapabilityMissing {
		return nil
	}

	return r.Claims
}

// Run runs the Probe on host. Every Probe checks Linux kernel interfaces, so
// on another operating system it is Unavailable with reason UnsupportedOS.
func (p Probe) Run(ctx context.Context, host *Host) ProbeResult {
	result := ProbeResult{
		Name:   p.Name,
		Status: ProbeAvailable,
		Claims: slices.Clone(p.Claims),
	}

	if host.goos != "linux" {
		result.Status = ProbeUnavailable
		result.Reason = ReasonUnsupportedOS
		result.Message = "probe checks Linux kernel interfaces; this is " + host.goos

		return result
	}

	facts, err := p.check(ctx, host)
	result.Facts = facts

	if err == nil {
		return result
	}

	result.Status = ProbeUnavailable
	result.Message = err.Error()

	var missingErr *CapabilityMissingError

	switch {
	case errors.As(err, &missingErr):
		result.Reason = ReasonCapabilityMissing
	case errors.Is(err, ErrUnsupportedOS):
		result.Reason = ReasonUnsupportedOS
	default:
		result.Reason = ReasonProbeFailed
	}

	return result
}

// RunProbes runs every Probe in order and returns one result per Probe.
func RunProbes(ctx context.Context, host *Host, probes []Probe) []ProbeResult {
	return lo.Map(probes, func(p Probe, _ int) ProbeResult { return p.Run(ctx, host) })
}

// ProbeOption configures the catalogue NewProbes returns.
type ProbeOption func(*probeOptions)

type probeOptions struct {
	blockDevices     []string
	spiffeDir        string
	spiffeSocketFile string
}

// WithBlockDevices names the in-Pod paths the block Probe checks, for
// example the Docker data device. Without it, the Probe lists the block
// devices directly under /dev.
func WithBlockDevices(paths ...string) ProbeOption {
	return func(o *probeOptions) { o.blockDevices = append(o.blockDevices, paths...) }
}

// WithSPIFFEDir sets the in-Pod directory of the SPIFFE Workload API socket
// or of the PodCertificate credential files.
func WithSPIFFEDir(dir string) ProbeOption {
	return func(o *probeOptions) { o.spiffeDir = dir }
}

// WithSPIFFESocketFile sets the Workload API socket file name in the SPIFFE
// directory.
func WithSPIFFESocketFile(name string) ProbeOption {
	return func(o *probeOptions) { o.spiffeSocketFile = name }
}
