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

package devicectrl

import (
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// observeDefinition reads the referenced DeviceDefinition from the cache. A
// missing definition blocks new Pods; a running Pod keeps running.
func observeDefinition(run *pass) (reconcilex.Observation, error) {
	name := run.Object().Spec.DefinitionRef.Name

	def, err := run.Get[devicesv1alpha1.DeviceDefinition](client.ObjectKey{Name: name})
	if err != nil {
		return reconcilex.Observation{}, fmt.Errorf("get DeviceDefinition %s: %w", name, err)
	}

	if def == nil {
		return reconcilex.Unhealthy(deviceobj.ReasonDefinitionNotFound, "DeviceDefinition %q not found", name), nil
	}

	run.definition = def

	return reconcilex.Healthy(reasonResolved, "DeviceDefinition %q resolved", name), nil
}
