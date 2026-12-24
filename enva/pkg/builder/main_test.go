//go:build unix

package builder

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fakePixi installs an environment with a python under the manifest's
// directory, and prints its shell-hook output.
const fakePixi = `#!/bin/sh
case "$1" in
install)
	mkdir -p .pixi/envs/default/bin
	echo python > .pixi/envs/default/bin/python
	echo "installed $*"
	;;
shell-hook)
	cat <<JSON
{"environment_variables":{
"CONDA_PREFIX":"$PWD/.pixi/envs/default",
"PATH":"$PWD/.pixi/envs/default/bin:$PATH"}}
JSON
	;;
esac
`

// fakeMise installs deno under MISE_DATA_DIR, logging its arguments, and
// prints the `mise env --json` output of deno.
const fakeMise = `#!/bin/sh
case "$1" in
install)
	mkdir -p "$MISE_DATA_DIR/installs/deno/2/bin"
	printf '#!/bin/sh\necho deno ran\n' > "$MISE_DATA_DIR/installs/deno/2/bin/deno"
	chmod +x "$MISE_DATA_DIR/installs/deno/2/bin/deno"
	echo "mise $* yes=$MISE_YES cache=$MISE_CACHE_DIR"
	;;
env)
	cat <<JSON
{"PATH":"$MISE_DATA_DIR/installs/deno/2/bin:$PATH","DENO_NO_UPDATE_CHECK":"1"}
JSON
	;;
esac
`

// fakeToolsDir holds the fake tools the tests run: pixi and mise. They are
// written once in TestMain, before any test starts, and linked into the
// tests' tool directories. A test that writes a binary and then execs it
// can see ETXTBSY (fork/exec: text file busy) when another parallel test
// forks while the file is still open for writing, as the child inherits
// the write descriptor until it execs; a file written once up front has no
// write descriptor left to inherit.
var fakeToolsDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "rc-builder-fake-tools-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "create fake tools dir:", err)

		os.Exit(1)
	}

	fakeToolsDir = dir

	for name, body := range map[string]string{
		"pixi": fakePixi,
		"mise": fakeMise,
	} {
		err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755)
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "write fake tool "+name+":", err)
			_ = os.RemoveAll(dir)

			os.Exit(1)
		}
	}

	code := m.Run()
	_ = os.RemoveAll(dir)

	os.Exit(code)
}
