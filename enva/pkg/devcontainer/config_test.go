package devcontainer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testBaseImage     = "registry.example.com/base:v1"
	testGoFeatureRef  = "registry.example.com/features/go:1"
	testCommonRef     = "registry.example.com/features/common-utils:2"
	testCommonRepo    = "registry.example.com/features/common-utils"
	testOptionVersion = "version"
	testNodeFeature   = "registry.example.com/features/node:1"
	testPostCreate    = "postCreateCommand"
	testGoVersion     = "1.24.2"
)

func TestParse(t *testing.T) {
	t.Parallel()

	t.Run("parses JSONC with comments and trailing commas", func(t *testing.T) {
		t.Parallel()

		input := []byte(`{
			// Line comment with URL https://example.com/docs
			"name": "Example Dev Container",
			"image": "registry.example.com/devcontainers/base:ubuntu",
			/* Block comment
			   spanning multiple lines */
			"features": {
				"registry.example.com/features/go:1": {
					"version": "1.26",
					"cgo": false,
					"jobs": 4,
				},
				"registry.example.com/features/node:1": "22",
			},
			"remoteEnv": {
				"EDITOR": "vim",
				"APP_URL": "https://example.com/api",
				"EMPTY": "",
			},
			"postCreateCommand": "go mod download",
			"workspaceFolder": "/workspace/app",
		}`)

		cfg, err := Parse(input)
		require.NoError(t, err)

		assert.Equal(t, "registry.example.com/devcontainers/base:ubuntu", cfg.Image())
		assert.Empty(t, cfg.Dockerfile())
		assert.Equal(t, "/workspace/app", cfg.WorkspaceFolder())
		assert.Equal(t, []Feature{
			{
				Ref: testGoFeatureRef,
				Options: map[string]any{
					testOptionVersion: "1.26",
					"cgo":             false,
					"jobs":            int64(4),
				},
			},
			{
				Ref: testNodeFeature,
				Options: map[string]any{
					testOptionVersion: "22",
				},
			},
		}, cfg.Features())
		assert.Equal(t, map[string]string{
			"EDITOR":  "vim",
			"APP_URL": "https://example.com/api",
		}, cfg.RemoteEnv())
		assert.Equal(t, []LifecycleCommand{
			{
				Name: testPostCreate,
				Run:  "go mod download",
			},
		}, cfg.PostCreateCommands())
	})

	t.Run("returns the Dockerfile of a Dockerfile configuration", func(t *testing.T) {
		t.Parallel()

		for _, input := range []string{
			`{"build": {"dockerfile": "Dockerfile"}}`,
			`{"image": "registry.example.com/base:v1", "dockerFile": "Dockerfile"}`,
		} {
			cfg, err := Parse([]byte(input))
			require.NoError(t, err)
			assert.Equal(t, "Dockerfile", cfg.Dockerfile(), input)
		}
	})

	t.Run("rejects a document it cannot read", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{
				name: "a float feature option",
				input: `{
					"image": "registry.example.com/base:v1",
					"features": {"registry.example.com/features/demo:1": {"threshold": 0.75}}
				}`,
				wantErr: "float",
			},
			{
				name: "a null feature option",
				input: `{
					"image": "registry.example.com/base:v1",
					"features": {"registry.example.com/features/demo:1": {"threshold": null}}
				}`,
				wantErr: `option "threshold": must be a string, bool, or int64`,
			},
			{
				name:    "a feature whose options are an array",
				input:   `{"image": "registry.example.com/base:v1", "features": {"registry.example.com/features/demo:1": ["x"]}}`,
				wantErr: "options must be an object or string",
			},
			{
				name:    "a non-string element in a named command",
				input:   `{"image": "registry.example.com/base:v1", "postCreateCommand": {"lint": ["npm", 1]}}`,
				wantErr: "parse devcontainer.json",
			},
			{
				name:    "malformed JSONC",
				input:   `{"image": `,
				wantErr: "parse devcontainer.json",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := Parse([]byte(tc.input))
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			})
		}
	})
}

func TestConfigPostCreateCommands(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  []LifecycleCommand
	}{
		{
			name:  "runs a string as a shell command",
			input: `"npm ci && npm test"`,
			want: []LifecycleCommand{
				{
					Name: testPostCreate,
					Run:  "npm ci && npm test",
				},
			},
		},
		{
			name:  "quotes the arguments of an array",
			input: `["echo", "hello world", ""]`,
			want: []LifecycleCommand{
				{
					Name: testPostCreate,
					Run:  "echo 'hello world' ''",
				},
			},
		},
		{
			name:  "runs named commands in name order",
			input: `{"lint": ["npm", "run", "lint"], "deps": "npm ci", "blank": ""}`,
			want: []LifecycleCommand{
				{
					Name: "deps",
					Run:  "npm ci",
				},
				{
					Name: "lint",
					Run:  "npm run lint",
				},
			},
		},
		{
			name:  "drops an empty command",
			input: `"  "`,
			want:  []LifecycleCommand{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := `{"image": "registry.example.com/base:v1", "postCreateCommand": ` + tc.input + `}`
			cfg, err := Parse([]byte(input))
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.PostCreateCommands())
		})
	}
}

func TestConfigFeatures(t *testing.T) {
	t.Parallel()

	t.Run("lists features sorted by reference without metadata", func(t *testing.T) {
		t.Parallel()

		cfg, err := Parse([]byte(`{
			"image": "registry.example.com/base:v1",
			"features": {
				"registry.example.com/features/go:1": {},
				"registry.example.com/features/common-utils:2": null,
			},
		}`))
		require.NoError(t, err)
		assert.Equal(t, []Feature{
			{
				Ref: testCommonRef,
			},
			{
				Ref: testGoFeatureRef,
			},
		}, cfg.Features())
		assert.Equal(t, testBaseImage, cfg.Image())
		assert.Equal(t, "registry.example.com/base:v1", cfg.Raw().Image)
	})
}
