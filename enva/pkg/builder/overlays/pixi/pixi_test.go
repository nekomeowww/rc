package pixi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

const (
	testManifest = "[workspace]\n"
	testLock     = "version: 6\n"
	testEnvName  = "cuda"
)

func input(t *testing.T, ov envspec.OverlayRef) overlays.Input {
	t.Helper()

	return overlays.Input{
		Overlay:    ov,
		MountPath:  "/opt/rc/envs/" + ov.Name,
		Root:       t.TempDir(),
		ToolsDir:   "/run/rc/setup/prepared/bin",
		ScratchDir: t.TempDir(),
		LockMode:   envspec.LockModeFloating,
	}
}

func TestBuilder(t *testing.T) {
	t.Parallel()

	t.Run("writes a renamed lockfile as pixi.lock too", func(t *testing.T) {
		t.Parallel()

		ov := envspec.OverlayRef{
			Name:     "py",
			Kind:     envspec.OverlayKindPixi,
			LockPath: "locks/py.lock",
			Files: map[string]string{
				envspec.PixiManifestFile: testManifest,
				"locks/py.lock":          testLock,
			},
		}

		files := Builder{}.Files(ov)

		assert.Equal(t, testLock, files[envspec.PixiLockFile])
		assert.Equal(t, testLock, files["locks/py.lock"])
		assert.NotContains(t, ov.Files, envspec.PixiLockFile, "the overlay's own files stay unchanged")
	})

	t.Run("installs locked, or frozen in the frozen lock mode", func(t *testing.T) {
		t.Parallel()

		in := input(t, envspec.OverlayRef{
			Name: "py",
			Kind: envspec.OverlayKindPixi,
			Files: map[string]string{
				envspec.PixiManifestFile: testManifest,
				envspec.PixiLockFile:     testLock,
			},
		})

		s := Builder{}.InstallStep(in)
		assert.Equal(t, "overlay-py", s.Name)
		assert.Contains(t, s.Script, "pixi install --locked -e default --manifest-path /opt/rc/envs/py/pixi.toml")
		assert.Equal(t, filepath.Join(in.ScratchDir, "pixi-home"), s.Env["PIXI_HOME"])
		assert.Equal(t, filepath.Join(in.ScratchDir, "cache", "rattler"), s.Env["RATTLER_CACHE_DIR"])

		in.LockMode = envspec.LockModeFrozen
		assert.Contains(t, Builder{}.InstallStep(in).Script, "pixi install --frozen")
	})

	t.Run("activates the shell-hook variables of the environment", func(t *testing.T) {
		t.Parallel()

		in := input(t, envspec.OverlayRef{
			Name:    "py",
			Kind:    envspec.OverlayKindPixi,
			EnvName: testEnvName,
		})
		hook := `{"environment_variables":{` +
			`"CONDA_PREFIX":"/opt/rc/envs/py/.pixi/envs/cuda",` +
			`"PATH":"/opt/rc/envs/py/.pixi/envs/cuda/bin:/usr/bin",` +
			`"PIXI_EXE":"/run/rc/setup/bin/pixi"}}`
		require.NoError(t, os.WriteFile(filepath.Join(in.ScratchDir, "activation-py.json"), []byte(hook), 0o644))

		activation, err := Builder{}.ReadActivation(in)
		require.NoError(t, err)

		assert.Equal(t, &envspec.ActivationSpec{
			PathPrepend: []string{
				"/opt/rc/envs/py/.pixi/envs/cuda/bin",
			},
			Env: map[string]string{
				"CONDA_PREFIX": "/opt/rc/envs/py/.pixi/envs/cuda",
			},
		}, activation)
	})
}
