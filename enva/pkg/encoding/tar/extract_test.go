package tar

import (
	archivetar "archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtract(t *testing.T) {
	t.Parallel()

	t.Run("extracts a valid archive", func(t *testing.T) {
		t.Parallel()

		raw := buildArchive(t, false,
			regularFile(testInstallScript, "#!/bin/sh\necho ok\n", 0o755),
			regularFile(testMetadataFile, testMetadata, 0o644),
		)

		dest := t.TempDir()
		require.NoError(t, Extract(bytes.NewReader(raw), dest))

		content, err := os.ReadFile(filepath.Join(dest, testMetadataFile))
		require.NoError(t, err)
		assert.JSONEq(t, testMetadata, string(content))

		info, err := os.Stat(filepath.Join(dest, testInstallScript))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	})

	t.Run("drops special mode bits", func(t *testing.T) {
		t.Parallel()

		raw := buildArchive(t, false, regularFile("suid", "x", 0o4777))

		dest := t.TempDir()
		require.NoError(t, Extract(bytes.NewReader(raw), dest))

		info, err := os.Stat(filepath.Join(dest, "suid"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode())
	})

	t.Run("rejects path traversal", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{
			"../escape.txt",
			`..\..\escape.txt`,
			"C:escape.txt",
			"C:/escape.txt",
			"/etc/passwd",
		} {
			raw := buildArchive(t, false, regularFile(name, "nope", 0o644))
			err := Extract(bytes.NewReader(raw), t.TempDir())
			require.Error(t, err, "entry %q", name)
		}
	})

	t.Run("rejects an absolute symlink target", func(t *testing.T) {
		t.Parallel()

		for _, target := range []string{
			"/etc/passwd",
			`C:\Windows\win.ini`,
			"C:/Windows/win.ini",
			"C:win.ini",
			`..\..\escape`,
		} {
			raw := buildArchive(t, false, symlink("passwd", target))
			err := Extract(bytes.NewReader(raw), t.TempDir())
			require.Error(t, err, "symlink target %q", target)
		}
	})

	t.Run("rejects an unsupported entry type", func(t *testing.T) {
		t.Parallel()

		raw := buildArchive(t, false, testEntry{
			header: archivetar.Header{
				Name:     "fifo",
				Typeflag: archivetar.TypeFifo,
			},
		})

		err := Extract(bytes.NewReader(raw), t.TempDir())
		require.ErrorContains(t, err, "unsupported tar entry type")
	})

	// ROOT CAUSE:
	//
	// Extraction checked symlinks one at a time, so a chain such as w -> .
	// followed by w/l -> ../x passed and a later w/l/file landed outside
	// the destination directory.
	//
	// Extraction now writes through os.Root, which refuses any path that
	// resolves outside the destination.
	t.Run("rejects symlink chains that escape", func(t *testing.T) {
		t.Parallel()

		// Each symlink looks safe on its own: w points at the destination,
		// and w/l at ../x, which is outside once w is resolved.
		raw := buildArchive(t, false,
			symlink("w", "."),
			symlink("w/l", "../x"),
			regularFile("w/l/pwned", "x", 0o644),
		)

		parent := t.TempDir()
		dest := filepath.Join(parent, "dest")
		require.NoError(t, os.MkdirAll(filepath.Join(parent, "x"), 0o755))

		require.Error(t, Extract(bytes.NewReader(raw), dest))
		assert.NoFileExists(t, filepath.Join(parent, "x", "pwned"))
	})
}
