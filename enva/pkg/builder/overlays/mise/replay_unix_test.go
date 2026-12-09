//go:build unix

package mise

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/builder/overlays"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

// fakeEnv is a mise that prints the `mise env --json` output of node
// installed into the directory it runs in, with the config dir it trusts.
const fakeEnv = `#!/bin/sh
cat <<JSON
{"PATH":"$PWD/installs/node/22/bin:$PATH","TRUSTED":"$MISE_TRUSTED_CONFIG_PATHS"}
JSON
`

func TestBuilderReadReplayActivation(t *testing.T) {
	t.Parallel()

	tools := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tools, "mise"), []byte(fakeEnv), 0o755))
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	in := overlays.ReplayInput{
		Overlay:  testInput(t.TempDir()).Overlay,
		Dir:      dir,
		ToolsDir: tools,
	}

	activation, err := Builder{}.ReadReplayActivation(context.Background(), in, []string{
		"PATH=/usr/bin:/bin",
	})
	require.NoError(t, err)
	assert.Equal(t, &envspec.ActivationSpec{
		PathPrepend: []string{
			filepath.Join(dir, "installs", "node", "22", "bin"),
		},
		Env: map[string]string{
			"TRUSTED": dir,
		},
	}, activation)
}

// TestBuilderReplayRealMise installs a small tool from a mise.toml with
// the mise on PATH, ignoring a mise.toml of the parent directory and the
// user's global config. It downloads the tool, see realToolsVariable.
func TestBuilderReplayRealMise(t *testing.T) {
	t.Parallel()

	binary := lookRealMise(t)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	dir := filepath.Join(parent, "tools")
	require.NoError(t, os.MkdirAll(dir, 0o755))

	jq := "[tools]\n\"aqua:jqlang/jq\" = \"1.7.1\"\n"
	ripgrep := "[tools]\n\"aqua:BurntSushi/ripgrep\" = \"14.1.1\"\n"

	require.NoError(t, os.WriteFile(filepath.Join(dir, envspec.MiseConfigFile), []byte(jq), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(parent, envspec.MiseConfigFile), []byte(ripgrep), 0o644))

	in := overlays.ReplayInput{
		Overlay: envspec.OverlayRef{
			Name: "tools",
			Kind: envspec.OverlayKindMise,
		},
		Dir:      dir,
		ToolsDir: filepath.Dir(binary),
	}
	env := []string{
		"HOME=" + t.TempDir(),
		"PATH=/usr/bin:/bin",
	}

	steps := Builder{}.ReplaySteps(in)
	require.Len(t, steps, 1)
	cmd := exec.CommandContext(context.Background(), steps[0].Args[0], steps[0].Args[1:]...)
	cmd.Dir = steps[0].Dir
	cmd.Env = utils.MergeEnv(env, steps[0].Env)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	activation, err := Builder{}.ReadReplayActivation(context.Background(), in, env)
	require.NoError(t, err)
	require.Len(t, activation.PathPrepend, 1, "only the overlay's own config is read")
	assert.True(t, strings.HasPrefix(activation.PathPrepend[0], dir), activation.PathPrepend[0])
	assert.FileExists(t, filepath.Join(activation.PathPrepend[0], "jq"))
}

// realToolsVariable opts in to the tests that install real tools.
//
// NOTICE: those tests download toolchains, a rust toolchain among them, so
// plain `go test` and `make test` skip them; run them with
// RC_TEST_REAL_TOOLS=1 and mise on PATH when changing how mise is run.
const realToolsVariable = "RC_TEST_REAL_TOOLS"

// lookRealMise returns the mise on PATH for a test that installs real
// tools, and skips the test unless realToolsVariable is 1 and mise is
// installed.
func lookRealMise(t *testing.T) string {
	t.Helper()

	if os.Getenv(realToolsVariable) != "1" {
		t.Skip(realToolsVariable + "=1 runs the tests that download tools")
	}

	binary, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise is not installed")
	}

	return binary
}
