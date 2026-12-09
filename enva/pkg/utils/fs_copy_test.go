package utils

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyFile(t *testing.T) {
	t.Parallel()

	t.Run("copies the content with the mode", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		src := filepath.Join(dir, "src")
		dst := filepath.Join(dir, "dst")

		require.NoError(t, os.WriteFile(src, []byte("#!/bin/sh\n"), 0o600))

		require.NoError(t, CopyFile(dst, src, 0o755))

		data, err := os.ReadFile(dst)
		require.NoError(t, err)
		assert.Equal(t, "#!/bin/sh\n", string(data))

		info, err := os.Stat(dst)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	})

	t.Run("fails when the source is missing", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()

		require.ErrorIs(t, CopyFile(filepath.Join(dir, "dst"), filepath.Join(dir, "missing"), 0o755), os.ErrNotExist)
	})
}
