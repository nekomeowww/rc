package envspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComputeBuildKeyAndContentHash(t *testing.T) {
	t.Parallel()

	const (
		baseDigest     = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		builderVersion = "enva/v1.0.0"
	)

	makeSpec := func(label string, secretRef string, userTool string, runtimeVal string) *EnvSpec {
		return &EnvSpec{
			SchemaVersion: SchemaVersionV1,
			Platform: PlatformSpec{
				OS:   OSLinux,
				Arch: ArchAMD64,
			},
			Base: BaseSpec{
				Image: "registry.example.com/rc/runner:v1",
			},
			System: &SystemSpec{
				PackageManager: "apt",
				Packages: []string{
					"curl",
					"git",
				},
				Layers: []SystemLayer{
					{
						Name: "feature-go",
						Feature: &DevContainerFeature{
							Ref: testGoFeatureRef,
							With: map[string]OptionValue{
								"version": NewStringOption("1.26"),
								"cgo":     NewBoolOption(false),
							},
						},
						Env: map[string]EnvValue{
							"BUILD_SECRET": {
								Type:  EnvValueTypeSecret,
								Label: label,
								Value: secretRef,
							},
						},
					},
				},
				Env: map[string]EnvValue{
					testEnvFoo: {
						Type:  EnvValueTypeLiteral,
						Label: label,
						Value: testEnvBar,
					},
				},
			},
			Overlays: []OverlayRef{
				{
					Name:     testPixiName,
					Kind:     OverlayKindPixi,
					LockPath: PixiLockFile,
					Default:  true,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						PixiLockFile:     testPixiLockBody,
					},
				},
			},
			UserSpace: &UserSpec{
				ToolManager: ToolManagerMise,
				Tools: map[string]string{
					testNodeTool: userTool,
				},
				Setup: []LifecycleStep{
					{
						Name: "init",
						Run:  "echo init",
						Env: map[string]EnvValue{
							"INIT_SECRET": {
								Type:  EnvValueTypeSecret,
								Label: label,
								Value: secretRef,
							},
						},
					},
				},
			},
			Runtime: RuntimeSpec{
				Workdir: DefaultWorkdir,
				Env: map[string]EnvValue{
					"APP_ENV": {
						Type:  EnvValueTypeLiteral,
						Label: label,
						Value: runtimeVal,
					},
					"RUNTIME_SECRET": {
						Type:  EnvValueTypeSecret,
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

	bkA, err := specA.ComputeBuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.Len(t, bkA, 64)

	bkLabelChanged, err := specLabelChanged.ComputeBuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.Equal(t, bkA, bkLabelChanged, "changing EnvValue.Label must not mutate buildKey")

	bkUserChanged, err := specUserChanged.ComputeBuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.Equal(t, bkA, bkUserChanged, "changing UserSpace or Runtime must not mutate buildKey")

	bkSecretRefChanged, err := specSecretRefChanged.ComputeBuildKey(baseDigest, builderVersion)
	require.NoError(t, err)
	assert.NotEqual(t, bkA, bkSecretRefChanged, "changing system secret ref ID must mutate buildKey")

	bkDifferentBuilder, err := specA.ComputeBuildKey(baseDigest, "enva/v2.0.0")
	require.NoError(t, err)
	assert.NotEqual(t, bkA, bkDifferentBuilder, "changing builderVersion must mutate buildKey")

	chA, err := specA.ComputeContentHash(bkA)
	require.NoError(t, err)
	assert.Len(t, chA, 64)

	chLabelChanged, err := specLabelChanged.ComputeContentHash(bkLabelChanged)
	require.NoError(t, err)
	assert.Equal(t, chA, chLabelChanged, "changing EnvValue.Label must not mutate contentHash")

	chUserChanged, err := specUserChanged.ComputeContentHash(bkUserChanged)
	require.NoError(t, err)
	assert.NotEqual(t, chA, chUserChanged, "changing UserSpace or Runtime must mutate contentHash")

	chSecretRefChanged, err := specSecretRefChanged.ComputeContentHash(bkA)
	require.NoError(t, err)
	assert.NotEqual(t, chA, chSecretRefChanged, "changing Runtime/UserSpace secret ref ID must mutate contentHash")
}

// TestComputeContentHashCoversStepOS keeps a step's os gate in the content
// hash: a step gated to another OS runs on other hosts, so it is another
// environment.
func TestComputeContentHashCoversStepOS(t *testing.T) {
	t.Parallel()

	const buildKey = "0000000000000000000000000000000000000000000000000000000000000000"

	spec := func(os OS) *EnvSpec {
		return &EnvSpec{
			SchemaVersion: SchemaVersionV1,
			Platform: PlatformSpec{
				Arch: ArchAMD64,
			},
			Base: BaseSpec{
				Image: "registry.example.com/rc/runner:v2",
			},
			UserSpace: &UserSpec{
				Setup: []LifecycleStep{
					{
						Name: "install",
						Run:  "echo install",
						OS:   os,
					},
				},
				Maintenance: []LifecycleStep{
					{
						Name: "update",
						Run:  "echo update",
						OS:   os,
					},
				},
			},
		}
	}

	anyOS, err := spec("").ComputeContentHash(buildKey)
	require.NoError(t, err)
	linux, err := spec(OSLinux).ComputeContentHash(buildKey)
	require.NoError(t, err)
	windows, err := spec(OSWindows).ComputeContentHash(buildKey)
	require.NoError(t, err)

	assert.NotEqual(t, anyOS, linux, "gating a step to an OS must mutate contentHash")
	assert.NotEqual(t, linux, windows, "gating a step to another OS must mutate contentHash")
}

func TestOverlayRefComputeBuildKey(t *testing.T) {
	t.Parallel()

	platform := PlatformSpec{
		OS:   OSLinux,
		Arch: ArchAMD64,
	}
	overlay := func() OverlayRef {
		return OverlayRef{
			Name:     "py",
			Kind:     OverlayKindPixi,
			LockPath: PixiLockFile,
			Files: map[string]string{
				PixiManifestFile: "[workspace]\nchannels = [\"conda-forge\"]\n",
				PixiLockFile:     "version: 6\n",
			},
		}
	}

	t.Run("keeps the key of the earlier builder", func(t *testing.T) {
		t.Parallel()

		// Overlays already pushed are found by this key, so it must not
		// change unless the payload does.
		key, err := overlay().ComputeBuildKey(platform, "enva/inplace-v1", "abc")
		require.NoError(t, err)
		assert.Equal(t, "82f104f74fd3cfaada21d2955f26cbf277c44f20de689435a66bbcb3c5b10fc5", key)
		assert.Equal(t, "4234dbcf4033a677319864699e9a651d287def1476b025bc8df92b62556a4fa3", ComputeScopedKey(key, "s"))
	})

	t.Run("covers the files and the tools", func(t *testing.T) {
		t.Parallel()

		a, err := overlay().ComputeBuildKey(platform, "enva/inplace-v1", "")
		require.NoError(t, err)

		changed := overlay()
		changed.Files[PixiLockFile] = "version: 6\n# changed\n"
		other, err := changed.ComputeBuildKey(platform, "enva/inplace-v1", "")
		require.NoError(t, err)
		tools, err := overlay().ComputeBuildKey(platform, "enva/inplace-v1", "def")
		require.NoError(t, err)

		assert.NotEqual(t, a, other)
		assert.NotEqual(t, a, tools)
	})

	t.Run("requires a builder version", func(t *testing.T) {
		t.Parallel()

		_, err := overlay().ComputeBuildKey(platform, " ", "")
		require.Error(t, err)
	})
}

func TestComputeScopedKey(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "key", ComputeScopedKey("key", ""))

	first := ComputeScopedKey("key", "a")
	second := ComputeScopedKey("key", "a")
	assert.Equal(t, first, second)
	assert.NotEqual(t, first, ComputeScopedKey("key", "b"))
}
