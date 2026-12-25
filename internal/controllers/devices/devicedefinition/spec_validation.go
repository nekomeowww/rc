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

package devicedefinitionctrl

import (
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// observeAccepted validates the DeviceDefinition spec. An invalid spec is an
// observation, not an error, so it is not retried until the spec changes.
func observeAccepted(run *pass) (reconcilex.Observation, error) {
	errs := deviceobj.ValidateDeviceDefinitionSpec(&run.Object().Spec)
	if len(errs) > 0 {
		return reconcilex.Unhealthy(deviceobj.ReasonInvalidDriverConfig, "%s", errs.ToAggregate().Error()), nil
	}

	return reconcilex.Healthy(reasonValid, "DeviceDefinition is valid"), nil
}
