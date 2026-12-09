package activation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestActivation(t *testing.T) {
	t.Parallel()

	t.Run("writes and reads activation.json in an artifact directory", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		a := &Activation{
			Prepend: map[string][]string{
				"PATH": {
					"/opt/rc/envs/abc/venv/bin",
				},
			},
			Env: map[string]string{
				"VIRTUAL_ENV": "/opt/rc/envs/abc/venv",
			},
		}
		require.NoError(t, a.Write(dir))

		data, err := os.ReadFile(filepath.Join(dir, FileName))
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"version": 1,
			"prepend": {"PATH": ["/opt/rc/envs/abc/venv/bin"]},
			"env": {"VIRTUAL_ENV": "/opt/rc/envs/abc/venv"}
		}`, string(data))

		got, err := Read(dir)
		require.NoError(t, err)

		a.Version = CurrentVersion
		assert.Equal(t, a, got)
	})

	t.Run("rejects an activation.json of another version", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, FileName), []byte(`{"version":2}`), 0o644))

		_, err := Read(dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "version 2")
	})

	t.Run("applies variables and prepends list entries", func(t *testing.T) {
		t.Parallel()

		sep := string(os.PathListSeparator)
		a := &Activation{
			Prepend: map[string][]string{
				"PATH": {
					"/a/bin",
					"/b/bin",
				},
				"MISE_SHARED_INSTALL_DIRS": {
					"/opt/rc/tools/k/installs",
				},
			},
			Env: map[string]string{
				"RUSTUP_HOME": "/opt/rc/tools/k/rustup",
			},
		}

		env := a.Apply([]string{
			"HOME=/home/user",
			"PATH=/usr/bin",
			"RUSTUP_HOME=/home/user/.rustup",
		})

		assert.ElementsMatch(t, []string{
			"HOME=/home/user",
			"PATH=" + strings.Join([]string{"/a/bin", "/b/bin", "/usr/bin"}, sep),
			"RUSTUP_HOME=/opt/rc/tools/k/rustup",
			"MISE_SHARED_INSTALL_DIRS=/opt/rc/tools/k/installs",
		}, env)
	})
}
