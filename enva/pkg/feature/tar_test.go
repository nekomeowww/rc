package feature

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildTestTar(t *testing.T, entries []struct {
	name     string
	body     string
	mode     int64
	typeflag byte
	linkname string
	uid      int
	gid      int
}, compressGzip bool) []byte {
	t.Helper()

	var buf bytes.Buffer
	var tw *tar.Writer
	var gzw *gzip.Writer
	if compressGzip {
		gzw = gzip.NewWriter(&buf)
		tw = tar.NewWriter(gzw)
	} else {
		tw = tar.NewWriter(&buf)
	}

	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     e.mode,
			Size:     int64(len(e.body)),
			Typeflag: tf,
			Linkname: e.linkname,
			Uid:      e.uid,
			Gid:      e.gid,
		}
		if tf != tar.TypeReg {
			hdr.Size = 0
		}
		require.NoError(t, tw.WriteHeader(hdr))
		if tf == tar.TypeReg && len(e.body) > 0 {
			_, err := tw.Write([]byte(e.body))
			require.NoError(t, err)
		}
	}

	require.NoError(t, tw.Close())
	if gzw != nil {
		require.NoError(t, gzw.Close())
	}
	return buf.Bytes()
}

func TestOpenTar(t *testing.T) {
	entries := []struct {
		name     string
		body     string
		mode     int64
		typeflag byte
		linkname string
		uid      int
		gid      int
	}{
		{
			name: devcontainer.FeatureMetadataFile,
			body: `{"id":"go"}`,
			mode: 0o644,
		},
	}

	t.Run("uncompressed POSIX tar", func(t *testing.T) {
		raw := buildTestTar(t, entries, false)
		tr, closer, err := openTar(bufio.NewReader(bytes.NewReader(raw)))
		require.NoError(t, err)
		assert.NotNil(t, closer)

		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, devcontainer.FeatureMetadataFile, hdr.Name)
	})

	t.Run("gzip-compressed tar", func(t *testing.T) {
		raw := buildTestTar(t, entries, true)
		tr, closer, err := openTar(bufio.NewReader(bytes.NewReader(raw)))
		require.NoError(t, err)
		_, isGzip := closer.(*gzip.Reader)
		assert.True(t, isGzip)
		defer func() { _ = closer.Close() }()

		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, devcontainer.FeatureMetadataFile, hdr.Name)
	})

	t.Run("rejects empty input", func(t *testing.T) {
		_, _, err := openTar(bufio.NewReader(bytes.NewReader(nil)))
		require.Error(t, err)
	})
}

func TestExtractTar(t *testing.T) {
	t.Run("extracts a valid archive", func(t *testing.T) {
		raw := buildTestTar(t, []struct {
			name     string
			body     string
			mode     int64
			typeflag byte
			linkname string
			uid      int
			gid      int
		}{
			{
				name: testInstallScript,
				body: "#!/bin/sh\necho ok\n",
				mode: 0o755,
			},
			{
				name: devcontainer.FeatureMetadataFile,
				body: `{"id":"go"}`,
				mode: 0o644,
			},
		}, false)

		dest := t.TempDir()
		require.NoError(t, ExtractTar(bytes.NewReader(raw), dest))

		content, err := os.ReadFile(filepath.Join(dest, devcontainer.FeatureMetadataFile))
		require.NoError(t, err)
		assert.Equal(t, `{"id":"go"}`, string(content))

		info, err := os.Stat(filepath.Join(dest, testInstallScript))
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&0o111)
	})

	t.Run("rejects path traversal", func(t *testing.T) {
		raw := buildTestTar(t, []struct {
			name     string
			body     string
			mode     int64
			typeflag byte
			linkname string
			uid      int
			gid      int
		}{
			{
				name: "../escape.txt",
				body: "nope",
				mode: 0o644,
			},
		}, false)

		err := ExtractTar(bytes.NewReader(raw), t.TempDir())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "escapes")
	})

	// ROOT CAUSE:
	//
	// ExtractTar checked symlinks one at a time, so a chain such as w -> .
	// followed by w/l -> ../x passed and a later w/l/file landed outside
	// the feature directory.
	//
	// Extraction now writes through os.Root, which refuses any path that
	// resolves outside the destination.
	t.Run("rejects symlink chains that escape", func(t *testing.T) {
		t.Parallel()

		// Each symlink looks safe on its own: w points at the destination,
		// and w/l at ../x, which is outside once w is resolved.
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, hdr := range []*tar.Header{
			{
				Name:     "w",
				Typeflag: tar.TypeSymlink,
				Linkname: ".",
			},
			{
				Name:     "w/l",
				Typeflag: tar.TypeSymlink,
				Linkname: "../x",
			},
			{
				Name:     "w/l/pwned",
				Typeflag: tar.TypeReg,
				Mode:     0o644,
				Size:     1,
			},
		} {
			require.NoError(t, tw.WriteHeader(hdr))
			if hdr.Typeflag == tar.TypeReg {
				_, err := tw.Write([]byte("x"))
				require.NoError(t, err)
			}
		}
		require.NoError(t, tw.Close())

		parent := t.TempDir()
		dest := filepath.Join(parent, "dest")
		require.NoError(t, os.MkdirAll(filepath.Join(parent, "x"), 0o755))

		require.Error(t, ExtractTar(bytes.NewReader(buf.Bytes()), dest))
		assert.NoFileExists(t, filepath.Join(parent, "x", "pwned"))
	})
}
