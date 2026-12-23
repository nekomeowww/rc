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
	"fmt"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// Definition is one RuntimeDefinition as the resolver sees it: its selector,
// priority, update policy, content, and whether it is accepted.
type Definition struct {
	Name         string
	Generation   int64
	Priority     int32
	UpdatePolicy configsv1alpha1.RuntimeDefinitionUpdatePolicy
	Spec         runtimedef.Definition
	Match        managerconfig.RuntimeMatcher
	// NotAccepted is empty for an accepted definition. Otherwise it is the
	// reason the definition is not a candidate, and Match ignores match.when.
	NotAccepted string
}

// NewDefinitions converts RuntimeDefinitions into resolver inputs and compiles
// each match.when. A definition whose expression does not compile is not
// accepted, with the compile error as the reason.
//
// TODO: compiling here stands in for the RuntimeDefinition controller's
// Accepted condition. Ticket T2b adds the controller; then this reads
// Accepted=True at the current generation instead of compiling, and an
// expression that fails to compile is reported on the definition itself.
func NewDefinitions(defs []configsv1alpha1.RuntimeDefinition) []Definition {
	out := make([]Definition, 0, len(defs))

	for i := range defs {
		item := &defs[i]
		def := Definition{
			Name:         item.Name,
			Generation:   item.Generation,
			Priority:     item.Spec.Priority,
			UpdatePolicy: item.Spec.EffectiveUpdatePolicy(),
			Spec:         item.Spec.ToDefinition(),
		}

		match, err := managerconfig.CompileRuntimeMatch(&item.Spec.Match)
		if err != nil {
			def.NotAccepted = fmt.Sprintf("spec.match.when: %v", err)
			match = managerconfig.CompileStaticRuntimeMatch(&item.Spec.Match)
		}

		def.Match = match
		out = append(out, def)
	}

	return out
}
