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

package command

import (
	"fmt"
	"strings"

	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

// fingerprintLength is how many leading hex digits of a plan fingerprint
// get output shows, like a short Git commit hash.
const fingerprintLength = 12

// ResolvedRuntimeFields renders a workload's Resolved Runtime
// (status.runtime) together with its RuntimeResolved and Outdated conditions.
// A nil runtime means the controller has not recorded one yet; a nil
// condition renders as "-".
func ResolvedRuntimeFields(runtime *runtimedef.ResolvedRuntime, resolved, outdated *metav1.Condition) []clioutput.Field {
	recorded := lo.FromPtr(runtime)

	definition := "-"
	switch {
	case recorded.Definition != nil:
		definition = fmt.Sprintf("%s (generation %d)", recorded.Definition.Name, recorded.Definition.Generation)
	case runtime != nil:
		definition = "built-in preset"
	}

	features := lo.Map(recorded.Features, func(feature runtimedef.EnabledFeature, _ int) string {
		if feature.Mode == "" {
			return string(feature.Name)
		}

		return string(feature.Name) + "=" + feature.Mode
	})
	skipped := lo.Map(recorded.Skipped, func(skipped runtimedef.SkippedDefinition, _ int) string {
		return skipped.Name + ": " + skipped.Reason
	})

	return []clioutput.Field{
		{Name: "Runtime resolved", Value: conditionSummary(resolved)},
		{Name: "Runtime definition", Value: definition},
		{Name: "Runtime fingerprint", Value: clioutput.ValueOrDash(shortFingerprint(recorded.Fingerprint))},
		{Name: "Runtime features", Value: clioutput.ValueOrDash(strings.Join(features, ", "))},
		{Name: "Runtime feature gates", Value: clioutput.ValueOrDash(strings.Join(recorded.FeatureGates, ", "))},
		{Name: "Skipped runtime definitions", Value: clioutput.ValueOrDash(strings.Join(skipped, "\n"))},
		{Name: "Outdated", Value: conditionSummary(outdated)},
	}
}

func shortFingerprint(fingerprint string) string {
	if len(fingerprint) <= fingerprintLength {
		return fingerprint
	}

	return fingerprint[:fingerprintLength]
}

// conditionSummary renders "Status (Reason): message".
func conditionSummary(condition *metav1.Condition) string {
	if condition == nil {
		return "-"
	}

	summary := string(condition.Status)
	if condition.Reason != "" {
		summary += " (" + condition.Reason + ")"
	}

	if condition.Message != "" {
		summary += ": " + condition.Message
	}

	return summary
}
