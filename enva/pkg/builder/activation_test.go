package builder

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestReadActivation(t *testing.T) {
	t.Parallel()

	t.Run("reads installed proto overlay activation and warns on missing overlay", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		toolBin := filepath.Join(root, "opt", "rc", "envs", "proto-env", "tools", "node", "22.0.0", "bin")
		require.NoError(t, os.MkdirAll(toolBin, 0o755))

		spec := &envspec.EnvSpec{
			Overlays: []envspec.OverlayRef{
				{
					Name:      "proto-env",
					Kind:      envspec.OverlayKindProto,
					MountPath: "/opt/rc/envs/proto-env",
				},
				{
					Name:      "missing",
					Kind:      envspec.OverlayKindProto,
					MountPath: "/opt/rc/envs/missing",
				},
			},
		}

		activation, warnings := ReadActivation(context.Background(), spec, WithActivationRoot(root))
		protoRoot := filepath.Join(root, "opt", "rc", "envs", "proto-env")
		assert.Equal(t, []string{
			filepath.Join(protoRoot, "bin"),
			toolBin,
		}, activation.PathPrepend)
		assert.Equal(t, map[string]string{
			"PROTO_HOME": protoRoot,
		}, activation.Env)
		require.Len(t, warnings, 1)
		assert.Contains(t, warnings[0], "missing")
	})
}
