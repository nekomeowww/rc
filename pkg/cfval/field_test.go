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

package cfval_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/cfval"
)

func TestField(t *testing.T) {
	t.Parallel()

	t.Run("preserves explicit zero through selection", func(t *testing.T) {
		t.Parallel()

		empty := cfval.FromPtr[int](nil, cfval.SourceExplicit)
		assert.Nil(t, empty.ToPtr())
		assert.False(t, empty.IsSet())
		assert.False(t, empty.IsDefault())
		assert.Equal(t, -1, empty.Bucket())

		zero := cfval.FromPtr(new(int), cfval.SourceExplicit)
		chosen := cfval.Coalesce(empty, zero, cfval.Of(1, cfval.SourceDefault))
		assert.True(t, chosen.IsExplicit())
		require.NotNil(t, chosen.ToPtr())
		assert.Zero(t, *chosen.ToPtr())
		assert.False(t, cfval.Of(false, cfval.SourceExplicit).Or(cfval.Of(true, cfval.SourceBuiltin)).ToValue())
		assert.Empty(t, cfval.Of("", cfval.SourceExplicit).Or(cfval.Of("fallback", cfval.SourceDefault)).ToValue())
	})

	t.Run("maps only set candidates and retains attribution", func(t *testing.T) {
		t.Parallel()

		calls := 0
		convert := func(v []string) int {
			calls++
			return len(v)
		}
		assert.False(t, cfval.Coalesce[[]string]().Map(convert).IsSet())

		choice := cfval.FromRollout([]string{"item"}, "canary", 0)
		mapped := cfval.Coalesce(choice, cfval.Of([]string{"item"}, cfval.SourceDefault)).Map(convert)

		assert.Equal(t, 1, calls)
		assert.Equal(t, 1, mapped.ToValue())
		assert.Equal(t, cfval.SourceRollout, mapped.Source())
		assert.Equal(t, "canary", mapped.MatchedRule())
		assert.Zero(t, mapped.Bucket())
		assert.False(t, mapped.IsDefault())
	})
}

func TestNamedDefaultRule(t *testing.T) {
	t.Parallel()

	f := cfval.FromRollout("Block", "default", 0)
	assert.False(t, f.IsDefault())
	assert.Equal(t, 0, f.Bucket())
}
