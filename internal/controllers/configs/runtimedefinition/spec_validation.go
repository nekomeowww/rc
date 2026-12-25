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

package runtimedefinitionctrl

import (
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// observeAccepted validates the definition against this manager's CEL
// environment. Accepted=False carries every invalid field in its message, and
// the resolver lists that message as the reason a workload skipped the
// definition.
func observeAccepted(p *pass) (reconcilex.Observation, error) {
	errs := runtimedefinition.Validate(&p.Object().Spec, field.NewPath("spec"))
	if len(errs) > 0 {
		return reconcilex.Unhealthy(configsv1alpha1.RuntimeDefinitionReasonInvalid, "%s", errs.ToAggregate().Error()), nil
	}

	return reconcilex.Healthy(configsv1alpha1.RuntimeDefinitionReasonAccepted, "RuntimeDefinition is valid"), nil
}
