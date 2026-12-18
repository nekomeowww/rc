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

	var matches cfval.Layers[origin, runtimedef.Definition]
	for i := range defs {
		item := &defs[i]
		matcher := projectRuntimeMatch(&item.Spec.Match)
		matcher.Name = item.Name

		if !matcher.matches(evalCtx) {
			continue
		}

		// Borrow the matching fields until ApplyOverride copies them into the result.
		source := origin{priority: item.Spec.Priority, name: item.Name}
		matches = append(matches, cfval.From(source, runtimedef.Definition{
			Pod:          item.Spec.Pod,
			Capabilities: item.Spec.Capabilities,
		}))
	}

	ordered := matches.Ordered(func(a, b origin) int {
		return cmp.Or(cmp.Compare(a.priority, b.priority), cmp.Compare(a.name, b.name))
	})

	resolved := runtimedef.ResolveDefault(evalCtx.RuntimeClass)
	for _, layer := range ordered {
		resolved = resolved.ApplyOverride(layer.Data)
	}

	return resolved
}
