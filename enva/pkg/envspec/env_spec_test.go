package envspec

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fullSpec() *EnvSpec {
	return &EnvSpec{
		SchemaVersion: SchemaVersionV1,
		Platform: PlatformSpec{
			OS:            OSLinux,
			Arch:          ArchAMD64,
			Libc:          "glibc-2.39",
			CUDADriverMin: "13.0",
		},
		Base: BaseSpec{
			Image: "registry.example.com/rc/runner:v1",
		},
		System: &SystemSpec{
			PackageManager: PackageManagerAPT,
			Packages: []string{
				"git",
				"ripgrep",
			},
			Layers: []SystemLayer{
				{
					Name: "go-feature",
					Feature: &DevContainerFeature{
						Ref: testGoFeatureRef,
						With: map[string]OptionValue{
							"version": NewStringOption("1.26"),
							"cgo":     NewBoolOption(false),
							"jobs":    NewInt64Option(4),
						},
					},
				},
				{
					Name: "custom-run",
					Run:  "echo ready",
					Env: map[string]EnvValue{
						"NPM_TOKEN": {
							Type:  EnvValueTypeSecret,
							Label: "CI Registry Token",
							Value: "sec_npm_01",
						},
					},
				},
			},
			Env: map[string]EnvValue{
				"DEBIAN_FRONTEND": {
					Type:  EnvValueTypeLiteral,
					Label: "Apt Mode",
					Value: "noninteractive",
				},
			},
		},
		Overlays: []OverlayRef{
			{
				Name:      "ml-env",
				Kind:      OverlayKindPixi,
				LockPath:  testPixiLock,
				EnvName:   DefaultBasePreset,
				MountPath: "/opt/rc/setups/ml-env",
				Default:   true,
				Files: map[string]string{
					testPixiManifestFile: testPixiManifest,
					testPixiLock:         testPixiLockBody,
				},
			},
			{
				Name: "weights",
				Kind: OverlayKindWeights,
				Ref:  "registry.example.com/models/demo:v1",
			},
		},
		UserSpace: &UserSpec{
			ToolManager: ToolManagerMise,
			Tools: map[string]string{
				testNodeTool: "22",
			},
			Dotfiles: &DotfilesSpec{
				Repository: "https://example.com/user/dotfiles.git",
				Ref:        "main",
				TargetPath: "~/dotfiles",
			},
			Files: []InlineFile{
				{
					Path:      "~/.gitconfig",
					Content:   "[user]\n\tname = Agent\n",
					Mode:      DefaultInlineFileMode,
					Overwrite: false,
				},
				{
					Path:      "/workspace/.env.local",
					Content:   "DEBUG=1\n",
					Mode:      "0600",
					Overwrite: true,
				},
			},
			Setup: []LifecycleStep{
				{
					Name:    "bootstrap",
					Workdir: DefaultWorkdir,
					Timeout: "5m",
					Env: map[string]EnvValue{
						"SETUP_MODE": {
							Type:  EnvValueTypeLiteral,
							Value: "fast",
						},
					},
					Run: "make setup",
				},
			},
			Maintenance: []LifecycleStep{
				{
					Name: "refresh",
					Run:  "echo refreshed",
				},
			},
		},
		Runtime: RuntimeSpec{
			Workdir: DefaultWorkdir,
			Env: map[string]EnvValue{
				"API_KEY": {
					Type:  EnvValueTypeSecret,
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

		spec, err := ParseJSON(raw)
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

		_, err := ParseJSON(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "bake")
	})
}
