package proto

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func replayInput(t *testing.T) overlays.Input {
	t.Helper()

	return overlays.Input{
		Overlay: envspec.OverlayRef{
			Name: "tools",
			Kind: envspec.OverlayKindProto,
		},
		MountPath: filepath.Join(t.TempDir(), "tools"),
	}
}

func TestBuilderReplay(t *testing.T) {
	t.Parallel()

	t.Run("runs proto install with the overlay as PROTO_HOME", func(t *testing.T) {
		t.Parallel()

		in := replayInput(t)
		assert.Equal(t, []step.Step{
			{
				Name: "overlay-tools",
				Args: []string{
					"proto",
					"install",
				},
				Dir: in.MountPath,
				Env: map[string]string{
					homeEnv: in.MountPath,
				},
			},
		}, Builder{}.ReplaySteps(in))
	})

	t.Run("puts the overlay bin and every tool bin on PATH", func(t *testing.T) {
		t.Parallel()

		in := replayInput(t)
		toolBin := filepath.Join(in.MountPath, "tools", "node", "22.0.0", "bin")
		require.NoError(t, os.MkdirAll(toolBin, 0o755))

		activation, err := Builder{}.ReadReplayActivation(context.Background(), in, nil)
		require.NoError(t, err)
		assert.Equal(t, &envspec.ActivationSpec{
			PathPrepend: []string{
				filepath.Join(in.MountPath, "bin"),
				toolBin,
			},
			Env: map[string]string{
				homeEnv: in.MountPath,
			},
		}, activation)
	})
}
