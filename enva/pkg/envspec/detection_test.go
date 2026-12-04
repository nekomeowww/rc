package envspec

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/detect"
)

const (
	testProtoNode  = "node = \"22\"\n"
	testPythonTool = "python"
	testPython311  = "3.11"
)

func TestNewFromDetection(t *testing.T) {
	t.Parallel()

	t.Run("builds overlays, the tool manager, and tools", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Detector: testPixiName,
				Group:    detect.GroupOverlay,
				Name:     testPixiName,
				Source:   PixiManifestFile,
				LockFile: PixiLockFile,
				Files: map[string]string{
					PixiManifestFile: testPixiManifest,
					PixiLockFile:     testPixiLockBody,
				},
			},
			{
				Detector: string(OverlayKindProto),
				Group:    detect.GroupOverlay,
				Name:     string(OverlayKindProto),
				Files: map[string]string{
					ProtoToolsFile: testProtoNode,
				},
			},
			{
				Detector: string(ToolManagerMise),
				Group:    detect.GroupToolManager,
				Name:     string(ToolManagerMise),
			},
			{
				Detector: string(ToolManagerMise),
				Group:    detect.GroupTool,
				Name:     testNodeTool,
				Version:  "20",
			},
			{
				Detector: testNodeTool,
				Group:    detect.GroupTool,
				Name:     testNodeTool,
				Version:  "22",
			},
			{
				Detector: "go",
				Group:    detect.GroupTool,
				Name:     "go",
				Version:  "1.26.0",
			},
		})
		require.NoError(t, err)
		assert.Equal(t, SchemaVersionV1, spec.SchemaVersion)
		assert.Equal(t, PlatformSpec{
			OS:   OSLinux,
			Arch: ArchAMD64,
		}, spec.Platform)
		assert.Equal(t, DefaultBasePreset, spec.Base.Preset)
		assert.Equal(t, DefaultWorkdir, spec.Runtime.Workdir)
		assert.Equal(t, []OverlayRef{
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
			{
				Name:    string(OverlayKindProto),
				Kind:    OverlayKindProto,
				Default: true,
				Files: map[string]string{
					ProtoToolsFile: testProtoNode,
				},
			},
		}, spec.Overlays)
		require.NotNil(t, spec.UserSpace)
		assert.Equal(t, ToolManagerMise, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			testNodeTool: "20",
			"go":         "1.26.0",
		}, spec.UserSpace.Tools, "the first result of a tool wins")
	})

	t.Run("builds tools without a tool manager", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Group:   detect.GroupTool,
				Name:    testNodeTool,
				Version: "22",
			},
		})
		require.NoError(t, err)
		require.NotNil(t, spec.UserSpace)
		assert.Empty(t, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			testNodeTool: "22",
		}, spec.UserSpace.Tools)
	})

	t.Run("builds a minimal EnvSpec from no results", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(nil)
		require.NoError(t, err)
		assert.Equal(t, SchemaVersionV1, spec.SchemaVersion)
		assert.Nil(t, spec.UserSpace)
		assert.Empty(t, spec.Overlays)
	})

	t.Run("applies the platform, base, and workdir options", func(t *testing.T) {
		t.Parallel()

		platform := PlatformSpec{
			OS:   OSLinux,
			Arch: ArchARM64,
		}
		spec, err := NewFromDetection(nil,
			WithPlatform(platform),
			WithBase(BaseSpec{
				Image: testModelsImageRef,
			}),
			WithWorkdir("/home/user/src"),
		)
		require.NoError(t, err)
		assert.Equal(t, platform, spec.Platform)
		assert.Equal(t, BaseSpec{
			Image: testModelsImageRef,
		}, spec.Base)
		assert.Equal(t, "/home/user/src", spec.Runtime.Workdir)
	})

	t.Run("rejects an overlay of an unknown kind", func(t *testing.T) {
		t.Parallel()

		_, err := NewFromDetection(detect.Results{
			{
				Group: detect.GroupOverlay,
				Name:  "conda",
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "overlays[0].kind")
	})

	t.Run("takes the first tool manager", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Group: detect.GroupToolManager,
				Name:  string(OverlayKindProto),
			},
			{
				Group: detect.GroupToolManager,
				Name:  string(ToolManagerMise),
			},
		})
		require.NoError(t, err)
		assert.Equal(t, ToolManagerProto, spec.UserSpace.ToolManager)
	})

	t.Run("skips tools resolved at build, ignored, or already named under a backend", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Group: detect.GroupOverlay,
				Name:  testPixiName,
				Files: map[string]string{
					PixiManifestFile: testPixiManifest,
				},
			},
			{
				Group:           detect.GroupTool,
				Name:            "go",
				ResolvedAtBuild: true,
			},
			{
				Group:           detect.GroupTool,
				Name:            "supabase",
				ResolvedAtBuild: true,
			},
			{
				Group:   detect.GroupTool,
				Name:    "npm:pnpm",
				Version: "9.15.0",
			},
			{
				Group:   detect.GroupTool,
				Name:    "pnpm",
				Version: "9.15.4",
			},
			{
				Group:   detect.GroupTool,
				Name:    testPythonTool,
				Version: testPython311,
				Ignored: "provided by overlay pixi",
			},
			{
				Group:   detect.GroupTool,
				Name:    "go",
				Version: "1.27.4",
			},
		})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			"go":       "1.27.4",
			"npm:pnpm": "9.15.0",
		}, spec.UserSpace.Tools)
	})

	t.Run("names an overlay of a non-default environment after it", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{
			PixiManifestFile: testPixiManifest,
		}
		spec, err := NewFromDetection(detect.Results{
			{
				Group: detect.GroupOverlay,
				Name:  testPixiName,
				Files: files,
			},
			{
				Group:   detect.GroupOverlay,
				Name:    testPixiName,
				EnvName: "docs",
				Files:   files,
			},
		})
		require.NoError(t, err)
		assert.Equal(t, []OverlayRef{
			{
				Name:    testPixiName,
				Kind:    OverlayKindPixi,
				Default: true,
				Files:   files,
			},
			{
				Name:    testPixiName + "-docs",
				Kind:    OverlayKindPixi,
				EnvName: "docs",
				Default: true,
				Files:   files,
			},
		}, spec.Overlays)
	})

	t.Run("leaves out a lockfile too large to inline and reports it", func(t *testing.T) {
		t.Parallel()

		lock := strings.Repeat("x", MaxOverlayFilesBytes)
		spec, err := NewFromDetection(detect.Results{
			{
				Group:    detect.GroupOverlay,
				Name:     testPixiName,
				LockFile: PixiLockFile,
				Files: map[string]string{
					PixiManifestFile: testPixiManifest,
					PixiLockFile:     lock,
				},
			},
			{
				Group:   detect.GroupTool,
				Name:    "rust",
				Version: "1.99.1",
			},
		})

		var incomplete *IncompleteError
		require.ErrorAs(t, err, &incomplete)
		assert.Equal(t, []Omission{
			{
				Field: `overlays[0].files["pixi.lock"]`,
				Reason: fmt.Sprintf(
					"the lockfile holds %d bytes, and with it the files would exceed %d; the overlay solves without it",
					len(lock),
					MaxOverlayFilesBytes,
				),
				Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(lock))),
			},
		}, incomplete.Omissions)
		assert.Contains(t, err.Error(), `overlays[0].files["pixi.lock"] left out: the lockfile holds`)

		require.NotNil(t, spec, "the EnvSpec stays usable")
		require.NoError(t, spec.Validate())
		assert.Equal(t, []OverlayRef{
			{
				Name:    testPixiName,
				Kind:    OverlayKindPixi,
				Default: true,
				Files: map[string]string{
					PixiManifestFile: testPixiManifest,
				},
			},
		}, spec.Overlays)
		assert.Equal(t, map[string]string{
			"rust": "1.99.1",
		}, spec.UserSpace.Tools)
	})

	t.Run("rejects a manifest too large to inline", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Group: detect.GroupOverlay,
				Name:  testPixiName,
				Files: map[string]string{
					PixiManifestFile: strings.Repeat("x", MaxOverlayFilesBytes),
				},
			},
		})
		require.Error(t, err)
		assert.Nil(t, spec)
		var incomplete *IncompleteError
		assert.False(t, errors.As(err, &incomplete))
		assert.Contains(t, err.Error(), "overlays[0].files")
	})

	t.Run("keeps only the tools limited to the target platform", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Group:   detect.GroupTool,
				Name:    "xcodegen",
				Version: "2.46.0",
				Platforms: []string{
					OSDarwin.String(),
				},
			},
			{
				Group:   detect.GroupTool,
				Name:    "swiftlint",
				Version: "0.62.2",
				Platforms: []string{
					OSDarwin.String(),
					"linux",
				},
			},
			{
				Group:   detect.GroupTool,
				Name:    "hk",
				Version: "1",
				Platforms: []string{
					"linux/arm64",
				},
			},
			{
				Group:   detect.GroupTool,
				Name:    "lazygit",
				Version: "0.50",
				Platforms: []string{
					"linux/amd64",
				},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			"lazygit":   "0.50",
			"swiftlint": "0.62.2",
		}, spec.UserSpace.Tools)
	})

	t.Run("leaves out tools a repository plugin installs and overlays it cannot build", func(t *testing.T) {
		t.Parallel()

		spec, err := NewFromDetection(detect.Results{
			{
				Group:  detect.GroupOverlay,
				Name:   testPixiName,
				Source: "pyproject.toml > tool > pixi",
				Files: map[string]string{
					"pyproject.toml": "[tool.pixi.workspace]\n",
				},
			},
			{
				Group: detect.GroupToolManager,
				Name:  string(ToolManagerMise),
				Plugins: map[string]string{
					"godot": "https://example.com/vfox-godot.git",
				},
			},
			{
				Group:   detect.GroupTool,
				Name:    "godot",
				Version: "4.7.2-stable_mono",
			},
			{
				Group:   detect.GroupTool,
				Name:    testNodeTool,
				Version: "24",
			},
			{
				Group:   detect.GroupTool,
				Name:    testPythonTool,
				Version: testPython311,
				Ignored: "provided by overlay pixi",
			},
		})

		var incomplete *IncompleteError
		require.ErrorAs(t, err, &incomplete)
		assert.Equal(t, []Omission{
			{
				Field:  "overlays",
				Reason: `the pixi overlay from pyproject.toml > tool > pixi lacks pixi.toml, which kind pixi requires`,
			},
			{
				Field: `userSpace.tools["godot"]`,
				Reason: "the tool installs with the repository's mise plugin from https://example.com/vfox-godot.git, " +
					"which the build does not install",
			},
		}, incomplete.Omissions)
		require.NotNil(t, spec)
		assert.Empty(t, spec.Overlays)
		assert.Equal(t, map[string]string{
			testNodeTool:   "24",
			testPythonTool: testPython311,
		}, spec.UserSpace.Tools, "a tool the left-out overlay provides is used again")
	})
}
