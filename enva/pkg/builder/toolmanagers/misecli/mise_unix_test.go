//go:build unix

package misecli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/utils"
)

// testPath is the PATH the tests run mise with.
const testPath = "PATH=/usr/bin:/bin"

// fakeEnv is a mise that prints the `mise env --json` output of node
// installed under its data directory, and a warning on stderr.
const fakeEnv = `#!/bin/sh
echo "mise WARN env ran" >&2
cat <<JSON
{"PATH":"$MISE_DATA_DIR/installs/node/22/bin:$PATH","NODE_OPTIONS":"--max-old-space-size=4096"}
JSON
`

func TestReadActivation(t *testing.T) {
	t.Parallel()

	tools := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tools, Tool), []byte(fakeEnv), 0o755))
	data := filepath.Join(t.TempDir(), "mise")

	activation, err := ReadActivation(context.Background(), Input{
		Tools: map[string]string{
			testNode: "22",
		},
		Binary:     filepath.Join(tools, Tool),
		DataDir:    data,
		ScratchDir: t.TempDir(),
	}, []string{
		testPath,
	})
	require.NoError(t, err)
	assert.Equal(t, &envspec.ActivationSpec{
		PathPrepend: []string{
			filepath.Join(data, "installs", testNode, "22", "bin"),
		},
		Env: map[string]string{
			"NODE_OPTIONS": "--max-old-space-size=4096",
		},
	}, activation)

	t.Run("reports mise's error", func(t *testing.T) {
		t.Parallel()

		failing := filepath.Join(t.TempDir(), Tool)
		require.NoError(t, os.WriteFile(failing, []byte("#!/bin/sh\necho 'no such tool' >&2\nexit 1\n"), 0o755))
		_, err := ReadActivation(context.Background(), Input{
			Binary: failing,
		}, nil)
		require.ErrorContains(t, err, "no such tool")
	})
}

// TestRealMise installs a small tool with the mise on PATH and reads its
// activation. It downloads the tool, see realToolsVariable.
func TestRealMise(t *testing.T) {
	t.Parallel()

	binary := lookRealMise(t)
	home := t.TempDir()
	in := Input{
		Tools: map[string]string{
			"aqua:jqlang/jq": "1.7.1",
		},
		Binary:     binary,
		DataDir:    filepath.Join(t.TempDir(), "mise"),
		ScratchDir: t.TempDir(),
	}
	env := []string{
		"HOME=" + home,
		testPath,
		"MISE_CONFIG_DIR=" + filepath.Join(home, ".config", "mise"),
	}

	s := InstallStep(in)
	cmd := exec.CommandContext(context.Background(), s.Args[0], s.Args[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = utils.MergeEnv(env, s.Env)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	activation, err := ReadActivation(context.Background(), in, env)
	require.NoError(t, err)
	require.Len(t, activation.PathPrepend, 1)
	assert.True(t, strings.HasPrefix(activation.PathPrepend[0], in.DataDir), activation.PathPrepend[0])
	_, err = os.Stat(filepath.Join(activation.PathPrepend[0], "jq"))
	require.NoError(t, err)
}

// TestRealMiseRust installs rust with the mise on PATH and checks that
// rustup puts the toolchain under the data directory, not in the home. It
// downloads a rust toolchain, see realToolsVariable.
func TestRealMiseRust(t *testing.T) {
	t.Parallel()

	binary := lookRealMise(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	in := Input{
		Tools: map[string]string{
			"rust": "1.84.0",
		},
		Binary:     binary,
		DataDir:    filepath.Join(t.TempDir(), "mise"),
		ScratchDir: t.TempDir(),
	}
	env := []string{
		"HOME=" + home,
		testPath,
		"MISE_CONFIG_DIR=" + filepath.Join(home, ".config", "mise"),
	}

	s := InstallStep(in)
	cmd := exec.CommandContext(context.Background(), s.Args[0], s.Args[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = utils.MergeEnv(env, s.Env)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	activation, err := ReadActivation(context.Background(), in, env)
	require.NoError(t, err)

	cargoHome := filepath.Join(in.DataDir, "cargo")
	assert.Equal(t, []string{
		filepath.Join(cargoHome, "bin"),
	}, activation.PathPrepend)
	assert.Equal(t, cargoHome, activation.Env["CARGO_HOME"])
	assert.Equal(t, filepath.Join(in.DataDir, "rustup"), activation.Env["RUSTUP_HOME"])
	assert.FileExists(t, filepath.Join(cargoHome, "bin", "cargo"))
	assert.NoDirExists(t, filepath.Join(home, ".cargo"), "nothing is installed into the home")
	assert.NoDirExists(t, filepath.Join(home, ".rustup"))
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
