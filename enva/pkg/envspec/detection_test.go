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

const testProtoNode = "node = \"22\"\n"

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
				Name:    "python",
				Version: "3.11",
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

		var omitted *OmittedLockFilesError
		require.ErrorAs(t, err, &omitted)
		assert.Equal(t, []OmittedLockFile{
			{
				Overlay: testPixiName,
				Path:    PixiLockFile,
				Size:    len(lock),
				Digest:  fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(lock))),
			},
		}, omitted.LockFiles)
		assert.Contains(t, err.Error(), `overlay "pixi" left out its lockfile pixi.lock`)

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
		var omitted *OmittedLockFilesError
		assert.False(t, errors.As(err, &omitted))
		assert.Contains(t, err.Error(), "overlays[0].files")
	})
}
