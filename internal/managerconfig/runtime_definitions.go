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

package managerconfig

import (
	"cmp"
	"slices"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// ResolveRuntimeDefinition computes the effective runtimedef.Definition for
// evalCtx by starting from runtimedef.ResolveDefault(evalCtx.RuntimeClass) and
// applying every matching cluster-scoped RuntimeDefinition in deterministic
// (priority ascending, metadata.name ascending) order.
func ResolveRuntimeDefinition(
	evalCtx EvalContext,
	defs []configsv1alpha1.RuntimeDefinition,
) runtimedef.Definition {
	resolved := runtimedef.ResolveDefault(evalCtx.RuntimeClass)
	if len(defs) == 0 {
		return resolved
	}

	ordered := slices.Clone(defs)
	slices.SortFunc(ordered, func(a, b configsv1alpha1.RuntimeDefinition) int {
		if c := cmp.Compare(a.Spec.Priority, b.Spec.Priority); c != 0 {
			return c
		}

		return cmp.Compare(a.Name, b.Name)
	})

	for i := range ordered {
		item := &ordered[i]
		matcher := RuleMatcher{
			Name:                item.Name,
			MatchNamespaces:     item.Spec.Match.Namespaces,
			MatchRuntimeClasses: item.Spec.Match.RuntimeClasses,
			MatchLabels:         item.Spec.Match.Labels,
			MatchAnnotations:    item.Spec.Match.Annotations,
			When:                item.Spec.Match.When,
		}

		if !matcher.matches(evalCtx) {
			continue
		}

		resolved = resolved.ApplyOverride(item.Spec.ToDefinition())
	}

	return resolved
}
