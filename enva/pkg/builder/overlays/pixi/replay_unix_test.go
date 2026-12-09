//go:build unix

package pixi

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
)

// fakeShellHook is a pixi that prints the shell-hook output of an
// environment under the directory it runs in, and a warning on stderr.
const fakeShellHook = `#!/bin/sh
echo "WARN shell-hook ran" >&2
cat <<JSON
{"environment_variables":{
"CONDA_PREFIX":"$PWD/.pixi/envs/default",
"PATH":"$PWD/.pixi/envs/default/bin:$PATH",
"PIXI_EXE":"/opt/rc/env-tools/pixi",
"PIXI_PROJECT_ROOT":"$PWD"}}
JSON
`

func TestBuilderReadReplayActivation(t *testing.T) {
	t.Parallel()

	tools := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tools, "pixi"), []byte(fakeShellHook), 0o755))
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	in := overlays.ReplayInput{
		Overlay: envspec.OverlayRef{
			Name: "py",
			Kind: envspec.OverlayKindPixi,
		},
		Dir:      dir,
		ToolsDir: tools,
	}

	activation, err := Builder{}.ReadReplayActivation(context.Background(), in, []string{
		"PATH=/usr/bin:/bin",
	})
	require.NoError(t, err)
	assert.Equal(t, &envspec.ActivationSpec{
		PathPrepend: []string{
			filepath.Join(dir, ".pixi", "envs", "default", "bin"),
		},
		Env: map[string]string{
			"CONDA_PREFIX":      filepath.Join(dir, ".pixi", "envs", "default"),
			"PIXI_PROJECT_ROOT": dir,
		},
	}, activation)
}
