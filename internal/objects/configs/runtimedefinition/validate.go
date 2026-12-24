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
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
)

// Validate checks what the CRD schema cannot: the match glob patterns, the
// match.when expression against the manager's CEL environment, and the
// capability unions. A RuntimeDefinition is accepted only when Validate
// returns no errors. fldPath is the path of spec.
func Validate(spec *configsv1alpha1.RuntimeDefinitionSpec, fldPath *field.Path) field.ErrorList {
	if spec == nil {
		return nil
	}

	errs := managerconfig.ValidateRuntimeMatch(&spec.Match, fldPath.Child("match"))

	def := spec.ToDefinition()
	errs = append(errs, def.Validate(fldPath)...)

	return errs
}
