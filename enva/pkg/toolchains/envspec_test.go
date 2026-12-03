package toolchains

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/golang"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/node"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/packagejson"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/proto"
	"github.com/nekomeowww/rc/enva/pkg/toolchains/python"
)

// The pixi and proto detectors write OverlayRef.Files under their own file
// names, and the builder reads them under the names of the EnvSpec overlay
// input contract, so the two must agree.
func TestOverlayFilesFollowEnvSpec(t *testing.T) {
	t.Parallel()

	assert.Equal(t, string(envspec.OverlayKindPixi), pixi.Name)
	assert.Equal(t, envspec.PixiManifestFile, pixi.ManifestFile)
	assert.Equal(t, envspec.PixiLockFile, pixi.LockFile)
	assert.Equal(t, []string{
		pixi.ManifestFile,
	}, envspec.OverlayKindPixi.RequiredFiles())
	assert.Equal(t, []string{
		pixi.LockFile,
	}, envspec.OverlayKindPixi.OptionalFiles())
	assert.Equal(t, string(envspec.OverlayKindProto), proto.Name)
	assert.Equal(t, envspec.ProtoToolsFile, proto.ToolsFile)
	assert.Equal(t, []string{
		proto.ToolsFile,
	}, envspec.OverlayKindProto.RequiredFiles())
}

func TestDetectIntoEnvSpec(t *testing.T) {
	t.Parallel()

	const (
		pixiManifest = "[workspace]\n"
		pixiLock     = "version: 6\n"
		goMod        = "module example.com/demo\n\ngo 1.26.1\n"
	)

	t.Run("builds a valid EnvSpec from every supported manifest", func(t *testing.T) {
		t.Parallel()

		results, err := Detect(t.Context(), fstest.MapFS{
			pixi.ManifestFile: &fstest.MapFile{
				Data: []byte(pixiManifest),
			},
			pixi.LockFile: &fstest.MapFile{
				Data: []byte(pixiLock),
			},
			mise.ConfigFile: &fstest.MapFile{
				Data: []byte("[tools]\nrust = \"1.84\"\n"),
			},
			packagejson.JSONFile: &fstest.MapFile{
				Data: []byte(`{"name":"demo","engines":{"node":"22"}}`),
			},
			golang.ModFile: &fstest.MapFile{
				Data: []byte(goMod),
			},
			python.ProjectFile: &fstest.MapFile{
				Data: []byte("[project]\nrequires-python = \">=3.13\"\n\n[tool.uv]\n"),
			},
		})
		require.NoError(t, err)

		spec, err := envspec.NewFromDetection(results)
		require.NoError(t, err)
		assert.Equal(t, []envspec.OverlayRef{
			{
				Name:     pixi.Name,
				Kind:     envspec.OverlayKindPixi,
				LockPath: pixi.LockFile,
				Default:  true,
				Files: map[string]string{
					pixi.ManifestFile: pixiManifest,
					pixi.LockFile:     pixiLock,
				},
			},
		}, spec.Overlays)
		require.NotNil(t, spec.UserSpace)
		assert.Equal(t, envspec.ToolManagerMise, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			"rust":        "1.84",
			node.Name:     "22",
			golang.Name:   "1.26.1",
			python.Name:   "3.13",
			python.UVName: "latest",
		}, spec.UserSpace.Tools)
	})

	t.Run("prefers the mise version of a tool over the language manifest", func(t *testing.T) {
		t.Parallel()

		results, err := Detect(t.Context(), fstest.MapFS{
			mise.ConfigFile: &fstest.MapFile{
				Data: []byte("[tools]\nnode = \"20\"\n"),
			},
			packagejson.JSONFile: &fstest.MapFile{
				Data: []byte(`{"engines":{"node":"22"}}`),
			},
		})
		require.NoError(t, err)

		spec, err := envspec.NewFromDetection(results)
		require.NoError(t, err)
		assert.Equal(t, "20", spec.UserSpace.Tools[node.Name])
	})

	t.Run("builds from the detectors that succeeded", func(t *testing.T) {
		t.Parallel()

		results, err := Detect(t.Context(), fstest.MapFS{
			mise.ConfigFile: &fstest.MapFile{
				Data: []byte("[tools\n"),
			},
			packagejson.JSONFile: &fstest.MapFile{
				Data: []byte(`{"engines":{"node":"22"}}`),
			},
			golang.ModFile: &fstest.MapFile{
				Data: []byte(goMod),
			},
		})
		require.Error(t, err)

		spec, err := envspec.NewFromDetection(results)
		require.NoError(t, err)
		require.NotNil(t, spec.UserSpace)
		assert.Empty(t, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			node.Name:   "22",
			golang.Name: "1.26.1",
		}, spec.UserSpace.Tools)
	})
}
