package envspec

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// testOverlayFilesPath is the field path of the files of the first
// overlay.
const testOverlayFilesPath = "overlays[0].files"

func overlaySpec(overlays ...OverlayRef) *EnvSpec {
	spec := minimalSpec()
	spec.Overlays = overlays

	return spec
}

func TestEnvSpecValidateOverlays(t *testing.T) {
	t.Parallel()

	t.Run("checks the inputs of one overlay", func(t *testing.T) {
		t.Parallel()

		pixiFiles := map[string]string{
			PixiManifestFile: "[workspace]\nchannels = [\"conda-forge\"]\n",
			PixiLockFile:     testPixiLockBody,
		}

		cases := []struct {
			name     string
			overlay  OverlayRef
			wantPath string
			wantRule Rule
		}{
			{
				name: "oci with ref",
				overlay: OverlayRef{
					Name: testModelsOverlay,
					Kind: OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
			},
			{
				name: "pixi with inline manifest and lockfile",
				overlay: OverlayRef{
					Name:     "py",
					Kind:     OverlayKindPixi,
					LockPath: PixiLockFile,
					Files:    pixiFiles,
				},
			},
			{
				name: "proto with inline .prototools",
				overlay: OverlayRef{
					Name: "tools",
					Kind: OverlayKindProto,
					Files: map[string]string{
						ProtoToolsFile: "node = \"22\"\n",
					},
				},
			},
			{
				name: "mise with only .tool-versions",
				overlay: OverlayRef{
					Name: "web",
					Kind: OverlayKindMise,
					Files: map[string]string{
						ToolVersionsFile: "nodejs 22.11.0\n",
					},
				},
			},
			{
				name: "mise without mise.toml or .tool-versions",
				overlay: OverlayRef{
					Name: "web",
					Kind: OverlayKindMise,
					Files: map[string]string{
						"README.md": "# web\n",
					},
				},
				wantPath: testOverlayFilesPath,
				wantRule: RuleRequired,
			},
			{
				name: "unknown kind",
				overlay: OverlayRef{
					Name: "custom",
					Kind: "docker-volume",
					Ref:  testModelsImageRef,
				},
				wantPath: "overlays[0].kind",
				wantRule: RuleEnum,
			},
			{
				name: "oci without ref",
				overlay: OverlayRef{
					Name: testModelsOverlay,
					Kind: OverlayKindOCI,
				},
				wantPath: "overlays[0].ref",
				wantRule: RuleRequired,
			},
			{
				name: "oci with files",
				overlay: OverlayRef{
					Name:  testModelsOverlay,
					Kind:  OverlayKindOCI,
					Ref:   testModelsImageRef,
					Files: pixiFiles,
				},
				wantPath: testOverlayFilesPath,
				wantRule: RuleExclusive,
			},
			{
				name: "pixi without pixi.toml",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiLockFile: testPixiLockBody,
					},
				},
				wantPath: `overlays[0].files["pixi.toml"]`,
				wantRule: RuleRequired,
			},
			{
				name: "proto without .prototools",
				overlay: OverlayRef{
					Name: "tools",
					Kind: OverlayKindProto,
				},
				wantPath: `overlays[0].files[".prototools"]`,
				wantRule: RuleRequired,
			},
			{
				name: "lockPath not among files",
				overlay: OverlayRef{
					Name:     "py",
					Kind:     OverlayKindPixi,
					LockPath: "missing.lock",
					Files:    pixiFiles,
				},
				wantPath: "overlays[0].lockPath",
				wantRule: RuleRequired,
			},
			{
				name: "file escaping the overlay",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						"../etc/passwd":  "x",
					},
				},
				wantPath: `overlays[0].files["../etc/passwd"]`,
				wantRule: RulePath,
			},
			{
				name: "absolute file name",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						testEtcPasswd:    "x",
					},
				},
				wantPath: `overlays[0].files["/etc/passwd"]`,
				wantRule: RulePath,
			},
			{
				name: "files over the size limit",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						PixiLockFile:     strings.Repeat("x", MaxOverlayFilesBytes),
					},
				},
				wantPath: testOverlayFilesPath,
				wantRule: RuleSize,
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
				overlay: OverlayRef{
					Name:      testModelsOverlay,
					Kind:      OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/",
				},
				wantPath: testOverlayMount,
				wantRule: RulePath,
			},
			{
				name: "mount path over a system directory",
				overlay: OverlayRef{
					Name:      testModelsOverlay,
					Kind:      OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/usr/local",
				},
				wantPath: testOverlayMount,
				wantRule: RulePath,
			},
			{
				name: "mount path of a dedicated directory",
				overlay: OverlayRef{
					Name:      testModelsOverlay,
					Kind:      OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "/models/demo",
				},
			},
			{
				name: "relative mount path",
				overlay: OverlayRef{
					Name:      testModelsOverlay,
					Kind:      OverlayKindOCI,
					Ref:       testModelsImageRef,
					MountPath: "models",
				},
				wantPath: testOverlayMount,
				wantRule: RulePath,
			},
			{
				name: "name that is not a path segment",
				overlay: OverlayRef{
					Name: "Py Env",
					Kind: OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
				wantPath: testOverlayName,
				wantRule: RuleFormat,
			},
			{
				name: "empty name",
				overlay: OverlayRef{
					Kind: OverlayKindOCI,
					Ref:  testModelsImageRef,
				},
				wantPath: testOverlayName,
				wantRule: RuleRequired,
			},
			{
				name: "overlay file with backslash traversal",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						`..\..\escape`:   "x",
					},
				},
				wantPath: `overlays[0].files["..\\..\\escape"]`,
				wantRule: RulePath,
			},
			{
				name: "overlay file with drive volume",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						"C:escape":       "x",
					},
				},
				wantPath: `overlays[0].files["C:escape"]`,
				wantRule: RulePath,
			},
			{
				name: "overlay file named dot",
				overlay: OverlayRef{
					Name: "py",
					Kind: OverlayKindPixi,
					Files: map[string]string{
						PixiManifestFile: testPixiManifest,
						".":              "x",
					},
				},
				wantPath: `overlays[0].files["."]`,
				wantRule: RulePath,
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
			OverlayRef{
				Name:      "shared",
				Kind:      OverlayKindOCI,
				Ref:       "registry.example.com/a:v1",
				MountPath: "/a",
			},
			OverlayRef{
				Name:      "shared",
				Kind:      OverlayKindNix,
				Ref:       "registry.example.com/b:v1",
				MountPath: "/b",
			},
		).Validate()
		requireFieldError(t, err, "overlays[1].name", RuleUnique)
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
			OverlayRef{
				Name:      testModelsOverlay,
				Kind:      OverlayKindOCI,
				Ref:       testModelsImageRef,
				MountPath: "/models",
			},
			OverlayRef{
				Name:      "inner",
				Kind:      OverlayKindOCI,
				Ref:       testModelsImageRef,
				MountPath: "/models/inner",
			},
		).Validate()
		requireFieldError(t, err, "overlays[1].mountPath", RuleDisjoint)
		require.Contains(t, err.Error(), "/models/inner")
	})
}
