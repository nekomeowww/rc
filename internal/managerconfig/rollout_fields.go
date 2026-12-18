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

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// Each fixed rollout has one document key, typed slot and value check.
// Feature keys are dynamic and share the boolean rule schema. Target-specific
// fallback and application stay in ResolveForWorkspaceWithDefaults.
var rolloutFields = [...]rolloutField{
	requiredText(RolloutFlagHomeVolumeMode, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.HomeVolumeMode }, validateVolumeModeValue),
	requiredText(RolloutFlagRunnerImage, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.RunnerImage }, nil),
	requiredText(RolloutFlagRCKubeImage, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.RCKubeImage }, nil),
	declareRollout(RolloutFlagLXCFSDir, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.LXCFSDir }, validateOptionalAbsPath),
	requiredText(RolloutFlagDockerDinDImage, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.DockerDinDImage }, nil),
	requiredText(RolloutFlagDockerStorageVolumeMode, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.DockerStorageVolumeMode }, validateDockerVolumeModeValue),
	requiredText(RolloutFlagArchiveKopiaImage, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.ArchiveKopiaImage }, nil),
	declareRollout(RolloutFlagArchiveRestoreParallel, func(c *RolloutsConfig) **RolloutSpec[int] { return &c.ArchiveRestoreParallel }, validatePositiveInt),
	requiredText(RolloutFlagArchiveRestoreMode, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.ArchiveRestoreMode }, validateArchiveRestoreModeValue),
	requiredText(RolloutFlagArchiveFormat, func(c *RolloutsConfig) **RolloutSpec[string] { return &c.ArchiveFormat }, validateArchiveFormatValue),
	declareRollout(RolloutFlagArchiveAfterSuspended, func(c *RolloutsConfig) **RolloutSpec[metav1.Duration] { return &c.ArchiveAfterSuspended }, validateNonNegativeDuration),
}

// The binding retains its concrete value type across all document operations.
type rolloutField interface {
	merge(dst, src *RolloutsConfig, record func(string))
	validate(c *RolloutsConfig, parent *field.Path) field.ErrorList
	compile(c *RolloutsConfig) error
}

type rolloutBinding[T any] struct {
	key          RolloutFlagKey
	slot         func(*RolloutsConfig) **RolloutSpec[T]
	checkRule    func(*field.Path, T) field.ErrorList
	checkDefault func(*field.Path, T) field.ErrorList
}

func declareRollout[T any](key RolloutFlagKey, slot func(*RolloutsConfig) **RolloutSpec[T], check func(*field.Path, T) field.ErrorList) rolloutField {
	return rolloutBinding[T]{
		key:          key,
		slot:         slot,
		checkRule:    check,
		checkDefault: check,
	}
}

// An empty v1alpha1 default inherits, but a selected rule must supply text.
// Images need no additional validation. Empty LXCFSDir disables the mount,
// so its declaration deliberately uses the ordinary path check for both.
func requiredText(key RolloutFlagKey, slot func(*RolloutsConfig) **RolloutSpec[string], check func(*field.Path, string) field.ErrorList) rolloutField {
	validate := func(p *field.Path, value string) field.ErrorList {
		if check == nil || strings.TrimSpace(value) == "" {
			return nil
		}

		return check(p, value)
	}

	return rolloutBinding[string]{
		key:          key,
		slot:         slot,
		checkDefault: validate,
		checkRule: func(p *field.Path, value string) field.ErrorList {
			if strings.TrimSpace(value) == "" {
				return field.ErrorList{field.Required(p, "value is required")}
			}

			return validate(p, value)
		},
	}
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
		errs = append(errs, b.checkDefault(p.Child("default"), *spec.Default)...)
	}

	for i, rule := range spec.Rules {
		errs = append(errs, b.checkRule(p.Child("rules").Index(i).Child("value"), rule.Value)...)
	}

	return errs
}
