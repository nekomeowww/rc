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

package cfvalgen_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/cfval/cfvalgen"
)

func fixture(t *testing.T, src string) cfvalgen.Config {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/fixture\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.go"), []byte("package fixture\n"+src), 0o600))

	return cfvalgen.Config{Dir: dir, Type: "Config", EmptyStringsInherit: true}
}

func TestGenerate(t *testing.T) {
	t.Parallel()
	t.Run("generates from a clean checkout with unresolved references", func(t *testing.T) {
		t.Parallel()

		src := "type ModeName string\ntype Config struct{ Mode ModeName `json:\"mode\"`; Enabled *bool `json:\"enabled\"` }\nfunc main(){resolveConfig()}"
		config := fixture(t, src)

		first, err := cfvalgen.Generate(config)
		require.NoError(t, err)
		assert.Contains(t, string(first), "layers.Resolve(fields.Mode).ToValue()")
		assert.Contains(t, string(first), "layers.Resolve(fields.Enabled).ToPtr()")

		second, err := cfvalgen.Generate(config)
		require.NoError(t, err)
		assert.Equal(t, first, second)
	})

	t.Run("disambiguates same-name imports in generic arguments", func(t *testing.T) {
		t.Parallel()
		config := fixture(t, `
import (
 html "html/template"
 text "text/template"
)
type Pair[A, B any] struct {
 First A
 Second B
}
type Config struct {
 Templates *Pair[html.HTML, text.FuncMap] `+"`json:\"templates\" cfval:\"clone=clonePair\"`"+`
}
`)
		src, err := cfvalgen.Generate(config)
		require.NoError(t, err)
		check := assert.New(t)
		check.Contains(string(src), `"html/template"`)
		check.Contains(string(src), `template1 "text/template"`)
		check.Contains(string(src), "Pair[template.HTML, template1.FuncMap]")
	})

	for _, tc := range []struct{ name, fields, want string }{
		{"propagates errors in nested type expressions", "Items map[string][]func() `json:\"items\" cfval:\"clone=copyItems\"`", "use a named type for func()"},
		{"requires a collection strategy", "Items []string `json:\"items\"`", "declare a clone or resolver"},
		{"rejects ambiguous zeros", "Enabled bool `json:\"enabled\"`", "use a pointer"},
		{"rejects recursive sections", "Nested *Config `json:\"nested\"`", "recursive section"},
		{"rejects duplicate paths", "A string `json:\"a\"`; B string `json:\"a\"`", "unique JSON name"},
		{"rejects unknown policies", "A string `json:\"a\" cfval:\"noop\"`", "invalid cfval policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config := fixture(t, "type Config struct{"+tc.fields+"}")
			_, err := cfvalgen.Generate(config)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// ROOT CAUSE:
//
// Jennifer's Clone retains a reference to the original statement. Appending a
// leaf to the original changed a parent guard into a dereference of that leaf.
// Extend a fresh statement instead so each guard stops at its own parent.
func TestProjection(t *testing.T) {
	t.Parallel()
	config := fixture(t, `
type Storage struct { Size *int }
type Source struct { Storage *Storage }
type Target struct { Size *int }
`)
	config.Type = ""
	config.Projects = []cfvalgen.Projection{
		{
			Name:   "project",
			From:   "Source",
			To:     "Target",
			Fields: []cfvalgen.Mapping{{From: "Storage.Size", To: "Size"}},
		},
	}
	src, err := cfvalgen.Generate(config)
	require.NoError(t, err)
	assert.Contains(t, string(src), "if src.Storage != nil {")
	assert.Contains(t, string(src), "out.Size = src.Storage.Size")
}

func TestGenerationModes(t *testing.T) {
	t.Parallel()
	t.Run("only emits independent copies", func(t *testing.T) {
		t.Parallel()
		config := fixture(t, "type Config struct { Enabled bool `json:\"enabled\"` }")
		config.CloneOnly = true
		src, err := cfvalgen.Generate(config)
		require.NoError(t, err)
		assert.Contains(t, string(src), "func cloneConfig(")
		assert.NotContains(t, string(src), "resolveConfig")
		assert.NotContains(t, string(src), "cfvalutils")
	})
	t.Run("selects fields without traversing unrelated references", func(t *testing.T) {
		t.Parallel()
		config := fixture(t, "type Config struct { Enabled *bool `json:\"enabled\"`; Other []int }")
		config.Type = ""
		config.Fields = []cfvalgen.Selection{{Name: "fields", Type: "Config", Fields: []string{"Enabled"}}}
		src, err := cfvalgen.Generate(config)
		require.NoError(t, err)
		assert.Contains(t, string(src), "cfv.Field[*Config, bool]")
		assert.NotContains(t, string(src), "Other")
		assert.NotContains(t, string(src), "cloneConfig")
	})
	t.Run("rejects incompatible projections", func(t *testing.T) {
		t.Parallel()
		config := fixture(t, "type Source struct{Enabled string};type Target struct{Enabled *bool}")
		config.Type = ""
		config.Projects = []cfvalgen.Projection{
			{
				Name:   "project",
				From:   "Source",
				To:     "Target",
				Fields: []cfvalgen.Mapping{{To: "Enabled"}},
			},
		}
		_, err := cfvalgen.Generate(config)
		require.ErrorContains(t, err, "cannot assign")
	})
}
