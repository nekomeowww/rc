package envspec_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestJSONSchema(t *testing.T) {
	t.Parallel()

	raw, err := envspec.JSONSchema()
	require.NoError(t, err)
	require.NotEmpty(t, raw)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))

	assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", doc["$schema"])
	assert.Equal(t, "EnvSpec v1", doc["title"])
	assert.Equal(t, "object", doc["type"])
	assert.Equal(t, false, doc["additionalProperties"])

	props, ok := doc["properties"].(map[string]any)
	require.True(t, ok)
	for _, key := range []string{
		"schemaVersion",
		"platform",
		"base",
		"system",
		"overlays",
		"userSpace",
		"runtime",
	} {
		assert.Contains(t, props, key)
	}

	defs, ok := doc["$defs"].(map[string]any)
	require.True(t, ok)

	systemDef, ok := defs["SystemSpec"].(map[string]any)
	require.True(t, ok)
	systemProps, ok := systemDef["properties"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, systemProps, "dockerfile", "V1 JSON Schema must omit system.dockerfile")
	assert.Equal(t, false, systemDef["additionalProperties"])

	enums := map[string][]any{
		"OS": {
			"linux",
			"windows",
			"darwin",
		},
		"Arch": {
			"amd64",
			"arm64",
		},
		"OverlayKind": {
			"oci",
			testPixiName,
			"proto",
			"nix",
			"weights",
		},
		"PackageManager": {
			"auto",
			"apt",
			"apk",
			"dnf",
			"pacman",
		},
		"ToolManager": {
			"auto",
			"mise",
			"proto",
		},
		"EnvValueType": {
			"literal",
			"secret",
		},
		"SchemaVersion": {
			"envspec/v1",
		},
	}
	for name, want := range enums {
		def, ok := defs[name].(map[string]any)
		require.True(t, ok, "missing $defs/%s", name)
		assert.Equal(t, "string", def["type"], name)
		assert.Equal(t, want, def["enum"], name)
	}
}
