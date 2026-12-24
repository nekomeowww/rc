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
	"strings"

	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
)

// RuntimeMatcher is a compiled RuntimeDefinition match. The zero value
// matches every workload.
type RuntimeMatcher struct {
	rule RuleMatcher
}

// CompileRuntimeMatch compiles match, including its CEL when expression.
func CompileRuntimeMatch(match *configsv1alpha1.RuntimeDefinitionMatch) (RuntimeMatcher, error) {
	rule := projectRuntimeMatch(match)

	prog, err := compileWhenExpression(rule.When)
	if err != nil {
		return RuntimeMatcher{}, err
	}

	rule.compiledWhen = prog

	return RuntimeMatcher{rule: rule}, nil
}

// CompileStaticRuntimeMatch compiles only the namespace, RuntimeClass, label,
// and annotation selectors of match and ignores its when expression. It
// tells which workloads a definition with an invalid expression would have
// selected.
func CompileStaticRuntimeMatch(match *configsv1alpha1.RuntimeDefinitionMatch) RuntimeMatcher {
	rule := projectRuntimeMatch(match)
	rule.When = ""

	return RuntimeMatcher{rule: rule}
}

// Matches reports whether the match selects the workload described by ctx.
func (m RuntimeMatcher) Matches(ctx EvalContext) bool {
	return m.rule.matches(ctx)
}

// ValidateRuntimeMatch checks match under fldPath: its namespace and
// RuntimeClass glob patterns, and its when expression against the manager's
// CEL environment. A when expression that compiles is cached, so a later
// CompileRuntimeMatch of the same expression does not compile it again.
func ValidateRuntimeMatch(match *configsv1alpha1.RuntimeDefinitionMatch, fldPath *field.Path) field.ErrorList {
	if match == nil {
		return nil
	}

	var errs field.ErrorList

	errs = append(errs, validateGlobPatterns(match.Namespaces, fldPath.Child("namespaces"))...)
	errs = append(errs, validateGlobPatterns(match.RuntimeClasses, fldPath.Child("runtimeClasses"))...)

	if strings.TrimSpace(match.When) != "" {
		_, err := compileWhenExpression(match.When)
		if err != nil {
			errs = append(errs, field.Invalid(fldPath.Child("when"), match.When, err.Error()))
		}
	}

	return errs
}
