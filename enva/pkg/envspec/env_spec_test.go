package envspec_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
)

func fullSpec() *envspec.EnvSpec {
	return &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:            envspec.OSLinux,
			Arch:          envspec.ArchAMD64,
			Libc:          "glibc-2.39",
			CUDADriverMin: "13.0",
		},
		Base: envspec.BaseSpec{
			Image: "registry.example.com/rc/runner:v1",
		},
		System: &envspec.SystemSpec{
			PackageManager: envspec.PackageManagerAPT,
			Packages: []string{
				"git",
				"ripgrep",
			},
			Layers: []envspec.SystemLayer{
				{
					Name: "go-feature",
					Feature: &envspec.DevContainerFeature{
						Ref: testGoFeatureRef,
						With: map[string]envspec.OptionValue{
							"version": envspec.StringOption("1.26"),
							"cgo":     envspec.BoolOption(false),
							"jobs":    envspec.Int64Option(4),
						},
					},
				},
				{
					Name: "custom-run",
					Run:  "echo ready",
					Env: map[string]envspec.EnvValue{
						"NPM_TOKEN": {
							Type:  envspec.EnvValueTypeSecret,
							Label: "CI Registry Token",
							Value: "sec_npm_01",
						},
					},
				},
			},
			Env: map[string]envspec.EnvValue{
				"DEBIAN_FRONTEND": {
					Type:  envspec.EnvValueTypeLiteral,
					Label: "Apt Mode",
					Value: "noninteractive",
				},
			},
		},
		Overlays: []envspec.OverlayRef{
			{
				Name:      "ml-env",
				Kind:      envspec.OverlayKindPixi,
				LockPath:  testPixiLock,
				EnvName:   envspec.DefaultBasePreset,
				MountPath: "/opt/rc/setups/ml-env",
				Default:   true,
				Files: map[string]string{
					pixi.ManifestFile: testPixiManifest,
					testPixiLock:      testPixiLockBody,
				},
			},
			{
				Name: "weights",
				Kind: envspec.OverlayKindWeights,
				Ref:  "registry.example.com/models/demo:v1",
			},
		},
		UserSpace: &envspec.UserSpec{
			ToolManager: envspec.ToolManagerMise,
			Tools: map[string]string{
				testNodeTool: "22",
			},
			Dotfiles: &envspec.DotfilesSpec{
				Repository: "https://example.com/user/dotfiles.git",
				Ref:        "main",
				TargetPath: "~/dotfiles",
			},
			Files: []envspec.InlineFile{
				{
					Path:      "~/.gitconfig",
					Content:   "[user]\n\tname = Agent\n",
					Mode:      envspec.DefaultInlineFileMode,
					Overwrite: false,
				},
				{
					Path:      "/workspace/.env.local",
					Content:   "DEBUG=1\n",
					Mode:      "0600",
					Overwrite: true,
				},
			},
			Setup: []envspec.LifecycleStep{
				{
					Name:    "bootstrap",
					Workdir: envspec.DefaultWorkdir,
					Timeout: "5m",
					Env: map[string]envspec.EnvValue{
						"SETUP_MODE": {
							Type:  envspec.EnvValueTypeLiteral,
							Value: "fast",
						},
					},
					Run: "make setup",
				},
			},
			Maintenance: []envspec.LifecycleStep{
				{
					Name: "refresh",
					Run:  "echo refreshed",
				},
			},
		},
		Runtime: envspec.RuntimeSpec{
			Workdir: envspec.DefaultWorkdir,
			Env: map[string]envspec.EnvValue{
				"API_KEY": {
					Type:  envspec.EnvValueTypeSecret,
					Label: "API Key",
					Value: "sec_api_01",
				},
			},
			PathPrepend: []string{
				"/home/agent/.local/bin",
			},
			ShellHook: "alias ll='ls -la'",
		},
	}
}

func TestParseJSON(t *testing.T) {
	t.Parallel()

	t.Run("round-trips a spec through JSON unchanged", func(t *testing.T) {
		t.Parallel()

		raw, err := json.Marshal(fullSpec())
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"system":{`)

		spec, err := envspec.ParseJSON(raw)
		require.NoError(t, err)
		assert.Equal(t, fullSpec(), spec)

		out, err := json.Marshal(spec)
		require.NoError(t, err)
		assert.JSONEq(t, string(raw), string(out))
	})

	t.Run("rejects unknown fields", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`{
			"schemaVersion": "envspec/v1",
			"platform": {"os": "linux", "arch": "amd64"},
			"base": {"image": "registry.example.com/base:v1"},
			"bake": {}
		}`)

		_, err := envspec.ParseJSON(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bake")
	})
}
