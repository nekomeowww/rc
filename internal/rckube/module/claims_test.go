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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestListDefinitionClaims(t *testing.T) {
	t.Parallel()

	cases := map[string][]Claim{
		"": {
			ClaimDockerUnsafePrivileged,
			ClaimGPUHostDevice,
			ClaimStorageLXCFS,
			ClaimStorageBlockVolume,
			ClaimSPIFFECSI,
			ClaimSPIFFEPodCertificate,
		},
		"runsc": {
			ClaimGPUNVProxy,
			ClaimSPIFFECSI,
			ClaimSPIFFEPodCertificate,
		},
		"kata-qemu": {
			ClaimDockerPrivileged,
			ClaimGPUVFIO,
			ClaimStorageBlockVolume,
			ClaimSPIFFEPodCertificate,
		},
		"sysbox-runc": {
			ClaimDockerUnprivileged,
			ClaimGPUHostDevice,
			ClaimSPIFFECSI,
			ClaimSPIFFEPodCertificate,
		},
	}

	for class, want := range cases {
		def := runtimedef.ResolveDefault(class)

		assert.ElementsMatch(t, want, ListDefinitionClaims(&def), "preset %q", class)
		assert.IsNonDecreasing(t, ListDefinitionClaims(&def))
	}

	assert.Empty(t, ListDefinitionClaims(nil))
	assert.Empty(t, ListDefinitionClaims(&runtimedef.Definition{}))
}

func TestListFeatureClaims(t *testing.T) {
	t.Parallel()

	claims := ListFeatureClaims([]runtimedef.EnabledFeature{
		{Name: runtimedef.FeatureGPU, Mode: string(runtimedef.GPUModeNVProxy)},
		{Name: runtimedef.FeatureDataPlane, Mode: string(runtimedef.SPIFFEModePodCertificate)},
		{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModeUnprivileged)},
		{Name: runtimedef.FeatureDocker, Mode: "Unknown"},
		{Name: "unknown", Mode: "HostDevice"},
	})

	assert.Equal(t, []Claim{
		ClaimDockerUnprivileged,
		ClaimGPUNVProxy,
		ClaimSPIFFEPodCertificate,
	}, claims)
}

func TestCompareClaims(t *testing.T) {
	t.Parallel()

	results := []ProbeResult{
		{
			Name:   ProbeNVIDIA,
			Status: ProbeAvailable,
			Claims: []Claim{ClaimGPUHostDevice},
		},
		{
			Name:   ProbeCgroup,
			Status: ProbeAvailable,
			Claims: []Claim{ClaimDockerUnprivileged},
		},
		{
			Name:    ProbeUserNamespace,
			Status:  ProbeUnavailable,
			Reason:  ReasonCapabilityMissing,
			Message: "cannot create a user namespace",
			Claims:  []Claim{ClaimDockerUnprivileged},
		},
		{
			Name:    ProbeLXCFS,
			Status:  ProbeUnavailable,
			Reason:  ReasonProbeFailed,
			Message: "permission denied",
			Claims:  []Claim{ClaimStorageLXCFS},
		},
	}

	verdicts := CompareClaims([]Claim{
		ClaimGPUHostDevice,
		ClaimDockerUnprivileged,
		ClaimStorageLXCFS,
		ClaimGPUVFIO,
	}, results)

	assert.Equal(t, []ClaimVerdict{
		{
			Claim:   ClaimGPUHostDevice,
			Verdict: VerdictConfirmed,
			Probes:  []ProbeName{ProbeNVIDIA},
		},
		{
			Claim:   ClaimDockerUnprivileged,
			Verdict: VerdictContradicted,
			Probes:  []ProbeName{ProbeCgroup, ProbeUserNamespace},
			Message: "userns: cannot create a user namespace",
		},
		{
			Claim:   ClaimStorageLXCFS,
			Verdict: VerdictUnverified,
			Probes:  []ProbeName{ProbeLXCFS},
			Message: "lxcfs: permission denied",
		},
		{
			Claim:   ClaimGPUVFIO,
			Verdict: VerdictUnverified,
			Probes:  []ProbeName{},
			Message: "no probe checks this claim",
		},
	}, verdicts)
}
