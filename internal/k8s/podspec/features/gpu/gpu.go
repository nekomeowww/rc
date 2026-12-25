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

// Package gpu renders the GPU Feature into the Pod Manifest of a Workspace
// Pod.
//
// NOTICE: the GPU has no Pod changes of its own here. The manager plans the
// DRA claim or the extended resources from the decided mode before it renders
// the Pod (PlanGPU in internal/objects/workspaces), and they reach the Pod as
// its resource plan, which also carries the user's own claims. Every GPU mode
// renders the same claim or resources today (decision R8).
package gpu

import (
	"fmt"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// Intent is the part of the Pod intent the GPU renderer reads.
type Intent struct {
	// DockerClaim says the GPU reaches the Pod as a DRA claim and the Pod
	// has a Docker sidecar, which receives the claim too.
	DockerClaim bool
}

// Render returns the manifest entry of the enabled gpu Feature. The Docker
// sidecar writes a CDI spec only for a GPU it receives, and only in a mode
// with NVIDIA device nodes: VFIO hands the GPU to a VM.
func Render(feature runtimedef.EnabledFeature, intent Intent) (*podmanifest.GPU, error) {
	if feature.Name != runtimedef.FeatureGPU {
		return nil, fmt.Errorf("render the GPU: Feature %q is not %q", feature.Name, runtimedef.FeatureGPU)
	}

	mode := runtimedef.GPUMode(feature.Mode)
	switch mode {
	case runtimedef.GPUModeHostDevice, runtimedef.GPUModeNVProxy:
		return &podmanifest.GPU{
			Mode:      mode,
			DockerCDI: intent.DockerClaim,
		}, nil
	case runtimedef.GPUModeVFIO:
		return &podmanifest.GPU{Mode: mode}, nil
	default:
		return nil, fmt.Errorf("render the GPU: unsupported GPU mode %q", feature.Mode)
	}
}
