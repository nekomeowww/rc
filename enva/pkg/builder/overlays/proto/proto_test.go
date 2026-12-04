package proto

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

func TestBuilder(t *testing.T) {
	t.Parallel()

	in := overlays.Input{
		Overlay: envspec.OverlayRef{
			Name: "tools",
			Kind: envspec.OverlayKindProto,
		},
		MountPath: "/opt/rc/setups/tools",
		Root:      t.TempDir(),
		ToolsDir:  "/run/rc/setup/prepared/bin",
	}

	t.Run("installs into the mount path as PROTO_HOME", func(t *testing.T) {
		t.Parallel()

		s := Builder{}.InstallStep(in)

		assert.Equal(t, "overlay-tools", s.Name)
		assert.Equal(t, "cd /opt/rc/setups/tools\n"+
			"mkdir -p bin && cp /run/rc/setup/prepared/bin/proto-shim bin/proto-shim\n"+
			"/run/rc/setup/prepared/bin/proto install", s.Script)
		assert.Equal(t, "/opt/rc/setups/tools", s.Env["PROTO_HOME"])
	})

	t.Run("puts every installed tool's bin on PATH", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, os.MkdirAll(filepath.Join(in.Root, "opt/rc/setups/tools/tools/node/22.0.0/bin"), 0o755))

		activation, err := Builder{}.ReadActivation(in)
		require.NoError(t, err)

		assert.Equal(t, &envspec.ActivationSpec{
			PathPrepend: []string{
				"/opt/rc/setups/tools/bin",
				"/opt/rc/setups/tools/tools/node/22.0.0/bin",
			},
			Env: map[string]string{
				"PROTO_HOME": "/opt/rc/setups/tools",
			},
		}, activation)
	})
}
