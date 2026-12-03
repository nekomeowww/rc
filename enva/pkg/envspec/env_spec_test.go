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
				LockPath:  PixiLockFile,
				EnvName:   DefaultBasePreset,
				MountPath: "/opt/rc/setups/ml-env",
				Default:   true,
				Files: map[string]string{
					PixiManifestFile: testPixiManifest,
					PixiLockFile:     testPixiLockBody,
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

func TestEnvSpecValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts a full spec", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, fullSpec().Validate())
	})

	t.Run("rejects a nil spec", func(t *testing.T) {
		t.Parallel()

		var spec *EnvSpec
		require.Error(t, spec.Validate())
	})

	t.Run("rejects an invalid schema version", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.SchemaVersion = "envspec/v2"
		requireFieldError(t, spec.Validate(), "schemaVersion", RuleEnum)
	})

	t.Run("rejects a base with neither or both of preset and image", func(t *testing.T) {
		t.Parallel()

		neither := minimalSpec()
		neither.Base = BaseSpec{}
		requireFieldError(t, neither.Validate(), "base", RuleExclusive)

		both := minimalSpec()
		both.Base.Image = "registry.example.com/base:v1"
		requireFieldError(t, both.Validate(), "base", RuleExclusive)
	})

	t.Run("reports every violation, not only the first", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.Platform.OS = "freebsd"
		spec.System = &SystemSpec{
			PackageManager: "brew",
			Layers: []SystemLayer{
				{
					Name: "empty",
				},
			},
		}
		spec.UserSpace = &UserSpec{
			Setup: []LifecycleStep{
				{
					Timeout: "-1s",
				},
			},
		}
		spec.Runtime.Workdir = "relative"

		err := spec.Validate()
		requireFieldError(t, err, "platform.os", RuleEnum)
		requireFieldError(t, err, "system.packageManager", RuleEnum)
		requireFieldError(t, err, "system.layers[0]", RuleExclusive)
		requireFieldError(t, err, "userSpace.setup[0].run", RuleRequired)
		requireFieldError(t, err, "userSpace.setup[0].timeout", RuleFormat)
		requireFieldError(t, err, "runtime.workdir", RulePath)
		assert.Len(t, fieldErrors(err), 6)
	})

	t.Run("checks system layers and their features", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.System = &SystemSpec{
			Packages: []string{
				" ",
			},
			Layers: []SystemLayer{
				{
					Feature: &DevContainerFeature{
						With: map[string]OptionValue{
							"unset": {},
						},
					},
				},
				{
					Feature: &DevContainerFeature{
						Ref: testGoFeatureRef,
					},
					Run: "echo both",
				},
			},
		}

		err := spec.Validate()
		requireFieldError(t, err, "system.packages[0]", RuleRequired)
		requireFieldError(t, err, "system.layers[0].feature.ref", RuleRequired)
		requireFieldError(t, err, `system.layers[0].feature.with["unset"]`, RuleRequired)
		requireFieldError(t, err, "system.layers[1]", RuleExclusive)
	})

	t.Run("checks user space tools, dotfiles, and files", func(t *testing.T) {
		t.Parallel()

		spec := minimalSpec()
		spec.UserSpace = &UserSpec{
			ToolManager: "asdf",
			Tools: map[string]string{
				testNodeTool: "",
			},
			Dotfiles: &DotfilesSpec{
				TargetPath: "~/../dotfiles",
			},
			Files: []InlineFile{
				{
					Path: testEtcPasswd,
					Mode: "999",
				},
			},
		}

		err := spec.Validate()
		requireFieldError(t, err, "userSpace.toolManager", RuleEnum)
		requireFieldError(t, err, `userSpace.tools["node"]`, RuleRequired)
		requireFieldError(t, err, "userSpace.dotfiles.repository", RuleRequired)
		requireFieldError(t, err, "userSpace.dotfiles.targetPath", RulePath)
		requireFieldError(t, err, "userSpace.files[0].path", RulePath)
		requireFieldError(t, err, "userSpace.files[0].mode", RuleFormat)
	})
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

	t.Run("decodes unknown enum values and reports them from Validate", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`{
			"schemaVersion": "envspec/v1",
			"platform": {"os": "plan9", "arch": "amd64"},
			"base": {"image": "registry.example.com/base:v1"}
		}`)

		_, err := ParseJSON(raw)
		requireFieldError(t, err, "platform.os", RuleEnum)
	})
}
