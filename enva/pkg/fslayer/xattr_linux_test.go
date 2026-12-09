//go:build linux

package fslayer

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestLayerXattrs(t *testing.T) {
	t.Parallel()

	t.Run("keeps user xattrs", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		probe := filepath.Join(root, "probe")
		writeFile(t, root, "probe", "x")

		err := unix.Lsetxattr(probe, "user.probe", []byte("1"), 0)
		if errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) {
			t.Skip("filesystem does not support user xattrs")
		}

		entries, _ := capture(t, root, Options{}, func() {
			writeFile(t, root, "opt/tagged", "x")
			require.NoError(t, unix.Lsetxattr(filepath.Join(root, "opt/tagged"), "user.rc", []byte("kept"), 0))
		})

		require.Contains(t, entries, "opt/tagged")
		assert.Equal(t, "kept", entries["opt/tagged"].header.PAXRecords["SCHILY.xattr.user.rc"])
	})
}
