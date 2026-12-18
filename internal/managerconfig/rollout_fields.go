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
	"github.com/go-playground/validator/v10"
	"github.com/go-playground/validator/v10/non-standard/validators"

	"k8s.io/apimachinery/pkg/util/validation/field"
)

// The binding retains its concrete value type across all document operations.
type rolloutField interface {
	merge(dst, src *RolloutsConfig, record func(string))
	validate(c *RolloutsConfig, parent *field.Path) field.ErrorList
	compile(c *RolloutsConfig) error
}

type rolloutBinding[T any] struct {
	key        RolloutFlagKey
	slot       func(*RolloutsConfig) **RolloutSpec[T]
	constraint string
	check      func(*field.Path, T) field.ErrorList
}

// Register once before any validation or concurrent reload. Only static rule
// names from the generated registry reach the validator.
var constraints = func() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	err := v.RegisterValidation("notblank", validators.NotBlank)
	if err != nil {
		panic(err)
	}

	return v
}()

func bindRollout[T any](key RolloutFlagKey, slot func(*RolloutsConfig) **RolloutSpec[T], constraint string, check func(*field.Path, T) field.ErrorList) rolloutField {
	return rolloutBinding[T]{
		key:        key,
		slot:       slot,
		constraint: constraint,
		check:      check,
	}
}

// Empty v1alpha1 text defaults inherit. A matching rule must supply a value
// unless the field permits empty strings, as LXCFSDir does to disable the mount.
func (b rolloutBinding[T]) validateValue(p *field.Path, value T, isDefault bool) field.ErrorList {
	if b.constraint != "" && constraints.Var(value, b.constraint) != nil {
		if isDefault {
			return nil
		}

		return field.ErrorList{field.Required(p, "value is required")}
	}
	if b.check == nil {
		return nil
	}

	return b.check(p, value)
}

func (b rolloutBinding[T]) merge(dst, src *RolloutsConfig, record func(string)) {
	spec := *b.slot(src)
	if spec != nil {
		*b.slot(dst) = new(spec.Clone())
		record(string(b.key))
	}
}

func (b rolloutBinding[T]) compile(c *RolloutsConfig) error {
	return compileRolloutRules(*b.slot(c))
}

func (b rolloutBinding[T]) validate(c *RolloutsConfig, parent *field.Path) field.ErrorList {
	spec := *b.slot(c)
	if spec == nil {
		return nil
	}

	p := parent.Child(string(b.key))
	errs := spec.Validate(p)
	if spec.Default != nil {
		errs = append(errs, b.validateValue(p.Child("default"), *spec.Default, true)...)
	}

	for i, rule := range spec.Rules {
		errs = append(errs, b.validateValue(p.Child("rules").Index(i).Child("value"), rule.Value, false)...)
	}

	return errs
}
