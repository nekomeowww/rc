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

package configvalue_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cv "github.com/nekomeowww/rc/pkg/configvalue"
)

func TestDecision(t *testing.T) {
	t.Parallel()

	t.Run("preserves explicit zero through selection", func(t *testing.T) {
		t.Parallel()

		empty := cv.FromPtr[int](nil, cv.SourceExplicit)
		assert.Nil(t, empty.ToPtr())
		assert.False(t, empty.IsSet())
		assert.False(t, empty.IsDefault())
		assert.Equal(t, -1, empty.Bucket())

		zero := cv.FromPtr(new(int), cv.SourceExplicit)
		chosen := cv.Coalesce(empty, zero, cv.Of(1, cv.SourceDefault))
		assert.True(t, chosen.IsExplicit())
		require.NotNil(t, chosen.ToPtr())
		assert.Zero(t, *chosen.ToPtr())
		assert.False(t, cv.Of(false, cv.SourceExplicit).Or(cv.Of(true, cv.SourceBuiltin)).ToValue())
		assert.Empty(t, cv.Of("", cv.SourceExplicit).Or(cv.Of("fallback", cv.SourceDefault)).ToValue())
	})

	t.Run("maps only set candidates and retains attribution", func(t *testing.T) {
		t.Parallel()

		calls := 0
		convert := func(v []string) int {
			calls++
			return len(v)
		}
		assert.False(t, cv.Coalesce[[]string]().Map(convert).IsSet())

		choice := cv.FromRollout([]string{"item"}, "canary", 0)
		mapped := cv.Coalesce(choice, cv.Of([]string{"item"}, cv.SourceDefault)).Map(convert)

		assert.Equal(t, 1, calls)
		assert.Equal(t, 1, mapped.ToValue())
		assert.Equal(t, cv.SourceRollout, mapped.Source())
		assert.Equal(t, "canary", mapped.MatchedRule())
		assert.Zero(t, mapped.Bucket())
		assert.False(t, mapped.IsDefault())
	})
}

func TestNamedDefaultRule(t *testing.T) {
	t.Parallel()

	d := cv.FromRollout("Block", "default", 0)
	assert.False(t, d.IsDefault())
	assert.Equal(t, 0, d.Bucket())
}
