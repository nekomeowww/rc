package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
)

func TestBuildKeyAndContentHashDeterminism(t *testing.T) {
	t.Parallel()

	const (
		baseDigest     = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		builderVersion = "enva/v1.0.0"
	)

	makeSpec := func(label string, secretRef string, userTool string, runtimeVal string) *envspec.EnvSpec {
		return &envspec.EnvSpec{
			SchemaVersion: envspec.SchemaVersionV1,
			Platform: envspec.PlatformSpec{
				OS:   envspec.OSLinux,
				Arch: envspec.ArchAMD64,
			},
			Base: envspec.BaseSpec{
				Image: "registry.example.com/rc/runner:v1",
			},
			System: &envspec.SystemSpec{
				PackageManager: "apt",
				Packages: []string{
					"curl",
					"git",
				},
				Layers: []envspec.SystemLayer{
					{
						Name: "feature-go",
						Feature: &envspec.DevContainerFeature{
							Ref: testGoFeatureRef,
							With: map[string]envspec.OptionValue{
								"version": envspec.StringOption("1.26"),
								"cgo":     envspec.BoolOption(false),
							},
						},
						Env: map[string]envspec.EnvValue{
							"BUILD_SECRET": {
								Type:  envspec.EnvValueTypeSecret,
								Label: label,
								Value: secretRef,
							},
						},
					},
				},
				Env: map[string]envspec.EnvValue{
					testEnvFoo: {
						Type:  envspec.EnvValueTypeLiteral,
						Label: label,
						Value: testEnvBar,
					},
				},
			},
			Overlays: []envspec.OverlayRef{
				{
					Name:     testPixiName,
					Kind:     envspec.OverlayKindPixi,
					LockPath: testPixiLock,
					Default:  true,
					Files: map[string]string{
						pixi.ManifestFile: testPixiManifest,
						testPixiLock:      testPixiLockBody,
					},
				},
			},
			UserSpace: &envspec.UserSpec{
				ToolManager: "mise",
				Tools: map[string]string{
					testNodeTool: userTool,
				},
				Setup: []envspec.LifecycleStep{
					{
						Name: "init",
						Run:  "echo init",
						Env: map[string]envspec.EnvValue{
							"INIT_SECRET": {
								Type:  envspec.EnvValueTypeSecret,
								Label: label,
								Value: secretRef,
							},
						},
					},
				},
			},
			Runtime: envspec.RuntimeSpec{
				Workdir: envspec.DefaultWorkdir,
				Env: map[string]envspec.EnvValue{
					"APP_ENV": {
						Type:  envspec.EnvValueTypeLiteral,
						Label: label,
						Value: runtimeVal,
					},
					"RUNTIME_SECRET": {
						Type:  envspec.EnvValueTypeSecret,
						Label: label,
						Value: secretRef,
					},
				},
			},
		}
	}

	specA := makeSpec("Label One", "sec_ref_1", "22", "prod")
	specLabelChanged := makeSpec("Completely Different UI Label", "sec_ref_1", "22", "prod")
	specUserChanged := makeSpec("Label One", "sec_ref_1", "24", "staging")
	specSecretRefChanged := makeSpec("Label One", "sec_ref_2", "22", "prod")

	bkA, err := specA.BuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.Len(t, bkA, 64)

	bkLabelChanged, err := specLabelChanged.BuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.Equal(t, bkA, bkLabelChanged, "changing EnvValue.Label must not mutate buildKey")

	bkUserChanged, err := specUserChanged.BuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.Equal(t, bkA, bkUserChanged, "changing UserSpace or Runtime must not mutate buildKey")

	bkSecretRefChanged, err := specSecretRefChanged.BuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.NotEqual(t, bkA, bkSecretRefChanged, "changing system secret ref ID must mutate buildKey")

	bkDifferentBuilder, err := specA.BuildKey(baseDigest, "enva/v2.0.0")
	require.NoError(t, err)
	assert.NotEqual(t, bkA, bkDifferentBuilder, "changing builderVersion must mutate buildKey")

	chA, err := specA.ContentHash(bkA)
	require.NoError(t, err)
	assert.Len(t, chA, 64)

	chLabelChanged, err := specLabelChanged.ContentHash(bkLabelChanged)
	require.NoError(t, err)
	assert.Equal(t, chA, chLabelChanged, "changing EnvValue.Label must not mutate contentHash")

	chUserChanged, err := specUserChanged.ContentHash(bkUserChanged)
	require.NoError(t, err)
	assert.NotEqual(t, chA, chUserChanged, "changing UserSpace or Runtime must mutate contentHash")

	chSecretRefChanged, err := specSecretRefChanged.ContentHash(bkA)
	require.NoError(t, err)
	assert.NotEqual(t, chA, chSecretRefChanged, "changing Runtime/UserSpace secret ref ID must mutate contentHash")
}

func TestOverlayBuildKey(t *testing.T) {
	t.Parallel()

	platform := envspec.PlatformSpec{
		OS:   envspec.OSLinux,
		Arch: envspec.ArchAMD64,
	}
	overlay := func() envspec.OverlayRef {
		return envspec.OverlayRef{
			Name:     "py",
			Kind:     envspec.OverlayKindPixi,
			LockPath: pixi.LockFile,
			Files: map[string]string{
				pixi.ManifestFile: "[workspace]\nchannels = [\"conda-forge\"]\n",
				pixi.LockFile:     "version: 6\n",
			},
		}
	}

	t.Run("keeps the key of the earlier builder", func(t *testing.T) {
		t.Parallel()

		// Overlays already pushed are found by this key, so it must not
		// change unless the payload does.
		key, err := overlay().BuildKey(platform, "enva/inplace-v1", "abc")
		require.NoError(t, err)
		assert.Equal(t, "82f104f74fd3cfaada21d2955f26cbf277c44f20de689435a66bbcb3c5b10fc5", key)
		assert.Equal(t, "4234dbcf4033a677319864699e9a651d287def1476b025bc8df92b62556a4fa3", envspec.ScopeKey(key, "s"))
	})

	t.Run("covers the files and the tools", func(t *testing.T) {
		t.Parallel()

		a, err := overlay().BuildKey(platform, "enva/inplace-v1", "")
		require.NoError(t, err)
		changed := overlay()
		changed.Files[pixi.LockFile] = "version: 6\n# changed\n"
		other, err := changed.BuildKey(platform, "enva/inplace-v1", "")
		require.NoError(t, err)
		tools, err := overlay().BuildKey(platform, "enva/inplace-v1", "def")
		require.NoError(t, err)

		assert.NotEqual(t, a, other)
		assert.NotEqual(t, a, tools)
	})

	t.Run("requires a builder version", func(t *testing.T) {
		t.Parallel()

		_, err := overlay().BuildKey(platform, " ", "")
		require.Error(t, err)
	})
}

func TestScopeKey(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "key", envspec.ScopeKey("key", ""))
	assert.Equal(t, envspec.ScopeKey("key", "a"), envspec.ScopeKey("key", "a"))
	assert.NotEqual(t, envspec.ScopeKey("key", "a"), envspec.ScopeKey("key", "b"))
}
