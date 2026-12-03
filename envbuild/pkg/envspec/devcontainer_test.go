package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestCompileDevContainer(t *testing.T) {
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
			},
			"postCreateCommand": "go mod download",
			"workspaceFolder": "/workspace/app",
		}`)

		spec, err := envspec.CompileDevContainer(input)
		require.NoError(t, err)
		require.NotNil(t, spec)

		assert.Equal(t, envspec.SchemaVersionV1, spec.SchemaVersion)
		assert.Equal(t, envspec.OSLinux, spec.Platform.OS)
		assert.Equal(t, envspec.ArchAMD64, spec.Platform.Arch)
		assert.Equal(t, "registry.example.com/devcontainers/base:ubuntu", spec.Base.Image)
		assert.Equal(t, "/workspace/app", spec.Runtime.Workdir)

		require.NotNil(t, spec.System)
		require.Len(t, spec.System.Layers, 2)
		assert.Equal(t, "registry.example.com/features/go:1", spec.System.Layers[0].Feature.Ref)
		assert.Equal(t, envspec.StringOption("1.26"), spec.System.Layers[0].Feature.With["version"])
		assert.Equal(t, envspec.BoolOption(false), spec.System.Layers[0].Feature.With["cgo"])
		assert.Equal(t, envspec.Int64Option(4), spec.System.Layers[0].Feature.With["jobs"])

		assert.Equal(t, "registry.example.com/features/node:1", spec.System.Layers[1].Feature.Ref)
		assert.Equal(t, envspec.StringOption("22"), spec.System.Layers[1].Feature.With["version"])

		assert.Equal(t, envspec.EnvValue{
			Type:  envspec.EnvValueTypeLiteral,
			Value: "https://example.com/api",
		}, spec.Runtime.Env["APP_URL"])

		require.NotNil(t, spec.UserSpace)
		require.Len(t, spec.UserSpace.Setup, 1)
		assert.Equal(t, "postCreateCommand", spec.UserSpace.Setup[0].Name)
		assert.Equal(t, "go mod download", spec.UserSpace.Setup[0].Run)
	})

	t.Run("compiles an array and an object postCreateCommand", func(t *testing.T) {
		t.Parallel()

		arrayInput := []byte(`{
			"image": "registry.example.com/base:v1",
			"postCreateCommand": ["echo", "hello world"]
		}`)
		specArr, err := envspec.CompileDevContainer(arrayInput)
		require.NoError(t, err)
		require.NotNil(t, specArr.UserSpace)
		require.Len(t, specArr.UserSpace.Setup, 1)
		assert.Equal(t, "echo 'hello world'", specArr.UserSpace.Setup[0].Run)

		mapInput := []byte(`{
			"image": "registry.example.com/base:v1",
			"postCreateCommand": {
				"deps": "npm ci",
				"lint": ["npm", "run", "lint"]
			}
		}`)
		specMap, err := envspec.CompileDevContainer(mapInput)
		require.NoError(t, err)
		require.NotNil(t, specMap.UserSpace)
		require.Len(t, specMap.UserSpace.Setup, 2)
		assert.Equal(t, "deps", specMap.UserSpace.Setup[0].Name)
		assert.Equal(t, "npm ci", specMap.UserSpace.Setup[0].Run)
		assert.Equal(t, "lint", specMap.UserSpace.Setup[1].Name)
		assert.Equal(t, "npm run lint", specMap.UserSpace.Setup[1].Run)
	})

	t.Run("rejects a Dockerfile and a float feature option", func(t *testing.T) {
		t.Parallel()

		dockerfileInput := []byte(`{
			"build": { "dockerfile": "Dockerfile" }
		}`)
		_, err := envspec.CompileDevContainer(dockerfileInput)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dockerfile")

		floatInput := []byte(`{
			"image": "registry.example.com/base:v1",
			"features": {
				"registry.example.com/features/demo:1": {
					"threshold": 0.75
				}
			}
		}`)
		_, err = envspec.CompileDevContainer(floatInput)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "float")
	})
}
