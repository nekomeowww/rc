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
	"cmp"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/cfval"
)

func TestLayers(t *testing.T) {
	t.Parallel()

	t.Run("selects explicit false in caller order and skips absent sources", func(t *testing.T) {
		t.Parallel()

		layers := cfval.Layers[int, *bool]{
			{Source: 9, Data: new(true)},
			{Source: 5},
			{Source: 1, Data: new(false)},
		}
		result := layers.ResolvePtr(func(v *bool) *bool { return v })
		check := assert.New(t)
		check.Equal(new(false), result.ToPtr())
		check.Equal(1, result.Source())
		sources := result.Sources()
		require.Len(t, sources, 2)
		sources[0] = 100

		check.Equal([]int{9, 1}, result.Sources())
	})

	type patch = cfval.Patch[int]

	type assignment = cfval.Assignment[string, int]

	read := func(p patch) patch { return p }
	layers := cfval.Layers[string, patch]{
		{Source: "base", Data: cfval.Set(10)},
		{Source: "request", Data: cfval.Set(20)},
	}

	t.Run("keeps attribution when a merge chooses the lower value", func(t *testing.T) {
		t.Parallel()

		result, err := layers.ResolveWith(read, func(lower, higher assignment) (assignment, error) {
			return lower, nil
		})
		require.NoError(t, err)
		check := assert.New(t)
		check.Equal(10, result.ToValue())
		check.Equal("base", result.Source())
		check.Equal([]string{"base", "request"}, result.Sources())
	})

	t.Run("clear blocks inheritance and permits a later zero", func(t *testing.T) {
		t.Parallel()

		stack := cfval.Layers[string, patch]{
			layers[0],
			{Source: "remove", Data: cfval.Clear[int]()},
			{Source: "omitted"},
			{Source: "reset", Data: cfval.Set(0)},
		}
		check := assert.New(t)
		check.False(stack[:0].Resolve(read).IsClear())
		cleared := stack[:3].Resolve(read)
		check.True(cleared.IsClear())
		check.Nil(cleared.ToPtr())
		check.Equal("remove", cleared.Source())
		check.Equal(new(0), stack.Resolve(read).ToPtr())
	})

	t.Run("rejects a conflict without exposing a partial result", func(t *testing.T) {
		t.Parallel()

		conflict := errors.New("conflicting assignments")
		result, err := layers.ResolveWith(read, func(lower, higher assignment) (assignment, error) {
			return lower, conflict
		})
		require.ErrorIs(t, err, conflict)
		assert.False(t, result.IsSet())
	})
}

func TestPrecedence(t *testing.T) {
	t.Parallel()

	type origin struct {
		name     string
		priority int
	}

	layers := cfval.Layers[origin, *int]{
		{Source: origin{"first", 20}, Data: new(2)},
		{Source: origin{"initial", 10}, Data: new(1)},
		{Source: origin{"last", 20}, Data: new(3)},
	}
	ordered := layers.Ordered(func(a, b origin) int { return cmp.Compare(a.priority, b.priority) })
	value := ordered.ResolvePtr(func(v *int) *int { return v }).Map(cfval.ToString)
	check := assert.New(t)
	check.Equal("3", value.ToValue())
	check.Equal("last", value.Source().name)
	check.Equal([]origin{layers[1].Source, layers[0].Source, layers[2].Source}, value.Sources())
	check.Equal("first", layers[0].Source.name)
}

func TestPatchOption(t *testing.T) {
	t.Parallel()
	check := assert.New(t)
	check.True(cfval.PatchFromPtr[bool](nil).ToOption().IsAbsent())
	check.Equal(new(false), cfval.PatchFromPtr(new(false)).ToOption().ToPointer())
	check.Equal(new(0), cfval.Set(0).ToOption().ToPointer())
	check.True(cfval.Clear[int]().ToOption().IsAbsent())
	check.True(cfval.Clear[int]().IsClear())
}
