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

package runtimedefinition_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation/field"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/objects/configs/runtimedefinition"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestValidate(t *testing.T) {
	t.Parallel()

	spec := field.NewPath("spec")

	t.Run("accepts a definition with a valid when expression", func(t *testing.T) {
		t.Parallel()

		def := newDef("gpu", withWhen(`hasGPU && labels["team"] == "ml"`))

		assert.Empty(t, runtimedefinition.Validate(&def.Spec, spec))
	})

	t.Run("accepts an empty definition", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, runtimedefinition.Validate(&configsv1alpha1.RuntimeDefinitionSpec{}, spec))
	})

	t.Run("rejects a when expression that does not compile", func(t *testing.T) {
		t.Parallel()

		def := newDef("broken", withWhen("labels["))

		errs := runtimedefinition.Validate(&def.Spec, spec)
		require.Len(t, errs, 1)
		assert.Equal(t, "spec.match.when", errs[0].Field)
		assert.Equal(t, field.ErrorTypeInvalid, errs[0].Type)
		assert.Contains(t, errs[0].Detail, "compile CEL expression")
	})

	t.Run("rejects a when expression that does not return a bool", func(t *testing.T) {
		t.Parallel()

		def := newDef("string", withWhen(`name + "-x"`))

		errs := runtimedefinition.Validate(&def.Spec, spec)
		require.Len(t, errs, 1)
		assert.Equal(t, "spec.match.when", errs[0].Field)
		assert.Contains(t, errs[0].Detail, "must return bool")
	})

	t.Run("rejects a when expression that names a variable the environment lacks", func(t *testing.T) {
		t.Parallel()

		def := newDef("unknown", withWhen("cluster.region == 'eu'"))

		errs := runtimedefinition.Validate(&def.Spec, spec)
		require.Len(t, errs, 1)
		assert.Equal(t, "spec.match.when", errs[0].Field)
	})

	t.Run("rejects bad glob patterns in namespaces and runtimeClasses", func(t *testing.T) {
		t.Parallel()

		def := newDef("globs")
		def.Spec.Match.Namespaces = []string{"team-*", "team-["}
		def.Spec.Match.RuntimeClasses = []string{"kata-["}

		errs := runtimedefinition.Validate(&def.Spec, spec)
		require.Len(t, errs, 2)
		assert.Equal(t, "spec.match.namespaces[1]", errs[0].Field)
		assert.Equal(t, "spec.match.runtimeClasses[0]", errs[1].Field)
	})

	t.Run("rejects invalid capabilities", func(t *testing.T) {
		t.Parallel()

		def := newDef("caps", withCapabilities(runtimedef.Capabilities{
			Docker: &runtimedef.DockerCapability{
				Disabled:   &runtimedef.DockerCapabilityDisabled{},
				Privileged: &runtimedef.DockerCapabilityPrivileged{},
			},
		}))

		errs := runtimedefinition.Validate(&def.Spec, spec)
		require.NotEmpty(t, errs)
		assert.Contains(t, errs[0].Field, "spec.capabilities.docker")
	})

	t.Run("reports every invalid field", func(t *testing.T) {
		t.Parallel()

		def := newDef("many", withWhen("labels["))
		def.Spec.Match.Namespaces = []string{"["}

		assert.Len(t, runtimedefinition.Validate(&def.Spec, spec), 2)
	})
}
