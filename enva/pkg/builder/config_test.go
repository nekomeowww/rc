package builder

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func testConfig(t *testing.T) *Config {
	t.Helper()

	spec := inPlaceSpec(t, &envspec.SystemSpec{
		PackageManager: envspec.PackageManagerAPT,
		Packages: []string{
			"jq",
		},
		Env: map[string]envspec.EnvValue{
			"BUILD_TOKEN": {
				Type:  envspec.EnvValueTypeSecret,
				Value: inPlaceSecretID,
			},
		},
	})
	spec.Overlays = []envspec.OverlayRef{
		{
			Name: "py",
			Kind: envspec.OverlayKindPixi,
			Files: map[string]string{
				envspec.PixiManifestFile: "[workspace]\n",
			},
		},
	}
	spec.UserSpace = &envspec.UserSpec{
		Setup: []envspec.LifecycleStep{
			{
				Name: "greet",
				Run:  "echo hi",
			},
		},
	}
	require.NoError(t, spec.Validate())

	return &Config{
		EnvSpec: spec,
		Platform: envspec.PlatformSpec{
			OS:   envspec.OSLinux,
			Arch: envspec.ArchAMD64,
		},
		LockMode:     envspec.LockModeFrozen,
		Root:         "/",
		PreparedDir:  "/run/rc/env/prepared",
		OutputDir:    "/run/rc/env/output",
		HomeDir:      "/home/user",
		WorkspaceDir: "/workspace",
		ToolsDir:     DefaultToolsDir,
		CABundleFile: "/etc/rc/ca/ca.crt",
		Registry: &RegistryConfig{
			Prefix:              inPlaceRegistry,
			RepoName:            "py",
			PushCredentialsFile: "/run/secrets/registry/config.json",
		},
		BuildSecretFiles: map[string]string{
			inPlaceSecretID: "/run/secrets/build/npm-token",
		},
		CacheScope: "team-a",
		Only:       ApplyPartUser,
	}
}

func TestConfigJSON(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)

	var decoded Config

	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, cfg, &decoded)
	require.NoError(t, decoded.Validate())
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{
			name:   "accepts a full config",
			mutate: func(*Config) {},
		},
		{
			name: "accepts a config without a registry",
			mutate: func(c *Config) {
				c.Registry = nil
			},
		},
		{
			name: "rejects a missing EnvSpec",
			mutate: func(c *Config) {
				c.EnvSpec = nil
			},
			want: "envSpec: must be set",
		},
		{
			name: "rejects an invalid EnvSpec",
			mutate: func(c *Config) {
				c.EnvSpec.SchemaVersion = "v0"
			},
			want: "envSpec:",
		},
		{
			name: "rejects an unknown OS",
			mutate: func(c *Config) {
				c.Platform.OS = "plan9"
			},
			want: `platform.os: "plan9" is invalid`,
		},
		{
			name: "rejects an unknown arch",
			mutate: func(c *Config) {
				c.Platform.Arch = "mips"
			},
			want: `platform.arch: "mips" is invalid`,
		},
		{
			name: "rejects an unknown lock mode",
			mutate: func(c *Config) {
				c.LockMode = "loose"
			},
			want: `lockMode: "loose" is invalid`,
		},
		{
			name: "rejects an unknown apply part",
			mutate: func(c *Config) {
				c.Only = "kernel"
			},
			want: `only: "kernel" is invalid`,
		},
		{
			name: "rejects a registry without a prefix",
			mutate: func(c *Config) {
				c.Registry.Prefix = " "
			},
			want: "registry.prefix: must not be empty",
		},
		{
			name: "rejects a build secret without a file",
			mutate: func(c *Config) {
				c.BuildSecretFiles[inPlaceSecretID] = ""
			},
			want: `buildSecretFiles["npm-token"]: must name a file`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := testConfig(t)
			tt.mutate(cfg)

			err := cfg.Validate()
			if tt.want == "" {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestNewOptionsFromConfig(t *testing.T) {
	t.Parallel()

	cfg := testConfig(t)
	opts := NewOptionsFromConfig(cfg)

	assert.Equal(t, Options{
		Spec:            cfg.EnvSpec,
		OS:              envspec.OSLinux,
		LockMode:        envspec.LockModeFrozen,
		RegistryPrefix:  inPlaceRegistry,
		RepoName:        "py",
		SetupRepository: "",
		CacheScope:      "team-a",
		Root:            "/",
		PreparedDir:     "/run/rc/env/prepared",
		OutputDir:       "/run/rc/env/output",
		HomeDir:         "/home/user",
		WorkspaceDir:    "/workspace",
		ToolsDir:        DefaultToolsDir,
		CABundleFile:    "/etc/rc/ca/ca.crt",
		Only:            ApplyPartUser,
	}, opts)
}

func TestConfigReadBuildSecrets(t *testing.T) {
	t.Parallel()

	t.Run("reads every secret file", func(t *testing.T) {
		t.Parallel()

		file := filepath.Join(t.TempDir(), "npm-token")
		require.NoError(t, os.WriteFile(file, []byte(inPlaceSecretValue), 0o600))
		cfg := testConfig(t)
		cfg.BuildSecretFiles[inPlaceSecretID] = file

		secrets, err := cfg.ReadBuildSecrets()
		require.NoError(t, err)
		assert.Equal(t, map[string][]byte{
			inPlaceSecretID: []byte(inPlaceSecretValue),
		}, secrets)
	})

	t.Run("fails for a missing file without leaking its content", func(t *testing.T) {
		t.Parallel()

		cfg := testConfig(t)
		cfg.BuildSecretFiles[inPlaceSecretID] = filepath.Join(t.TempDir(), "missing")

		_, err := cfg.ReadBuildSecrets()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `build secret "npm-token"`)
	})
}
