package toolchains_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/detect"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/golang"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/mise"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/node"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/pixi"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/proto"
	"github.com/nekomeowww/rc/envbuild/pkg/toolchains/python"
)

const (
	testPixiManifest = "[project]\nname = \"demo\"\n"
	testPixiLock     = "version: 6\n"
	testProtoTools   = "node = \"22\"\n"
	testGoVersion    = "1.26.0"
	testGoMod        = "module example.com/demo\n\ngo 1.26.0\n"
	testLatest       = "latest"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()

	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
}

func TestDetectRepository(t *testing.T) {
	t.Parallel()

	t.Run("detects all supported manifests", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			pixi.ManifestFile: testPixiManifest,
			pixi.LockFile:     testPixiLock,
			mise.ConfigFile:   "[tools]\nrust = \"1.84\"\n",
			node.ManifestFile: `{"name":"demo","engines":{"node":"22"}}`,
			golang.ModFile:    testGoMod,
			"pyproject.toml":  "[project]\nname = \"demo\"\nrequires-python = \">=3.13\"\n\n[tool.uv]\ndev-dependencies = []\n",
		})

		spec, err := toolchains.DetectRepository(t.Context(), dir)
		require.NoError(t, err)
		require.NotNil(t, spec)

		assert.Equal(t, envspec.SchemaVersionV1, spec.SchemaVersion)
		assert.Equal(t, envspec.DefaultBasePreset, spec.Base.Preset)
		assert.Equal(t, envspec.DefaultWorkdir, spec.Runtime.Workdir)

		require.Len(t, spec.Overlays, 1)
		assert.Equal(t, envspec.OverlayRef{
			Name:     pixi.Name,
			Kind:     envspec.OverlayKindPixi,
			LockPath: pixi.LockFile,
			Default:  true,
			Files: map[string]string{
				pixi.ManifestFile: testPixiManifest,
				pixi.LockFile:     testPixiLock,
			},
		}, spec.Overlays[0])

		require.NotNil(t, spec.UserSpace)
		assert.Equal(t, envspec.ToolManagerMise, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			"rust":      "1.84",
			node.Name:   "22",
			"go":        testGoVersion,
			python.Name: "3.13",
			"uv":        testLatest,
		}, spec.UserSpace.Tools)
	})

	t.Run("detects a proto overlay next to a pixi overlay", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			pixi.ManifestFile: testPixiManifest,
			proto.ToolsFile:   testProtoTools,
		})

		spec, err := toolchains.DetectRepository(t.Context(), dir)
		require.NoError(t, err)
		require.Len(t, spec.Overlays, 2)
		assert.Equal(t, envspec.OverlayKindPixi, spec.Overlays[0].Kind)
		assert.Empty(t, spec.Overlays[0].LockPath)
		assert.Equal(t, envspec.OverlayKindProto, spec.Overlays[1].Kind)
		assert.Equal(t, testProtoTools, spec.Overlays[1].Files[proto.ToolsFile])
	})

	t.Run("prefers the mise version of a tool over the language manifest", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			mise.ConfigFile:   "[tools]\nnode = \"20\"\n",
			node.ManifestFile: `{"engines":{"node":"22"}}`,
		})

		spec, err := toolchains.DetectRepository(t.Context(), dir)
		require.NoError(t, err)
		assert.Equal(t, "20", spec.UserSpace.Tools[node.Name])
	})

	t.Run("keeps detecting other toolchains when one manifest is malformed", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			mise.ConfigFile:   "[tools\n",
			node.ManifestFile: `{"engines":{"node":"22"}}`,
			golang.ModFile:    testGoMod,
		})

		spec, err := toolchains.DetectRepository(t.Context(), dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `detector "mise"`)
		require.NotNil(t, spec)
		require.NotNil(t, spec.UserSpace)
		assert.Empty(t, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			node.Name: "22",
			"go":      testGoVersion,
		}, spec.UserSpace.Tools)
	})

	t.Run("produces a minimal valid spec for an empty directory", func(t *testing.T) {
		t.Parallel()

		spec, err := toolchains.DetectRepository(t.Context(), t.TempDir())
		require.NoError(t, err)
		require.NotNil(t, spec)
		assert.Equal(t, envspec.SchemaVersionV1, spec.SchemaVersion)
		assert.Nil(t, spec.UserSpace)
		assert.Empty(t, spec.Overlays)
	})

	t.Run("fails for a missing directory", func(t *testing.T) {
		t.Parallel()

		_, err := toolchains.DetectRepository(t.Context(), filepath.Join(t.TempDir(), "does-not-exist"))
		require.Error(t, err)
	})

	t.Run("fails for a file", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			golang.ModFile: "module example.com/demo\n",
		})

		_, err := toolchains.DetectRepository(t.Context(), filepath.Join(dir, golang.ModFile))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is not a directory")
	})
}

func TestEnvSpec(t *testing.T) {
	t.Parallel()

	t.Run("rejects an overlay of an unknown kind", func(t *testing.T) {
		t.Parallel()

		_, err := toolchains.EnvSpec(detect.Results{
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

		spec, err := toolchains.EnvSpec(detect.Results{
			{
				Group: detect.GroupToolManager,
				Name:  proto.Name,
			},
			{
				Group: detect.GroupToolManager,
				Name:  mise.Name,
			},
		})
		require.NoError(t, err)
		assert.Equal(t, envspec.ToolManagerProto, spec.UserSpace.ToolManager)
	})
}

func TestDetectors(t *testing.T) {
	t.Parallel()

	t.Run("registers every toolchain once", func(t *testing.T) {
		t.Parallel()

		detectors := toolchains.NewRegistry().Detectors()
		names := make([]string, 0, len(detectors))
		for _, d := range detectors {
			names = append(names, d.Name())
		}
		assert.Equal(t, []string{
			"pixi",
			proto.Name,
			mise.Name,
			node.Name,
			"go",
			python.Name,
		}, names)
	})

	t.Run("reports an unreadable manifest without stopping", func(t *testing.T) {
		t.Parallel()

		errDenied := errors.New("permission denied")
		results, err := toolchains.NewRegistry().Run(context.Background(), deniedFS{
			name: node.ManifestFile,
			err:  errDenied,
		})
		require.ErrorIs(t, err, errDenied)
		assert.Empty(t, results)
	})
}

// deniedFS fails to stat one file and reports every other file as missing.
type deniedFS struct {
	name string
	err  error
}

func (f deniedFS) Open(name string) (fs.File, error) {
	if name == f.name {
		return nil, &fs.PathError{
			Op:   "open",
			Path: name,
			Err:  f.err,
		}
	}

	return nil, &fs.PathError{
		Op:   "open",
		Path: name,
		Err:  fs.ErrNotExist,
	}
}
