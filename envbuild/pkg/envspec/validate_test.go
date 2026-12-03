package envspec_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v4"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testPixiLock       = "pixi.lock"
	testNodeTool       = "node"
	testEnvFoo         = "FOO"
	testPixiManifest   = "[workspace]\n"
	testPixiLockBody   = "version: 6\n"
	testEtcPasswd      = "/etc/passwd"
	testModelsOverlay  = "models"
	testModelsImageRef = "registry.example.com/models:v1"
)

func TestEnvSpecValidate(t *testing.T) {
	t.Parallel()

	t.Run("accepts a full spec", func(t *testing.T) {
		t.Parallel()

		spec := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:            envspec.PlatformOSLinux,
				Arch:          envspec.PlatformArchAMD64,
				Libc:          "glibc-2.39",
				CUDADriverMin: "13.0",
			},
			Base: envspec.BaseSpec{
				Image: "registry.example.com/rc/runner:v1",
			},
			System: &envspec.SystemSpec{
				PackageManager: "apt",
				Packages: []string{
					"git",
					"ripgrep",
				},
				Layers: []envspec.SystemLayer{
					{
						Name: "go-feature",
						Feature: &envspec.DevContainerFeature{
							Ref: "registry.example.com/features/go:1",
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
						envspec.PixiManifestFile: testPixiManifest,
						testPixiLock:             testPixiLockBody,
					},
				},
				{
					Name: "weights",
					Kind: envspec.OverlayKindWeights,
					Ref:  "registry.example.com/models/demo:v1",
				},
			},
			UserSpace: &envspec.UserSpec{
				ToolManager: "mise",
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

		require.NoError(t, spec.Validate())
	})

	t.Run("rejects an invalid schema version", func(t *testing.T) {
		t.Parallel()

		spec := &envspec.EnvSpec{
			SchemaVersion: "envspec/v2",
			Platform: envspec.PlatformSpec{
				OS:   envspec.PlatformOSLinux,
				Arch: envspec.PlatformArchAMD64,
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
		}
		err := spec.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "schemaVersion")
	})

	t.Run("rejects an invalid platform", func(t *testing.T) {
		t.Parallel()

		badOS := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   "freebsd",
				Arch: envspec.PlatformArchAMD64,
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
		}
		require.Error(t, badOS.Validate())

		badArch := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   envspec.PlatformOSLinux,
				Arch: "386",
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
		}
		require.Error(t, badArch.Validate())
	})

	t.Run("rejects invalid inline file paths", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name string
			path string
		}{
			{
				name: "empty",
				path: "",
			},
			{
				name: "path outside workspace and home",
				path: testEtcPasswd,
			},
			{
				name: "relative path",
				path: "foo/bar",
			},
			{
				name: "traversal out of home",
				path: "~/../etc/shadow",
			},
			{
				name: "nested traversal out of home",
				path: "~/.config/../../etc/passwd",
			},
			{
				name: "traversal out of workspace",
				path: "/workspace/../root/.ssh/id_rsa",
			},
			{
				name: "workspace root only",
				path: "/workspace/",
			},
			{
				name: "home root only",
				path: "~/",
			},
			{
				name: "backslash",
				path: `~/foo\bar`,
			},
			{
				name: "dot segment",
				path: "/workspace/./file",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				err := envspec.ValidateInlineFilePath(tc.path)
				require.Error(t, err, "path %q should be rejected", tc.path)
			})
		}
	})

	t.Run("rejects an invalid env value", func(t *testing.T) {
		t.Parallel()

		badType := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   envspec.PlatformOSLinux,
				Arch: envspec.PlatformArchAMD64,
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
			Runtime: envspec.RuntimeSpec{
				Env: map[string]envspec.EnvValue{
					testEnvFoo: {
						Type:  "vault",
						Value: "bar",
					},
				},
			},
		}
		require.Error(t, badType.Validate())

		emptyVal := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   envspec.PlatformOSLinux,
				Arch: envspec.PlatformArchAMD64,
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
			Runtime: envspec.RuntimeSpec{
				Env: map[string]envspec.EnvValue{
					testEnvFoo: {
						Type:  envspec.EnvValueTypeLiteral,
						Value: "",
					},
				},
			},
		}
		require.Error(t, emptyVal.Validate())
	})

	t.Run("rejects an invalid overlay kind and duplicates", func(t *testing.T) {
		t.Parallel()

		badKind := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   envspec.PlatformOSLinux,
				Arch: envspec.PlatformArchAMD64,
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
			Overlays: []envspec.OverlayRef{
				{
					Name: "custom",
					Kind: "docker-volume",
					Ref:  "registry.example.com/x:v1",
				},
			},
		}
		require.Error(t, badKind.Validate())

		dupName := &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   envspec.PlatformOSLinux,
				Arch: envspec.PlatformArchAMD64,
			},
			Base: envspec.BaseSpec{
				Preset: envspec.DefaultBasePreset,
			},
			Overlays: []envspec.OverlayRef{
				{
					Name: "shared",
					Kind: envspec.OverlayKindOCI,
					Ref:  "registry.example.com/a:v1",
				},
				{
					Name: "shared",
					Kind: envspec.OverlayKindNix,
					Ref:  "registry.example.com/b:v1",
				},
			},
		}
		require.Error(t, dupName.Validate())
	})
}

func TestParse(t *testing.T) {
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

	t.Run("rejects a float option in JSON", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`{
			"schemaVersion": "envspec/v1",
			"platform": {"os": "linux", "arch": "amd64"},
			"base": {"image": "registry.example.com/base:v1"},
			"system": {
				"layers": [
					{
						"feature": {
							"ref": "registry.example.com/features/python:1",
							"with": {
								"ratio": 1.5
							}
						}
					}
				]
			}
		}`)

		_, err := envspec.ParseJSON(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "float")
	})

	t.Run("rejects a float option in YAML", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: registry.example.com/base:v1
system:
  layers:
    - feature:
        ref: registry.example.com/features/python:1
        with:
          ratio: 3.14
`)

		_, err := envspec.ParseYAML(raw)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "float")
	})

	t.Run("round-trips option values through JSON and YAML", func(t *testing.T) {
		t.Parallel()

		input := envspec.DevContainerFeature{
			Ref: "registry.example.com/features/demo:1",
			With: map[string]envspec.OptionValue{
				"str":  envspec.StringOption("hello"),
				"flag": envspec.BoolOption(true),
				"num":  envspec.Int64Option(42),
			},
		}

		jsonBytes, err := json.Marshal(input)
		require.NoError(t, err)
		var fromJSON envspec.DevContainerFeature
		require.NoError(t, json.Unmarshal(jsonBytes, &fromJSON))
		assert.Equal(t, input, fromJSON)

		yamlBytes, err := yaml.Marshal(input)
		require.NoError(t, err)
		var fromYAML envspec.DevContainerFeature
		require.NoError(t, yaml.Unmarshal(yamlBytes, &fromYAML))
		assert.Equal(t, input, fromYAML)
	})
}

func overlaySpec(overlays ...envspec.OverlayRef) *envspec.EnvSpec {
	return &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Preset: envspec.DefaultBasePreset,
		},
		Overlays: overlays,
	}
}

func TestEnvSpecValidateOverlays(t *testing.T) {
	t.Parallel()

	t.Run("checks the inputs of one overlay", func(t *testing.T) {
		t.Parallel()

		pixiFiles := map[string]string{
			envspec.PixiManifestFile: "[workspace]\nchannels = [\"conda-forge\"]\n",
			testPixiLock:             testPixiLockBody,
		}

		cases := []struct {
			name    string
			overlay envspec.OverlayRef
			wantErr string
		}{
			{
				name: "oci with ref",
				overlay: envspec.OverlayRef{
					Name: testModelsOverlay,
					Kind: envspec.OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
			},
			{
				name: "pixi with inline manifest and lockfile",
				overlay: envspec.OverlayRef{
					Name:     "py",
					Kind:     envspec.OverlayKindPixi,
					LockPath: testPixiLock,
					Files:    pixiFiles,
				},
			},
			{
				name: "proto with inline .prototools",
				overlay: envspec.OverlayRef{
					Name: "tools",
					Kind: envspec.OverlayKindProto,
					Files: map[string]string{
						".prototools": "node = \"22\"\n",
					},
				},
			},
			{
				name: "oci without ref",
				overlay: envspec.OverlayRef{
					Name: testModelsOverlay,
					Kind: envspec.OverlayKindOCI,
				},
				wantErr: "requires ref",
			},
			{
				name: "oci with files",
				overlay: envspec.OverlayRef{
					Name:  testModelsOverlay,
					Kind:  envspec.OverlayKindOCI,
					Ref:   testModelsImageRef,
					Files: pixiFiles,
				},
				wantErr: "files",
			},
			{
				name: "pixi without pixi.toml",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						testPixiLock: testPixiLockBody,
					},
				},
				wantErr: "pixi.toml",
			},
			{
				name: "proto without .prototools",
				overlay: envspec.OverlayRef{
					Name: "tools",
					Kind: envspec.OverlayKindProto,
				},
				wantErr: ".prototools",
			},
			{
				name: "lockPath not among files",
				overlay: envspec.OverlayRef{
					Name:     "py",
					Kind:     envspec.OverlayKindPixi,
					LockPath: "missing.lock",
					Files:    pixiFiles,
				},
				wantErr: "missing.lock",
			},
			{
				name: "file escaping the overlay",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						envspec.PixiManifestFile: testPixiManifest,
						"../etc/passwd":          "x",
					},
				},
				wantErr: "../etc/passwd",
			},
			{
				name: "absolute file name",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						envspec.PixiManifestFile: testPixiManifest,
						testEtcPasswd:            "x",
					},
				},
				wantErr: testEtcPasswd,
			},
			{
				name: "files over the size limit",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						envspec.PixiManifestFile: testPixiManifest,
						testPixiLock:             strings.Repeat("x", envspec.MaxOverlayFilesBytes),
					},
				},
				wantErr: "bytes",
			},
			// ROOT CAUSE:
			//
			// Validate accepted any overlay mount path. An overlay at /, over a
			// system directory such as /usr, under /home, or at /opt itself hid
			// the environment's own files at runtime and dropped them from the
			// captured layer, because capture skips overlay mount paths.
			//
			// Validate now rejects those mount paths; this and the next two
			// entries cover the fix.
			{
				name: "mount path at the root",
				overlay: envspec.OverlayRef{
					Name:      testModelsOverlay,
					Kind:      envspec.OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/",
				},
				wantErr: "mountPath",
			},
			{
				name: "mount path over a system directory",
				overlay: envspec.OverlayRef{
					Name:      testModelsOverlay,
					Kind:      envspec.OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/usr/local",
				},
				wantErr: "mountPath",
			},
			{
				name: "mount path of a dedicated directory",
				overlay: envspec.OverlayRef{
					Name:      testModelsOverlay,
					Kind:      envspec.OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/models/demo",
				},
			},
			{
				name: "name that is not a path segment",
				overlay: envspec.OverlayRef{
					Name: "Py Env",
					Kind: envspec.OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
				wantErr: "name",
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				err := overlaySpec(c.overlay).Validate()
				if c.wantErr == "" {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), c.wantErr)
			})
		}
	})

	// ROOT CAUSE:
	//
	// Validate accepted an overlay mounted inside another overlay, which hid
	// files at runtime and dropped them from the captured layer, because
	// capture skips overlay mount paths.
	//
	// Validate now rejects nested overlay mount paths.
	t.Run("rejects nested mount paths", func(t *testing.T) {
		t.Parallel()

		err := overlaySpec(
			envspec.OverlayRef{
				Name:      testModelsOverlay,
				Kind:      envspec.OverlayKindOCI,
				Ref:       testModelsImageRef,
				MountPath: "/models",
			},
			envspec.OverlayRef{
				Name:      "inner",
				Kind:      envspec.OverlayKindOCI,
				Ref:       testModelsImageRef,
				MountPath: "/models/inner",
			},
		).Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "/models/inner")
	})
}
