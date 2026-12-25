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

package devices

import (
	"slices"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// ReasonRuntimeDefinitionAdvanced is the Outdated reason while the Device Pod
// runs an older Resolved Runtime than the one that resolves now.
const ReasonRuntimeDefinitionAdvanced = "RuntimeDefinitionAdvanced"

// NewCurrent builds the resolver's view of what a Device has now. It applies
// the one ADR 0016 exception to "no fallback": a Device without a Pod whose
// recorded RuntimeDefinition was deleted (or created again under the same
// name, with another UID) resolves fresh, because nothing runs
// to protect and the deletion was an explicit act. deleted names that
// definition, so the caller can record a Warning Event.
//
// NOTICE: the resolver itself still rejects this case (REVIEW: on
// checkNoFallback in internal/objects/configs/runtimedefinition). If the
// resolver takes the exception over, this function only builds Current.
func NewCurrent(
	hasPod bool,
	recorded *runtimedef.ResolvedRuntime,
	defs []configsv1alpha1.RuntimeDefinition,
) (runtimedefinition.Current, string) {
	current := runtimedefinition.Current{
		HasPod:   hasPod,
		Recorded: recorded,
	}

	if hasPod || recorded == nil || recorded.Definition == nil {
		return current, ""
	}

	applied := recorded.Definition
	if slices.ContainsFunc(defs, func(def configsv1alpha1.RuntimeDefinition) bool { return applied.Identifies(def.Name, def.UID) }) {
		return current, ""
	}

	current.Recorded = nil

	return current, applied.Name
}
