package envspec_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

func TestDetectRepository(t *testing.T) {
	t.Parallel()

	t.Run("detects all supported manifests", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pixi.toml"), []byte("[project]\nname = \"demo\"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "pixi.lock"), []byte(testPixiLockBody), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "mise.toml"), []byte("[tools]\nrust = \"1.84\"\n"), 0o644))
		require.NoError(t, os.WriteFile(
			filepath.Join(dir, "package.json"),
			[]byte(`{"name":"demo","engines":{"node":"22"}}`),
			0o644,
		))
		require.NoError(t, os.WriteFile(
			filepath.Join(dir, "go.mod"),
			[]byte("module example.com/demo\n\ngo 1.26.0\n"),
			0o644,
		))
		require.NoError(t, os.WriteFile(
			filepath.Join(dir, "pyproject.toml"),
			[]byte("[project]\nname = \"demo\"\nrequires-python = \">=3.13\"\n\n[tool.uv]\ndev-dependencies = []\n"),
			0o644,
		))

		spec, err := envspec.DetectRepository(dir)
		require.NoError(t, err)
		require.NotNil(t, spec)

		assert.Equal(t, envspec.SchemaVersionV1, spec.SchemaVersion)
		assert.Equal(t, envspec.DefaultBasePreset, spec.Base.Preset)
		assert.Equal(t, envspec.DefaultWorkdir, spec.Runtime.Workdir)

		require.Len(t, spec.Overlays, 1)
		assert.Equal(t, envspec.OverlayRef{
			Name:     testPixiName,
			Kind:     envspec.OverlayKindPixi,
			LockPath: testPixiLock,
			Default:  true,
			Files: map[string]string{
				envspec.PixiManifestFile: "[project]\nname = \"demo\"\n",
				testPixiLock:             testPixiLockBody,
			},
		}, spec.Overlays[0])

		require.NotNil(t, spec.UserSpace)
		assert.Equal(t, envspec.ToolManagerMise, spec.UserSpace.ToolManager)
		assert.Equal(t, map[string]string{
			"rust":       "1.84",
			testNodeTool: "22",
			"go":         "1.26.0",
			"python":     "3.13",
			"uv":         "latest",
		}, spec.UserSpace.Tools)
	})

	t.Run("produces a minimal valid spec for an empty directory", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		spec, err := envspec.DetectRepository(dir)
		require.NoError(t, err)
		require.NotNil(t, spec)
		assert.Equal(t, envspec.SchemaVersionV1, spec.SchemaVersion)
		assert.Nil(t, spec.UserSpace)
		assert.Empty(t, spec.Overlays)
	})

	t.Run("fails for a missing directory", func(t *testing.T) {
		t.Parallel()

		_, err := envspec.DetectRepository(filepath.Join(t.TempDir(), "does-not-exist"))
		require.Error(t, err)
	})
}
