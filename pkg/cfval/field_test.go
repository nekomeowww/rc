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

	t.Run("formats set values and preserves explicit zero", func(t *testing.T) {
		t.Parallel()

		assert.False(t, cfval.Field[int]{}.Map(cfval.ToString).IsSet())
		assert.Equal(t, cfval.Explicit("0"), cfval.Explicit(0).Map(cfval.ToString))
		assert.Equal(t, cfval.Explicit("false"), cfval.Explicit(false).Map(cfval.ToString))
	})

	t.Run("round trips a string enum with rollout attribution", func(t *testing.T) {
		t.Parallel()

		type mode string

		policy := cfval.FromRollout("Block", "canary", 0)
		requested := policy.Map(cfval.As[mode])
		assert.Equal(t, mode("Block"), requested.ToValue())
		assert.Equal(t, policy, requested.Map(cfval.As[string]))
		assert.Equal(t, policy, requested.Map(cfval.ToString))
		assert.Equal(t, cfval.Explicit(mode("")), cfval.Explicit("").Map(cfval.As[mode]))
		assert.False(t, cfval.Field[string]{}.Map(cfval.As[mode]).IsSet())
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

func TestSources(t *testing.T) {
	t.Parallel()

	assert.Equal(t, cfval.SourceExplicit, cfval.Explicit(false).Source())
	assert.Equal(t, cfval.SourceDefault, cfval.Default(0).Source())
	assert.Equal(t, cfval.SourceInherited, cfval.Inherited("parent").Source())
	assert.Equal(t, cfval.SourceObserved, cfval.Observed("actual").Source())
	assert.Equal(t, cfval.SourceExplicit, cfval.Explicit("").Or(cfval.Default("fallback")).Source())
	assert.Equal(t, cfval.SourceDefault, cfval.Default("").Source())
	assert.Equal(t, cfval.SourceInherited, cfval.Inherited("").Source())
	assert.Equal(t, cfval.SourceObserved, cfval.Observed("").Source())
	assert.True(t, cfval.Of("", cfval.SourceExplicit).IsSet())
	assert.True(t, cfval.FromPtr(new(""), cfval.SourceExplicit).IsSet())
	assert.False(t, cfval.FromPtr[string](nil, cfval.SourceExplicit).IsSet())
}

func TestBy(t *testing.T) {
	t.Parallel()

	fallback := cfval.FromRollout("linux", "canary", 0)
	images := cfval.By[string, string]{
		"windows": {},
		"empty":   cfval.Default(""),
		"darwin":  cfval.Default("mac"),
	}
	assert.Equal(t, fallback, images.GetOr("linux", fallback))
	assert.False(t, images.GetOr("windows", fallback).IsSet())
	assert.Equal(t, cfval.Default(""), images.GetOr("empty", fallback))
	assert.Equal(t, "mac", images.GetOr("darwin", fallback).ToValue())
	assert.Equal(t, fallback, fallback.When(true))
	assert.False(t, fallback.When(false).IsSet())
}

func TestFieldSources(t *testing.T) {
	t.Parallel()

	base := cfval.Default(1).Or(cfval.Of(2, cfval.SourceBuiltin))
	result := cfval.Coalesce(cfval.Explicit(0), cfval.Field[int]{}, cfval.FromRollout(1, "canary", 0), base).Map(cfval.ToString)
	want := []cfval.Source{
		cfval.SourceBuiltin,
		cfval.SourceDefault,
		cfval.SourceRollout,
		cfval.SourceExplicit,
	}
	assert.Equal(t, want, result.Sources())
	assert.Equal(t, "0", result.ToValue())
	assert.Equal(t, want[:2], base.Sources())
	assert.Empty(t, cfval.Field[int]{}.Sources())
}

func TestClear(t *testing.T) {
	t.Parallel()

	cleared := cfval.FromPatch(cfval.Clear[int](), cfval.SourceExplicit)
	result := cfval.Coalesce(cleared, cfval.Default(7)).Map(cfval.ToString)
	check := assert.New(t)
	check.True(result.IsClear())
	check.Nil(result.ToPtr())
	check.Equal(cfval.SourceExplicit, result.Source())
	check.Equal([]cfval.Source{cfval.SourceDefault, cfval.SourceExplicit}, result.Sources())
}
