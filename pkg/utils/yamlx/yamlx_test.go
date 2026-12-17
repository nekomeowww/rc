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

package yamlx_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/utils/yamlx"
)

type testItem struct {
	Name  string `json:"name"`
	Value int    `json:"value"`
}

func TestMarshalSorted(t *testing.T) {
	t.Parallel()

	t.Run("sorts entries deterministically without mutating caller slice", func(t *testing.T) {
		t.Parallel()

		input := []testItem{
			{
				Name:  "zeta",
				Value: 2,
			},
			{
				Name:  "alpha",
				Value: 1,
			},
		}

		data, err := yamlx.MarshalSorted("items", input, func(item testItem) string { return item.Name })
		require.NoError(t, err)
		assert.Equal(t, "items:\n- name: alpha\n  value: 1\n- name: zeta\n  value: 2\n", string(data))
		assert.Equal(t, "zeta", input[0].Name, "caller slice must not be mutated")
	})

	t.Run("marshals nil slice as empty YAML sequence", func(t *testing.T) {
		t.Parallel()

		data, err := yamlx.MarshalSorted[testItem]("items", nil, func(item testItem) string { return item.Name })
		require.NoError(t, err)
		assert.Equal(t, "items: []\n", string(data))
	})

	t.Run("rejects nil name function when multiple entries need sorting", func(t *testing.T) {
		t.Parallel()

		input := []testItem{
			{
				Name:  "zeta",
				Value: 2,
			},
			{
				Name:  "alpha",
				Value: 1,
			},
		}

		data, err := yamlx.MarshalSorted("items", input, nil)
		require.Error(t, err)
		assert.Nil(t, data)
		assert.Contains(t, err.Error(), "name function is required")
	})

	t.Run("allows nil name function for single entry", func(t *testing.T) {
		t.Parallel()

		data, err := yamlx.MarshalSorted("items", []testItem{{Name: "only", Value: 1}}, nil)
		require.NoError(t, err)
		assert.Equal(t, "items:\n- name: only\n  value: 1\n", string(data))
	})

	t.Run("returns error when yaml marshaling fails", func(t *testing.T) {
		t.Parallel()

		type unmarshalableItem struct {
			Unsupported func() `json:"unsupported"`
		}

		data, err := yamlx.MarshalSorted(
			"items",
			[]unmarshalableItem{
				{
					Unsupported: func() {},
				},
			},
			nil,
		)
		require.Error(t, err)
		assert.Nil(t, data)
		assert.Contains(t, err.Error(), "marshal sorted yaml items")
	})
}
