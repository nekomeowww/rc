package envspec_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestOptionValue(t *testing.T) {
	t.Parallel()

	t.Run("rejects a float option in JSON", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`{
			"schemaVersion": "envspec/v1",
			"platform": {"os": "linux", "arch": "amd64"},
			"base": {"image": "registry.example.com/base:v1"},
			"system": {
				"layers": [
					{
						"feature": {
							"ref": "registry.example.com/features/python:1",
							"with": {
								"ratio": 1.5
							}
						}
					}
				]
			}
		}`)

		_, err := envspec.ParseJSON(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "float")
	})

	t.Run("rejects a float option in YAML", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: registry.example.com/base:v1
system:
  layers:
    - feature:
        ref: registry.example.com/features/python:1
        with:
          ratio: 3.14
`)

		_, err := envspec.ParseYAML(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "float")
	})

	t.Run("round-trips option values through JSON and YAML", func(t *testing.T) {
		t.Parallel()

		input := envspec.DevContainerFeature{
			Ref: "registry.example.com/features/demo:1",
			With: map[string]envspec.OptionValue{
				"str":  envspec.StringOption("hello"),
				"flag": envspec.BoolOption(true),
				"num":  envspec.Int64Option(42),
			},
		}

		jsonBytes, err := json.Marshal(input)
		require.NoError(t, err)
		var fromJSON envspec.DevContainerFeature
		require.NoError(t, json.Unmarshal(jsonBytes, &fromJSON))
		assert.Equal(t, input, fromJSON)

		yamlBytes, err := yaml.Marshal(input)
		require.NoError(t, err)
		var fromYAML envspec.DevContainerFeature
		require.NoError(t, yaml.Unmarshal(yamlBytes, &fromYAML))
		assert.Equal(t, input, fromYAML)
	})
}
