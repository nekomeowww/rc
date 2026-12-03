package envspec_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"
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

func TestEnvSpecValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts a full spec", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, fullSpec().Validate())
	})

	t.Run("rejects a nil spec", func(t *testing.T) {
		t.Parallel()

		var spec *envspec.EnvSpec
		require.Error(t, spec.Validate())
	})

	t.Run("rejects an invalid schema version", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.SchemaVersion = "envspec/v2"
		requireFieldError(t, spec.Validate(), "schemaVersion", envspec.RuleEnum)
	})

	t.Run("rejects a base with neither or both of preset and image", func(t *testing.T) {
		t.Parallel()

		neither := minimalSpec()
		neither.Base = envspec.BaseSpec{}
		requireFieldError(t, neither.Validate(), "base", envspec.RuleExclusive)

		both := minimalSpec()
		both.Base.Image = "registry.example.com/base:v1"
		requireFieldError(t, both.Validate(), "base", envspec.RuleExclusive)
	})

	t.Run("reports every violation, not only the first", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.Platform.OS = "freebsd"
		spec.System = &envspec.SystemSpec{
			PackageManager: "brew",
			Layers: []envspec.SystemLayer{
				{
					Name: "empty",
				},
			},
		}
		spec.UserSpace = &envspec.UserSpec{
			Setup: []envspec.LifecycleStep{
				{
					Timeout: "-1s",
				},
			},
		}
		spec.Runtime.Workdir = "relative"

		err := spec.Validate()
		requireFieldError(t, err, "platform.os", envspec.RuleEnum)
		requireFieldError(t, err, "system.packageManager", envspec.RuleEnum)
		requireFieldError(t, err, "system.layers[0]", envspec.RuleExclusive)
		requireFieldError(t, err, "userSpace.setup[0].run", envspec.RuleRequired)
		requireFieldError(t, err, "userSpace.setup[0].timeout", envspec.RuleFormat)
		requireFieldError(t, err, "runtime.workdir", envspec.RulePath)
		assert.Len(t, fieldErrors(err), 6)
	})

	t.Run("checks system layers and their features", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.System = &envspec.SystemSpec{
			Packages: []string{
				" ",
			},
			Layers: []envspec.SystemLayer{
				{
					Feature: &envspec.DevContainerFeature{
						With: map[string]envspec.OptionValue{
							"unset": {},
						},
					},
				},
				{
					Feature: &envspec.DevContainerFeature{
						Ref: testGoFeatureRef,
					},
					Run: "echo both",
				},
			},
		}

		err := spec.Validate()
		requireFieldError(t, err, "system.packages[0]", envspec.RuleRequired)
		requireFieldError(t, err, "system.layers[0].feature.ref", envspec.RuleRequired)
		requireFieldError(t, err, `system.layers[0].feature.with["unset"]`, envspec.RuleRequired)
		requireFieldError(t, err, "system.layers[1]", envspec.RuleExclusive)
	})

	t.Run("checks user space tools, dotfiles, and files", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.UserSpace = &envspec.UserSpec{
			ToolManager: "asdf",
			Tools: map[string]string{
				testNodeTool: "",
			},
			Dotfiles: &envspec.DotfilesSpec{
				TargetPath: "~/../dotfiles",
			},
			Files: []envspec.InlineFile{
				{
					Path: testEtcPasswd,
					Mode: "999",
				},
			},
		}

		err := spec.Validate()
		requireFieldError(t, err, "userSpace.toolManager", envspec.RuleEnum)
		requireFieldError(t, err, `userSpace.tools["node"]`, envspec.RuleRequired)
		requireFieldError(t, err, "userSpace.dotfiles.repository", envspec.RuleRequired)
		requireFieldError(t, err, "userSpace.dotfiles.targetPath", envspec.RulePath)
		requireFieldError(t, err, "userSpace.files[0].path", envspec.RulePath)
		requireFieldError(t, err, "userSpace.files[0].mode", envspec.RuleFormat)
	})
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

	t.Run("decodes unknown enum values and reports them from Validate", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`{
			"schemaVersion": "envspec/v1",
			"platform": {"os": "plan9", "arch": "amd64"},
			"base": {"image": "registry.example.com/base:v1"}
		}`)

		_, err := envspec.ParseJSON(raw)
		requireFieldError(t, err, "platform.os", envspec.RuleEnum)
	})
}
