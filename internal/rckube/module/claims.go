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
	"slices"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// Claim is a runtimedef capability path that a RuntimeDefinition or a
// decided Feature mode asserts, for example
// "capabilities.resources.gpu.hostDevice". A list value is written with the
// value in brackets, for example "capabilities.trust.spiffe.modes[CSI]".
type Claim string

// The capability paths of pkg/k8s/runtimedef that the Probe catalogue can
// check. The names follow the JSON field names of runtimedef.Capabilities.
const (
	ClaimDockerUnprivileged     Claim = "capabilities.docker.unprivileged"
	ClaimDockerPrivileged       Claim = "capabilities.docker.privileged"
	ClaimDockerUnsafePrivileged Claim = "capabilities.docker.unsafePrivileged"
	ClaimGPUHostDevice          Claim = "capabilities.resources.gpu.hostDevice"
	ClaimGPUNVProxy             Claim = "capabilities.resources.gpu.nvproxy"
	ClaimGPUVFIO                Claim = "capabilities.resources.gpu.vfio"
	ClaimSPIFFECSI              Claim = "capabilities.trust.spiffe.modes[CSI]"
	ClaimSPIFFEPodCertificate   Claim = "capabilities.trust.spiffe.modes[PodCertificate]"
	ClaimStorageBlockVolume     Claim = "capabilities.storage.volume.modes[Block]"
	ClaimStorageLXCFS           Claim = "capabilities.storage.lxcfs"
)

var dockerClaims = map[runtimedef.DockerMode]Claim{
	runtimedef.DockerModeUnprivileged:     ClaimDockerUnprivileged,
	runtimedef.DockerModePrivileged:       ClaimDockerPrivileged,
	runtimedef.DockerModeUnsafePrivileged: ClaimDockerUnsafePrivileged,
}

var gpuClaims = map[runtimedef.GPUMode]Claim{
	runtimedef.GPUModeHostDevice: ClaimGPUHostDevice,
	runtimedef.GPUModeNVProxy:    ClaimGPUNVProxy,
	runtimedef.GPUModeVFIO:       ClaimGPUVFIO,
}

var spiffeClaims = map[runtimedef.SPIFFEMode]Claim{
	runtimedef.SPIFFEModeCSI:            ClaimSPIFFECSI,
	runtimedef.SPIFFEModePodCertificate: ClaimSPIFFEPodCertificate,
}

// ClaimForDockerMode returns the capability path of a decided Docker mode.
func ClaimForDockerMode(mode runtimedef.DockerMode) (Claim, bool) {
	claim, ok := dockerClaims[mode]

	return claim, ok
}

// ClaimForGPUMode returns the capability path of a decided GPU mode.
func ClaimForGPUMode(mode runtimedef.GPUMode) (Claim, bool) {
	claim, ok := gpuClaims[mode]

	return claim, ok
}

// ListDefinitionClaims returns the checkable claims of a Runtime Definition:
// its Docker and GPU modes, its SPIFFE modes, Block volumes, and LXCFS. A
// disabled or unset capability claims nothing. The result is sorted.
func ListDefinitionClaims(def *runtimedef.Definition) []Claim {
	if def == nil || def.Capabilities == nil {
		return nil
	}

	var claims []Claim

	if claim, ok := dockerClaims[def.DockerMode()]; ok {
		claims = append(claims, claim)
	}

	if claim, ok := gpuClaims[def.GPUMode()]; ok {
		claims = append(claims, claim)
	}

	for mode, claim := range spiffeClaims {
		if def.SupportsSPIFFEMode(mode) {
			claims = append(claims, claim)
		}
	}

	if def.SupportsVolumeMode(corev1.PersistentVolumeBlock) {
		claims = append(claims, ClaimStorageBlockVolume)
	}

	if def.LXCFSSupported() {
		claims = append(claims, ClaimStorageLXCFS)
	}

	slices.Sort(claims)

	return claims
}

// ListFeatureClaims returns the claims that a list of decided Features
// (status.runtime.features) needs from the host: the capability path of each
// Feature's mode. An unknown Feature or mode claims nothing. The result is
// sorted.
func ListFeatureClaims(features []runtimedef.EnabledFeature) []Claim {
	claims := lo.FilterMap(features, func(feature runtimedef.EnabledFeature, _ int) (Claim, bool) {
		var (
			claim Claim
			ok    bool
		)

		switch feature.Name {
		case runtimedef.FeatureDocker:
			claim, ok = dockerClaims[runtimedef.DockerMode(feature.Mode)]
		case runtimedef.FeatureGPU:
			claim, ok = gpuClaims[runtimedef.GPUMode(feature.Mode)]
		case runtimedef.FeatureDataPlane:
			claim, ok = spiffeClaims[runtimedef.SPIFFEMode(feature.Mode)]
		}

		return claim, ok
	})
	slices.Sort(claims)

	return slices.Compact(claims)
}

// Verdict says what the Probes found about one claim.
type Verdict string

const (
	// VerdictConfirmed: every Probe that checks the claim is Available.
	VerdictConfirmed Verdict = "Confirmed"
	// VerdictContradicted: a Probe that checks the claim found it missing.
	VerdictContradicted Verdict = "Contradicted"
	// VerdictUnverified: no Probe checks the claim, or a Probe could not run.
	VerdictUnverified Verdict = "Unverified"
)

// ClaimVerdict is the result of comparing one claim with the Probe results.
type ClaimVerdict struct {
	Claim   Claim       `json:"claim"`
	Verdict Verdict     `json:"verdict"`
	Probes  []ProbeName `json:"probes,omitempty"`
	Message string      `json:"message,omitempty"`
}

// CompareClaims returns one verdict per claim, in the order of claims.
func CompareClaims(claims []Claim, results []ProbeResult) []ClaimVerdict {
	return lo.Map(claims, func(claim Claim, _ int) ClaimVerdict {
		checks := lo.Filter(results, func(result ProbeResult, _ int) bool {
			return slices.Contains(result.Claims, claim)
		})
		verdict := ClaimVerdict{
			Claim:  claim,
			Probes: lo.Map(checks, func(result ProbeResult, _ int) ProbeName { return result.Name }),
		}

		failed := lo.Filter(checks, func(result ProbeResult, _ int) bool { return result.Status != ProbeAvailable })
		messages := lo.Map(failed, func(result ProbeResult, _ int) string {
			return string(result.Name) + ": " + result.Message
		})
		verdict.Message = strings.Join(messages, "; ")

		switch {
		case len(checks) == 0:
			verdict.Verdict = VerdictUnverified
			verdict.Message = "no probe checks this claim"
		case lo.ContainsBy(failed, func(result ProbeResult) bool { return result.Reason == ReasonCapabilityMissing }):
			verdict.Verdict = VerdictContradicted
		case len(failed) > 0:
			verdict.Verdict = VerdictUnverified
		default:
			verdict.Verdict = VerdictConfirmed
		}

		return verdict
	})
}
