package fslayer

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// layerEntry is a decoded tar entry of a written layer.
type layerEntry struct {
	header *tar.Header
	body   string
}

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()

	p := filepath.Join(root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
}

// capture snapshots root, runs change, snapshots again, and returns the
// decoded layer keyed by entry name.
func capture(t *testing.T, root string, opts Options, change func()) (map[string]layerEntry, []string) {
	t.Helper()

	opts.Root = root
	before, err := Take(opts)
	require.NoError(t, err)

	change()

	after, err := Take(opts)
	require.NoError(t, err)

	var buf bytes.Buffer
	_, err = WriteLayer(&buf, after, Diff(before, after))
	require.NoError(t, err)

	entries := map[string]layerEntry{}
	var order []string
	tr := tar.NewReader(&buf)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		entries[hdr.Name] = layerEntry{
			header: hdr,
			body:   string(body),
		}
		order = append(order, hdr.Name)
	}

	return entries, order
}

func TestLayer(t *testing.T) {
	t.Parallel()

	t.Run("holds added files with their content", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "usr/bin/base", "base")

		entries, _ := capture(t, root, Options{}, func() {
			writeFile(t, root, "usr/bin/jq", "jq-binary")
		})

		require.Contains(t, entries, "usr/bin/jq")
		assert.Equal(t, "jq-binary", entries["usr/bin/jq"].body)
		assert.Equal(t, byte(tar.TypeReg), entries["usr/bin/jq"].header.Typeflag)
		assert.NotContains(t, entries, "usr/bin/base")
	})

	t.Run("holds a file rewritten with the same size and mtime", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "etc/config", "aaaa")
		p := filepath.Join(root, "etc/config")
		info, err := os.Stat(p)
		require.NoError(t, err)

		entries, _ := capture(t, root, Options{}, func() {
			// Give the clock a tick so ctime moves even on coarse filesystems.
			time.Sleep(20 * time.Millisecond)
			require.NoError(t, os.WriteFile(p, []byte("bbbb"), 0o644))
			require.NoError(t, os.Chtimes(p, info.ModTime(), info.ModTime()))
		})

		require.Contains(t, entries, "etc/config")
		assert.Equal(t, "bbbb", entries["etc/config"].body)
	})

	t.Run("whites out a deleted file", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "etc/legal", "legal")

		entries, _ := capture(t, root, Options{}, func() {
			require.NoError(t, os.Remove(filepath.Join(root, "etc/legal")))
		})

		require.Contains(t, entries, "etc/.wh.legal")
		assert.Equal(t, byte(tar.TypeReg), entries["etc/.wh.legal"].header.Typeflag)
		assert.Zero(t, entries["etc/.wh.legal"].header.Size)
	})

	t.Run("whites out a deleted directory once", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "usr/share/doc/bash/copyright", "c")
		writeFile(t, root, "usr/share/doc/bash/changelog", "c")

		entries, _ := capture(t, root, Options{}, func() {
			require.NoError(t, os.RemoveAll(filepath.Join(root, "usr/share/doc/bash")))
		})

		assert.Contains(t, entries, "usr/share/doc/.wh.bash")
		for name := range entries {
			assert.False(t, strings.HasPrefix(name, "usr/share/doc/bash/"), name)
			assert.NotContains(t, name, ".wh.copyright")
			assert.NotContains(t, name, ".wh.changelog")
		}
	})

	t.Run("skips listed paths", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "proc/1/status", "x")
		writeFile(t, root, "rc/bin/rc-kube", "x")

		entries, _ := capture(t, root, Options{Skip: []string{"/proc", "rc"}}, func() {
			writeFile(t, root, "proc/2/status", "y")
			require.NoError(t, os.Remove(filepath.Join(root, "rc/bin/rc-kube")))
			writeFile(t, root, "opt/tool", "tool")
		})

		assert.Contains(t, entries, "opt/tool")
		for name := range entries {
			assert.False(t, strings.HasPrefix(name, "proc"), name)
			assert.False(t, strings.HasPrefix(name, "rc"), name)
		}
	})

	t.Run("keeps a symlink without following it", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		outside := t.TempDir()
		writeFile(t, outside, "secret", "do-not-copy")

		entries, _ := capture(t, root, Options{}, func() {
			require.NoError(t, os.MkdirAll(filepath.Join(root, "usr/local/bin"), 0o755))
			require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "usr/local/bin/link")))
		})

		require.Contains(t, entries, "usr/local/bin/link")
		link := entries["usr/local/bin/link"]
		assert.Equal(t, byte(tar.TypeSymlink), link.header.Typeflag)
		assert.Equal(t, filepath.Join(outside, "secret"), link.header.Linkname)
		assert.Empty(t, link.body)
	})

	t.Run("writes a shared inode as a hardlink", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "opt"), 0o755))

		entries, _ := capture(t, root, Options{}, func() {
			writeFile(t, root, "opt/a", "shared")
			require.NoError(t, os.Link(filepath.Join(root, "opt/a"), filepath.Join(root, "opt/b")))
		})

		require.Contains(t, entries, "opt/a")
		require.Contains(t, entries, "opt/b")
		assert.Equal(t, byte(tar.TypeReg), entries["opt/a"].header.Typeflag)
		assert.Equal(t, "shared", entries["opt/a"].body)
		assert.Equal(t, byte(tar.TypeLink), entries["opt/b"].header.Typeflag)
		assert.Equal(t, "opt/a", entries["opt/b"].header.Linkname)
	})

	t.Run("replaces a directory with a file without whiteouts below it", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "opt/thing/inner", "x")

		entries, _ := capture(t, root, Options{}, func() {
			require.NoError(t, os.RemoveAll(filepath.Join(root, "opt/thing")))
			writeFile(t, root, "opt/thing", "now a file")
		})

		require.Contains(t, entries, "opt/thing")
		assert.Equal(t, byte(tar.TypeReg), entries["opt/thing"].header.Typeflag)
		assert.NotContains(t, entries, "opt/thing/.wh.inner")
	})

	t.Run("orders parents before children", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()

		_, order := capture(t, root, Options{}, func() {
			writeFile(t, root, "usr-x/file", "x")
			writeFile(t, root, "usr/bin/tool", "x")
			writeFile(t, root, "usr/lib/lib.so", "x")
		})

		pos := map[string]int{}
		for i, name := range order {
			pos[name] = i
		}
		for _, name := range order {
			if parent := filepath.Dir(name); parent != "." {
				if p, ok := pos[parent]; ok {
					assert.Less(t, p, pos[name], "%s before %s", parent, name)
				}
			}
		}
	})

	t.Run("is deterministic", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		opts := Options{Root: root}
		before, err := Take(opts)
		require.NoError(t, err)
		writeFile(t, root, "b/file", "b")
		writeFile(t, root, "a/file", "a")
		after, err := Take(opts)
		require.NoError(t, err)

		changes := Diff(before, after)
		var first, second bytes.Buffer
		_, err = WriteLayer(&first, after, changes)
		require.NoError(t, err)
		_, err = WriteLayer(&second, after, changes)
		require.NoError(t, err)

		assert.Equal(t, first.Bytes(), second.Bytes())
	})

	t.Run("counts changes in its stats", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, root, "etc/old", "old")
		opts := Options{Root: root}
		before, err := Take(opts)
		require.NoError(t, err)
		writeFile(t, root, "etc/new", "new!")
		require.NoError(t, os.Remove(filepath.Join(root, "etc/old")))
		after, err := Take(opts)
		require.NoError(t, err)

		stats, err := WriteLayer(io.Discard, after, Diff(before, after))
		require.NoError(t, err)

		assert.Equal(t, 1, stats.Whiteouts)
		// etc/new and etc, whose mtime changed.
		assert.Equal(t, 2, stats.Entries)
		assert.Equal(t, int64(4), stats.ContentBytes)
	})
}

func TestMountPoints(t *testing.T) {
	t.Parallel()

	t.Run("parses mountinfo", func(t *testing.T) {
		t.Parallel()

		mountinfo := strings.Join([]string{
			"22 1 0:21 / / rw,relatime - overlay overlay rw",
			"23 22 0:22 / /proc rw,nosuid - proc proc rw",
			"24 22 0:23 / /dev rw - tmpfs tmpfs rw",
			"25 22 8:1 /pods/x/etc-hosts /etc/hosts rw - ext4 /dev/sda1 rw",
			"26 22 0:24 / /run/rc/build\\040secrets ro - tmpfs tmpfs ro",
		}, "\n")

		points, err := MountPoints(strings.NewReader(mountinfo))
		require.NoError(t, err)

		assert.Equal(t, []string{
			"/dev",
			"/etc/hosts",
			"/proc",
			"/run/rc/build secrets",
		}, points)
	})
}
