package pixi

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestBuilderReplaySteps(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "py")
	ov := envspec.OverlayRef{
		Name:    "py",
		Kind:    envspec.OverlayKindPixi,
		EnvName: testEnvName,
		Files: map[string]string{
			envspec.PixiManifestFile: testManifest,
			envspec.PixiLockFile:     testLock,
		},
	}

	tests := []struct {
		name     string
		toolsDir string
		files    map[string]string
		want     []string
	}{
		{
			name:     "installs locked with the tool in the tools dir",
			toolsDir: "/opt/rc/env-tools",
			files:    ov.Files,
			want: []string{
				filepath.Join("/opt/rc/env-tools", "pixi"),
				"install",
				"--locked",
				"-e",
				testEnvName,
				"--manifest-path",
				filepath.Join(dir, envspec.PixiManifestFile),
			},
		},
		{
			name: "solves without a lockfile with the tool on PATH",
			files: map[string]string{
				envspec.PixiManifestFile: testManifest,
			},
			want: []string{
				"pixi",
				"install",
				"-e",
				testEnvName,
				"--manifest-path",
				filepath.Join(dir, envspec.PixiManifestFile),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			in := overlays.ReplayInput{
				Overlay:  ov,
				Dir:      dir,
				ToolsDir: tt.toolsDir,
				LockMode: envspec.LockModeFloating,
			}
			in.Overlay.Files = tt.files

			assert.Equal(t, []step.Step{
				{
					Name: "overlay-py",
					Args: tt.want,
					Dir:  dir,
				},
			}, Builder{}.ReplaySteps(in))
		})
	}
}
