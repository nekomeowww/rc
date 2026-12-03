package envspec_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"
)

func overlaySpec(overlays ...envspec.OverlayRef) *envspec.EnvSpec {
	spec := minimalSpec()
	spec.Overlays = overlays
	return spec
}

func TestEnvSpecValidateOverlays(t *testing.T) {
	t.Parallel()

	t.Run("checks the inputs of one overlay", func(t *testing.T) {
		t.Parallel()

		pixiFiles := map[string]string{
			pixi.ManifestFile: "[workspace]\nchannels = [\"conda-forge\"]\n",
			testPixiLock:      testPixiLockBody,
		}

		cases := []struct {
			name     string
			overlay  envspec.OverlayRef
			wantPath string
			wantRule envspec.Rule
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
				name: "unknown kind",
				overlay: envspec.OverlayRef{
					Name: "custom",
					Kind: "docker-volume",
					Ref:  testModelsImageRef,
				},
				wantPath: "overlays[0].kind",
				wantRule: envspec.RuleEnum,
			},
			{
				name: "oci without ref",
				overlay: envspec.OverlayRef{
					Name: testModelsOverlay,
					Kind: envspec.OverlayKindOCI,
				},
				wantPath: "overlays[0].ref",
				wantRule: envspec.RuleRequired,
			},
			{
				name: "oci with files",
				overlay: envspec.OverlayRef{
					Name:  testModelsOverlay,
					Kind:  envspec.OverlayKindOCI,
					Ref:   testModelsImageRef,
					Files: pixiFiles,
				},
				wantPath: "overlays[0].files",
				wantRule: envspec.RuleExclusive,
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
				wantPath: `overlays[0].files["pixi.toml"]`,
				wantRule: envspec.RuleRequired,
			},
			{
				name: "proto without .prototools",
				overlay: envspec.OverlayRef{
					Name: "tools",
					Kind: envspec.OverlayKindProto,
				},
				wantPath: `overlays[0].files[".prototools"]`,
				wantRule: envspec.RuleRequired,
			},
			{
				name: "lockPath not among files",
				overlay: envspec.OverlayRef{
					Name:     "py",
					Kind:     envspec.OverlayKindPixi,
					LockPath: "missing.lock",
					Files:    pixiFiles,
				},
				wantPath: "overlays[0].lockPath",
				wantRule: envspec.RuleRequired,
			},
			{
				name: "file escaping the overlay",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						pixi.ManifestFile: testPixiManifest,
						"../etc/passwd":   "x",
					},
				},
				wantPath: `overlays[0].files["../etc/passwd"]`,
				wantRule: envspec.RulePath,
			},
			{
				name: "absolute file name",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						pixi.ManifestFile: testPixiManifest,
						testEtcPasswd:     "x",
					},
				},
				wantPath: `overlays[0].files["/etc/passwd"]`,
				wantRule: envspec.RulePath,
			},
			{
				name: "files over the size limit",
				overlay: envspec.OverlayRef{
					Name: "py",
					Kind: envspec.OverlayKindPixi,
					Files: map[string]string{
						pixi.ManifestFile: testPixiManifest,
						testPixiLock:      strings.Repeat("x", envspec.MaxOverlayFilesBytes),
					},
				},
				wantPath: "overlays[0].files",
				wantRule: envspec.RuleSize,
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
				wantPath: testOverlayMount,
				wantRule: envspec.RulePath,
			},
			{
				name: "mount path over a system directory",
				overlay: envspec.OverlayRef{
					Name:      testModelsOverlay,
					Kind:      envspec.OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/usr/local",
				},
				wantPath: testOverlayMount,
				wantRule: envspec.RulePath,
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
				name: "relative mount path",
				overlay: envspec.OverlayRef{
					Name:      testModelsOverlay,
					Kind:      envspec.OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "models",
				},
				wantPath: testOverlayMount,
				wantRule: envspec.RulePath,
			},
			{
				name: "name that is not a path segment",
				overlay: envspec.OverlayRef{
					Name: "Py Env",
					Kind: envspec.OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
				wantPath: testOverlayName,
				wantRule: envspec.RuleFormat,
			},
			{
				name: "empty name",
				overlay: envspec.OverlayRef{
					Kind: envspec.OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
				wantPath: testOverlayName,
				wantRule: envspec.RuleRequired,
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				err := overlaySpec(c.overlay).Validate()
				if c.wantPath == "" {
					require.NoError(t, err)
					return
				}
				requireFieldError(t, err, c.wantPath, c.wantRule)
			})
		}
	})

	t.Run("rejects duplicate names", func(t *testing.T) {
		t.Parallel()

		err := overlaySpec(
			envspec.OverlayRef{
				Name:      "shared",
				Kind:      envspec.OverlayKindOCI,
				Ref:       "registry.example.com/a:v1",
				MountPath: "/a",
			},
			envspec.OverlayRef{
				Name:      "shared",
				Kind:      envspec.OverlayKindNix,
				Ref:       "registry.example.com/b:v1",
				MountPath: "/b",
			},
		).Validate()
		requireFieldError(t, err, "overlays[1].name", envspec.RuleUnique)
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
		requireFieldError(t, err, "overlays[1].mountPath", envspec.RuleDisjoint)
		require.Contains(t, err.Error(), "/models/inner")
	})
}
