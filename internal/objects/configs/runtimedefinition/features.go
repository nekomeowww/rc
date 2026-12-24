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

package runtimedefinition

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// featureTitles name each Feature in rejection messages.
var featureTitles = map[runtimedef.Feature]string{
	runtimedef.FeatureDocker:    "Docker-in-Docker",
	runtimedef.FeatureGPU:       "GPU workloads",
	runtimedef.FeatureDataPlane: "SPIFFE Data Plane identities",
}

// decideFeatures turns each requested Feature into an enabled mode or a
// rejection. A Feature takes the first requested mode the runtime provides,
// and a Feature Gate can only refuse that mode: the resolver never picks a
// weaker mode for the workload.
func decideFeatures(in Input, def *runtimedef.Definition) ([]runtimedef.EnabledFeature, []string, *Rejection) {
	var (
		enabled []runtimedef.EnabledFeature
		gates   []string
	)

	for _, req := range in.Workload.Features {
		provided := providedModes(def, req.Feature)
		class := in.Workload.RuntimeClassName

		if len(provided) == 0 {
			return nil, nil, &Rejection{
				Reason:  ReasonIncompatibleCapabilities,
				Path:    req.Path,
				Message: fmt.Sprintf("RuntimeClass %q does not support %s", class, featureTitles[req.Feature]),
			}
		}

		mode := provided[0]
		if len(req.Modes) > 0 {
			found, ok := lo.Find(req.Modes, func(m string) bool { return slices.Contains(provided, m) })
			if !ok {
				return nil, nil, &Rejection{
					Reason:  ReasonIncompatibleCapabilities,
					Path:    req.Path,
					Message: fmt.Sprintf("%s needs mode %s, but RuntimeClass %q provides %s", req.Feature, strings.Join(req.Modes, " or "), class, strings.Join(provided, ", ")),
				}
			}

			mode = found
		}

		for _, gate := range in.Gates {
			if gate.Feature != req.Feature || gate.Mode != mode {
				continue
			}

			gates = append(gates, gate.Name)
			if !gate.Allowed {
				return nil, nil, &Rejection{
					Reason:  ReasonFeatureGateRefused,
					Path:    req.Path,
					Message: fmt.Sprintf("Feature Gate %s does not allow %s mode %s, the mode RuntimeClass %q provides", gate.Name, req.Feature, mode, class),
				}
			}
		}

		enabled = append(enabled, runtimedef.EnabledFeature{Name: req.Feature, Mode: mode})
	}

	slices.SortFunc(enabled, func(a, b runtimedef.EnabledFeature) int { return cmp.Compare(a.Name, b.Name) })
	slices.Sort(gates)

	return enabled, slices.Compact(gates), nil
}

// providedModes lists the modes the runtime provides for feature, or nothing
// when the Capability is unset or disabled.
func providedModes(def *runtimedef.Definition, feature runtimedef.Feature) []string {
	switch feature {
	case runtimedef.FeatureDocker:
		mode := def.DockerMode()
		if mode == runtimedef.DockerModeUnset || mode == runtimedef.DockerModeDisabled {
			return nil
		}

		return []string{string(mode)}
	case runtimedef.FeatureGPU:
		mode := def.GPUMode()
		if mode == runtimedef.GPUModeUnset || mode == runtimedef.GPUModeDisabled {
			return nil
		}

		return []string{string(mode)}
	case runtimedef.FeatureDataPlane:
		if def.Capabilities == nil || def.Capabilities.Trust == nil || def.Capabilities.Trust.SPIFFE == nil {
			return nil
		}

		return lo.Map(def.Capabilities.Trust.SPIFFE.Modes, func(m runtimedef.SPIFFEMode, _ int) string { return string(m) })
	}

	return nil
}
