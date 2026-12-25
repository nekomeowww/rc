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

	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

func TestNewDefinitions(t *testing.T) {
	t.Parallel()

	t.Run("makes a definition accepted at its generation a candidate", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""), newDef("placement", withWhen(`name == "dev"`)))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Equal(t, &runtimedef.AppliedDefinition{Name: "placement", Generation: 1}, decision.Plan.Applied)
		assert.Empty(t, decision.Skipped)
	})

	t.Run("skips a definition the controller has not validated yet", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""), newUnvalidatedDef("fresh", withPriority(5)))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Nil(t, decision.Plan.Applied)
		assert.Equal(t, []runtimedef.SkippedDefinition{{
			Name:   "fresh",
			Reason: "RuntimeDefinition has not been validated yet",
		}}, decision.Skipped)
	})

	t.Run("skips a definition accepted only at an older generation", func(t *testing.T) {
		t.Parallel()

		def := newDef("edited")
		def.Generation = 2

		decision := resolve(workspace(""), def)

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Nil(t, decision.Plan.Applied)
		assert.Equal(t, []runtimedef.SkippedDefinition{{
			Name:   "edited",
			Reason: "RuntimeDefinition generation 2 has not been validated yet",
		}}, decision.Skipped)
	})

	t.Run("skips a rejected definition with the message of its Accepted condition", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""), newDef("broken", rejected()))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Nil(t, decision.Plan.Applied)
		assert.Equal(t, []runtimedef.SkippedDefinition{{Name: "broken", Reason: brokenWhenMessage}}, decision.Skipped)
	})

	t.Run("ignores the when expression of a rejected definition when listing it as skipped", func(t *testing.T) {
		t.Parallel()

		def := newUnvalidatedDef("broken", withWhen("labels["))
		k8stest.RejectRuntimeDefinition(&def, brokenWhenMessage)

		decision := resolve(workspace(""), def)

		require.Len(t, decision.Skipped, 1)
		assert.Equal(t, "broken", decision.Skipped[0].Name)
	})

	// An accepted definition whose expression this manager cannot compile
	// happens while a newer manager with a different CEL environment starts
	// and its controller has not re-validated the definition yet.
	t.Run("skips an accepted definition whose when expression does not compile here", func(t *testing.T) {
		t.Parallel()

		decision := resolve(workspace(""), newDef("stale", withWhen("labels[")))

		require.True(t, decision.Resolved(), decision.Rejection)
		assert.Nil(t, decision.Plan.Applied)
		require.Len(t, decision.Skipped, 1)
		assert.Equal(t, "stale", decision.Skipped[0].Name)
		assert.Contains(t, decision.Skipped[0].Reason, "spec.match.when")
	})
}
