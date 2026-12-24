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
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// GPUModes lists the GPU Feature modes the configured GPU path can serve, in
// order of preference, for FeatureRequest.Modes: a VFIO DRA driver needs VFIO
// passthrough, any other DRA driver needs host device access, and
// device-plugin GPUs (nil cfg or a non-DRA mode) accept any mode. Workspaces
// and Devices share it, so both request the GPU Feature the same way.
func GPUModes(cfg *managerconfig.GPUConfig) []string {
	if cfg == nil || cfg.Mode != managerconfig.GPUModeDRA {
		return nil
	}

	if cfg.ResolveDRA("").DriverType == managerconfig.DRADriverTypeVFIO {
		return []string{string(runtimedef.GPUModeVFIO)}
	}

	return []string{
		string(runtimedef.GPUModeHostDevice),
		string(runtimedef.GPUModeNVProxy),
	}
}
