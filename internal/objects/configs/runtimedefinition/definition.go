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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// Definition is one RuntimeDefinition as the resolver sees it: its selector,
// priority, update policy, content, and whether it is accepted.
type Definition struct {
	Name         string
	UID          types.UID
	Generation   int64
	Priority     int32
	UpdatePolicy configsv1alpha1.RuntimeDefinitionUpdatePolicy
	Spec         runtimedef.Definition
	Match        managerconfig.RuntimeMatcher
	// NotAccepted is empty for an accepted definition. Otherwise it is the
	// reason the definition is not a candidate, and Match ignores match.when
	// when that expression does not compile.
	NotAccepted string
}

// NewDefinitions converts RuntimeDefinitions into resolver inputs. Only a
// definition with Accepted=True at its current generation is a candidate;
// every other definition is not accepted, with the reason taken from its
// Accepted condition. The RuntimeDefinition controller compiles match.when
// when it validates a definition, and compiled programs are cached by
// expression, so NewDefinitions does not compile a valid expression again.
//
// NOTICE: an expression that does not compile is not cached, so it is
// compiled again on each call. Only definitions rejected for their when
// expression pay this cost.
func NewDefinitions(defs []configsv1alpha1.RuntimeDefinition) []Definition {
	out := make([]Definition, 0, len(defs))

	for i := range defs {
		item := &defs[i]
		def := Definition{
			Name:         item.Name,
			UID:          item.UID,
			Generation:   item.Generation,
			Priority:     item.Spec.Priority,
			UpdatePolicy: item.Spec.EffectiveUpdatePolicy(),
			Spec:         item.Spec.ToDefinition(),
			NotAccepted:  notAcceptedReason(item),
		}

		// An unaccepted definition still uses its when expression when it
		// compiles, so it is reported as skipped only to the workloads it
		// would have selected. Only an expression that does not compile
		// falls back to the static selectors.
		match, err := managerconfig.CompileRuntimeMatch(&item.Spec.Match)

		switch {
		case err == nil:
			def.Match = match
		case def.NotAccepted == "":
			// NOTICE: an accepted expression fails to compile here only
			// while a manager with a different CEL environment runs before
			// its controller has re-validated the definition (for example
			// during a rolling upgrade). Not accepting it is the safe side.
			def.NotAccepted = fmt.Sprintf("spec.match.when: %v", err)
			def.Match = managerconfig.CompileStaticRuntimeMatch(&item.Spec.Match)
		default:
			def.Match = managerconfig.CompileStaticRuntimeMatch(&item.Spec.Match)
		}

		out = append(out, def)
	}

	return out
}

// notAcceptedReason returns "" when def is Accepted=True at its current
// generation, and otherwise why it is not a candidate.
func notAcceptedReason(def *configsv1alpha1.RuntimeDefinition) string {
	cond := meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionAccepted)

	switch {
	case cond == nil:
		return "RuntimeDefinition has not been validated yet"
	case cond.ObservedGeneration != def.Generation:
		return fmt.Sprintf("RuntimeDefinition generation %d has not been validated yet", def.Generation)
	case cond.Status == metav1.ConditionTrue:
		return ""
	case cond.Message != "":
		return cond.Message
	default:
		return "RuntimeDefinition is not accepted: " + cond.Reason
	}
}
