package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
)

const (
	testNodeFeatureRef = "registry.example.com/features/node:1"
	testOptionVersion  = "version"
	testOptionCGO      = "cgo"
	testOptionJobs     = "jobs"
)

// parseDevcontainer parses a devcontainer.json document for a test.
func parseDevcontainer(t *testing.T, data string) *devcontainer.Config {
	t.Helper()

	cfg, err := devcontainer.Parse([]byte(data))
	require.NoError(t, err)

	return cfg
}

func TestNewFromDevcontainer(t *testing.T) {
	t.Parallel()

	t.Run("converts JSONC with comments and trailing commas", func(t *testing.T) {
		t.Parallel()

		cfg := parseDevcontainer(t, `{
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

		spec, err := NewFromDevcontainer(cfg)
		require.NoError(t, err)
		require.NotNil(t, spec)

		assert.Equal(t, SchemaVersionV1, spec.SchemaVersion)
		assert.Equal(t, OSLinux, spec.Platform.OS)
		assert.Equal(t, ArchAMD64, spec.Platform.Arch)
		assert.Equal(t, "registry.example.com/devcontainers/base:ubuntu", spec.Base.Image)
		assert.Equal(t, "/workspace/app", spec.Runtime.Workdir)

		require.NotNil(t, spec.System)
		assert.Equal(t, []SystemLayer{
			{
				Feature: &DevContainerFeature{
					Ref: testGoFeatureRef,
					With: map[string]OptionValue{
						testOptionVersion: NewStringOption("1.26"),
						testOptionCGO:     NewBoolOption(false),
						testOptionJobs:    NewInt64Option(4),
					},
				},
			},
			{
				Feature: &DevContainerFeature{
					Ref: testNodeFeatureRef,
					With: map[string]OptionValue{
						testOptionVersion: NewStringOption("22"),
					},
				},
			},
		}, spec.System.Layers)

		assert.Equal(t, map[string]EnvValue{
			"EDITOR": {
				Type:  EnvValueTypeLiteral,
				Value: "vim",
			},
			"APP_URL": {
				Type:  EnvValueTypeLiteral,
				Value: "https://example.com/api",
			},
		}, spec.Runtime.Env)

		require.NotNil(t, spec.UserSpace)
		assert.Equal(t, []LifecycleStep{
			{
				Name: "postCreateCommand",
				Run:  "go mod download",
			},
		}, spec.UserSpace.Setup)
	})

	t.Run("leaves optional sections empty for an image alone", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDevcontainer(parseDevcontainer(t, `{"image": "registry.example.com/base:v1"}`))
		require.NoError(t, err)
		assert.Nil(t, spec.System)
		assert.Nil(t, spec.UserSpace)
		assert.Empty(t, spec.Runtime.Env)
		assert.Empty(t, spec.Runtime.Workdir)
	})

	t.Run("targets the platform WithPlatform sets", func(t *testing.T) {
		t.Parallel()

		platform := PlatformSpec{
			OS:   OSLinux,
			Arch: ArchARM64,
		}
		spec, err := NewFromDevcontainer(
			parseDevcontainer(t, `{"image": "registry.example.com/base:v1"}`),
			WithPlatform(platform),
		)
		require.NoError(t, err)
		assert.Equal(t, platform, spec.Platform)
	})

	t.Run("rejects a configuration it cannot build", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name    string
			input   string
			opts    []Option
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
				name:  "a platform EnvSpec v1 does not support",
				input: `{"image": "registry.example.com/base:v1"}`,
				opts: []Option{
					WithPlatform(PlatformSpec{
						OS:   "plan9",
						Arch: ArchAMD64,
					}),
				},
				wantErr: "platform.os",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewFromDevcontainer(parseDevcontainer(t, tc.input), tc.opts...)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			})
		}
	})

	t.Run("rejects a nil configuration", func(t *testing.T) {
		t.Parallel()

		_, err := NewFromDevcontainer(nil)
		require.Error(t, err)
	})
}

func TestNewDevContainerFeature(t *testing.T) {
	t.Parallel()

	t.Run("round-trips through a Dev Container Feature", func(t *testing.T) {
		t.Parallel()

		ref := DevContainerFeature{
			Ref: testGoFeatureRef,
			With: map[string]OptionValue{
				testOptionVersion: NewStringOption("1.26"),
				testOptionCGO:     NewBoolOption(false),
				testOptionJobs:    NewInt64Option(4),
			},
		}
		f := ref.ToDevcontainer()
		assert.Nil(t, f.Metadata)
		assert.Equal(t, map[string]any{
			testOptionVersion: "1.26",
			testOptionCGO:     false,
			testOptionJobs:    int64(4),
		}, f.Options)

		back, err := NewDevContainerFeature(f)
		require.NoError(t, err)
		assert.Equal(t, ref, back)
	})

	t.Run("keeps a Feature without options without options", func(t *testing.T) {
		t.Parallel()

		ref := DevContainerFeature{
			Ref: testGoFeatureRef,
		}
		back, err := NewDevContainerFeature(ref.ToDevcontainer())
		require.NoError(t, err)
		assert.Equal(t, ref, back)
	})

	t.Run("rejects an option that is not a string, bool, or int64", func(t *testing.T) {
		t.Parallel()

		_, err := NewDevContainerFeature(devcontainer.Feature{
			Ref: testGoFeatureRef,
			Options: map[string]any{
				"threshold": 0.75,
			},
		})
		assert.ErrorContains(t, err, `option "threshold"`)
	})
}

func TestDevcontainerDefaultInstallUsers(t *testing.T) {
	t.Parallel()

	t.Run("are the runtime user", func(t *testing.T) {
		t.Parallel()

		// devcontainer spells the runtime user out, as it does not import
		// envspec; this keeps the two in step.
		assert.Equal(t, devcontainer.InstallUsers{
			Remote:        RuntimeUser,
			RemoteHome:    RuntimeUserHome,
			Container:     RuntimeUser,
			ContainerHome: RuntimeUserHome,
		}, devcontainer.DefaultInstallUsers)
	})
}
