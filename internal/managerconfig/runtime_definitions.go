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

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/pkg/cfval"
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
	type origin struct {
		priority int32
		name     string
	}

	var matches cfval.Layers[origin, *configsv1alpha1.RuntimeDefinition]
	for i := range defs {
		item := &defs[i]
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

		matches = append(matches, cfval.Layer[origin, *configsv1alpha1.RuntimeDefinition]{
			Source: origin{priority: item.Spec.Priority, name: item.Name},
			Data:   item,
		})
	}

	ordered := matches.Ordered(func(a, b origin) int {
		return cmp.Or(cmp.Compare(a.priority, b.priority), cmp.Compare(a.name, b.name))
	})

	resolved := runtimedef.ResolveDefault(evalCtx.RuntimeClass)
	for _, layer := range ordered {
		resolved = resolved.ApplyOverride(layer.Data.Spec.ToDefinition())
	}

	return resolved
}
