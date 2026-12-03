package envspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"
)

func TestCanonicalizeJSONBytes(t *testing.T) {
	t.Parallel()

	t.Run("sorts keys by UTF-16 code units", func(t *testing.T) {
		t.Parallel()

		// RFC 8785 Section 3.2.3 sorting test vector:
		// UTF-16 code units place U+1F600 (surrogate 0xD83D 0xDE00) before U+E000..U+FFFF.
		input := []byte(`{
			"\r": "Carriage Return",
			"1": "One",
			"\u0080": "Control",
			"\ufb33": "Hebrew Letter Dalet With Dagesh",
			"\ud83d\ude00": "Emoji: Grinning Face",
			"\u20ac": "Euro Sign",
			"a": "Small a",
			"A": "Capital A"
		}`)

		got, err := envspec.CanonicalizeJSONBytes(input)
		require.NoError(t, err)

		want := `{"\r":"Carriage Return","1":"One","A":"Capital A","a":"Small a",` +
			`"` + "\u0080" + `":"Control","` + "\u20ac" + `":"Euro Sign",` +
			`"` + "\U0001f600" + `":"Emoji: Grinning Face",` +
			`"` + "\ufb33" + `":"Hebrew Letter Dalet With Dagesh"}`
		assert.Equal(t, want, string(got))
	})
}

func TestBuildKeyAndContentHashDeterminism(t *testing.T) {
	t.Parallel()

	const (
		baseDigest     = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		builderVersion = "envbuilder/v1.0.0"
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

	bkDifferentBuilder, err := specA.BuildKey(baseDigest, "envbuilder/v2.0.0")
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
