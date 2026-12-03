package devcontainer_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/devcontainer"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testBaseImage     = "registry.example.com/base:v1"
	testGoFeatureRef  = "registry.example.com/features/go:1"
	testCommonRef     = "registry.example.com/features/common-utils:2"
	testCommonRepo    = "registry.example.com/features/common-utils"
	testOptionVersion = "version"
	testNodeFeature   = "registry.example.com/features/node:1"
	testPostCreate    = "postCreateCommand"
)

func TestCompileEnvSpec(t *testing.T) {
	t.Parallel()

	t.Run("compiles JSONC with comments and trailing commas", func(t *testing.T) {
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

		spec, err := devcontainer.CompileEnvSpec(input)
		require.NoError(t, err)
		require.NotNil(t, spec)

		assert.Equal(t, envspec.SchemaVersionV1, spec.SchemaVersion)
		assert.Equal(t, envspec.OSLinux, spec.Platform.OS)
		assert.Equal(t, envspec.ArchAMD64, spec.Platform.Arch)
		assert.Equal(t, "registry.example.com/devcontainers/base:ubuntu", spec.Base.Image)
		assert.Equal(t, "/workspace/app", spec.Runtime.Workdir)

		require.NotNil(t, spec.System)
		assert.Equal(t, []envspec.SystemLayer{
			{
				Feature: &envspec.DevContainerFeature{
					Ref: testGoFeatureRef,
					With: map[string]envspec.OptionValue{
						testOptionVersion: envspec.StringOption("1.26"),
						"cgo":             envspec.BoolOption(false),
						"jobs":            envspec.Int64Option(4),
					},
				},
			},
			{
				Feature: &envspec.DevContainerFeature{
					Ref: testNodeFeature,
					With: map[string]envspec.OptionValue{
						testOptionVersion: envspec.StringOption("22"),
					},
				},
			},
		}, spec.System.Layers)

		assert.Equal(t, map[string]envspec.EnvValue{
			"EDITOR": {
				Type:  envspec.EnvValueTypeLiteral,
				Value: "vim",
			},
			"APP_URL": {
				Type:  envspec.EnvValueTypeLiteral,
				Value: "https://example.com/api",
			},
		}, spec.Runtime.Env)

		require.NotNil(t, spec.UserSpace)
		assert.Equal(t, []envspec.LifecycleStep{
			{
				Name: testPostCreate,
				Run:  "go mod download",
			},
		}, spec.UserSpace.Setup)
	})

	t.Run("leaves optional sections empty for an image alone", func(t *testing.T) {
		t.Parallel()

		spec, err := devcontainer.CompileEnvSpec([]byte(`{"image": "registry.example.com/base:v1"}`))
		require.NoError(t, err)
		assert.Nil(t, spec.System)
		assert.Nil(t, spec.UserSpace)
		assert.Empty(t, spec.Runtime.Env)
		assert.Empty(t, spec.Runtime.Workdir)
	})

	t.Run("rejects a configuration it cannot build", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{
				name:    "a build.dockerfile",
				input:   `{"build": {"dockerfile": "Dockerfile"}}`,
				wantErr: "dockerfile",
			},
			{
				name:    "a legacy dockerFile next to an image",
				input:   `{"image": "registry.example.com/base:v1", "dockerFile": "Dockerfile"}`,
				wantErr: "dockerfile",
			},
			{
				name:    "a Compose configuration",
				input:   `{"dockerComposeFile": "compose.yaml", "service": "app"}`,
				wantErr: "non-empty image",
			},
			{
				name: "a float feature option",
				input: `{
					"image": "registry.example.com/base:v1",
					"features": {"registry.example.com/features/demo:1": {"threshold": 0.75}}
				}`,
				wantErr: "float",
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

				_, err := devcontainer.CompileEnvSpec([]byte(tc.input))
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
		want  []devcontainer.LifecycleCommand
	}{
		{
			name:  "runs a string as a shell command",
			input: `"npm ci && npm test"`,
			want: []devcontainer.LifecycleCommand{
				{
					Name: testPostCreate,
					Run:  "npm ci && npm test",
				},
			},
		},
		{
			name:  "quotes the arguments of an array",
			input: `["echo", "hello world", ""]`,
			want: []devcontainer.LifecycleCommand{
				{
					Name: testPostCreate,
					Run:  "echo 'hello world' ''",
				},
			},
		},
		{
			name:  "runs named commands in name order",
			input: `{"lint": ["npm", "run", "lint"], "deps": "npm ci", "blank": ""}`,
			want: []devcontainer.LifecycleCommand{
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
			want:  []devcontainer.LifecycleCommand{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			input := `{"image": "registry.example.com/base:v1", "postCreateCommand": ` + tc.input + `}`
			cfg, err := devcontainer.Parse([]byte(input))
			require.NoError(t, err)
			assert.Equal(t, tc.want, cfg.PostCreateCommands())
		})
	}
}

func TestConfigFeatures(t *testing.T) {
	t.Parallel()

	t.Run("lists features sorted by reference without metadata", func(t *testing.T) {
		t.Parallel()

		cfg, err := devcontainer.Parse([]byte(`{
			"image": "registry.example.com/base:v1",
			"features": {
				"registry.example.com/features/go:1": {},
				"registry.example.com/features/common-utils:2": null,
			},
		}`))
		require.NoError(t, err)
		assert.Equal(t, []devcontainer.Feature{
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
