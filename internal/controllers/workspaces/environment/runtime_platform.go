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

package environmentctrl

import (
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const reasonRuntimeResolved = "Resolved"

// observeRuntimeResolved reports whether spec.os and the placement resolve
// to a runtime platform and the Environment has an image to run. Nothing is
// created until they do.
func observeRuntimeResolved(pass *environmentPass) (reconcilex.Observation, error) {
	if pass.platformErr != nil {
		reason, message := workspaceobj.RuntimePlatformCondition(pass.platformErr)
		return reconcilex.Unhealthy(reason, "%s", message), nil //nolint:nilerr // An unresolvable platform is what the condition reports, not a failed pass.
	}

	image := pass.cfg.RunnerImage().ToValue()
	if image == "" {
		return reconcilex.Unhealthy(workspaceobj.ReasonImageRequired, "spec.image is empty and the controller has no runner image for this OS; set spec.image"), nil
	}

	return reconcilex.Healthy(reasonRuntimeResolved, "The Environment runs image %s on %s", image, pass.platform.OS()), nil
}
