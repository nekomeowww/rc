package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestSystemSpec(t *testing.T) {
	t.Parallel()

	t.Run("rejects system.dockerfile in JSON", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`{
			"schemaVersion": "envspec/v1",
			"platform": {"os": "linux", "arch": "amd64"},
			"base": {"image": "registry.example.com/base:v1"},
			"system": {
				"dockerfile": {"path": "Dockerfile"}
			}
		}`)

		_, err := envspec.ParseJSON(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "system.dockerfile")
	})

	t.Run("rejects system.dockerfile in YAML", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: registry.example.com/base:v1
system:
  dockerfile:
    path: Dockerfile
`)

		_, err := envspec.ParseYAML(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "system.dockerfile")
	})
}
