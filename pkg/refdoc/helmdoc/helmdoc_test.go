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

package helmdoc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/refdoc/helmdoc"
)

const values = `# -- Chart CRDs.
crds:
  # -- Install CRDs.
  enabled: true

# A document preface that belongs to no key.

replicas: 1

# Optional definitions.
#
# Example:
# definitions:
#   - name: x
definitions: []

image:
  # Defaults to <appVersion>.
  tag: ""
  pullPolicy: IfNotPresent  # a line comment

nodeSelector:
  kubernetes.io/os: linux

script: |
  line one
  line two
`

func TestParse(t *testing.T) {
	t.Parallel()

	parsed, err := helmdoc.Parse([]byte(values))
	require.NoError(t, err)

	byPath := make(map[string]helmdoc.Value)
	for _, value := range parsed {
		byPath[value.Path] = value
	}

	t.Run("reads the comment above a key", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "Install CRDs.", byPath["crds.enabled"].Description)
		assert.Equal(t, "bool", byPath["crds.enabled"].Type)
		assert.Equal(t, "true", byPath["crds.enabled"].Default)
	})

	t.Run("drops a comment separated by a blank line", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, byPath["replicas"].Description)
		assert.Equal(t, "int", byPath["replicas"].Type)
	})

	t.Run("drops a commented-out example", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "Optional definitions.", byPath["definitions"].Description)
		assert.Equal(t, "[]", byPath["definitions"].Default)
	})

	t.Run("expands a settings object", func(t *testing.T) {
		t.Parallel()

		assert.True(t, byPath["image"].Expanded)
		assert.Empty(t, byPath["image"].Default)
		assert.Equal(t, "\"IfNotPresent\"", byPath["image.pullPolicy"].Default)
		assert.Empty(t, byPath["image.pullPolicy"].Description)
	})

	t.Run("keeps a data map as one value", func(t *testing.T) {
		t.Parallel()

		assert.False(t, byPath["nodeSelector"].Expanded)
		assert.JSONEq(t, `{"kubernetes.io/os":"linux"}`, byPath["nodeSelector"].Default)
	})

	t.Run("renders a block string as JSON", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "\"line one\\nline two\\n\"", byPath["script"].Default)
	})
}

func TestRender(t *testing.T) {
	t.Parallel()

	t.Run("rejects values that are not a mapping", func(t *testing.T) {
		t.Parallel()

		_, err := helmdoc.Render(helmdoc.Page{
			Values: []byte("- a\n"),
		})
		require.Error(t, err)
	})

	page, err := helmdoc.Render(helmdoc.Page{
		Title:  "Values",
		Values: []byte(values),
	})
	require.NoError(t, err)

	out := string(page)
	assert.Contains(t, out, "| `replicas` | int | `1` | — |")
	assert.Contains(t, out, "## `image` {#values-image}")
	assert.Contains(t, out, "| `image.tag` | string | `\"\"` | Defaults to &lt;appVersion&gt;. |")
	assert.Contains(t, out, "## `crds` {#values-crds}\n\nChart CRDs.\n")
}
