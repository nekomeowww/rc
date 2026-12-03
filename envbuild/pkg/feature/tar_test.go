package feature

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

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

func TestSniffAndOpenTar(t *testing.T) {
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
			name: featureMetadataFilename,
			body: `{"id":"go"}`,
			mode: 0o644,
		},
	}

	t.Run("uncompressed POSIX tar", func(t *testing.T) {
		raw := buildTestTar(t, entries, false)
		tr, closer, isGzip, err := SniffAndOpenTar(raw)
		require.NoError(t, err)
		assert.False(t, isGzip)
		assert.Nil(t, closer)

		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, featureMetadataFilename, hdr.Name)
	})

	t.Run("gzip-compressed tar", func(t *testing.T) {
		raw := buildTestTar(t, entries, true)
		tr, closer, isGzip, err := SniffAndOpenTar(raw)
		require.NoError(t, err)
		assert.True(t, isGzip)
		require.NotNil(t, closer)
		defer func() { _ = closer.Close() }()

		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, featureMetadataFilename, hdr.Name)
	})

	t.Run("empty input returns error", func(t *testing.T) {
		_, _, _, err := SniffAndOpenTar(nil)
		require.Error(t, err)
	})
}

func TestExtractTarRejectsTraversal(t *testing.T) {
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

	err := ExtractTar(raw, t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes")
}

func TestExtractTarValidArchive(t *testing.T) {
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
			name: featureMetadataFilename,
			body: `{"id":"go"}`,
			mode: 0o644,
		},
	}, false)

	dest := t.TempDir()
	require.NoError(t, ExtractTar(raw, dest))

	content, err := os.ReadFile(filepath.Join(dest, featureMetadataFilename))
	require.NoError(t, err)
	assert.Equal(t, `{"id":"go"}`, string(content))

	info, err := os.Stat(filepath.Join(dest, testInstallScript))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&0o111)
}

func TestExtractTarRejectsSymlinkChainsThatEscape(t *testing.T) {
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

	require.Error(t, ExtractTar(buf.Bytes(), dest))
	assert.NoFileExists(t, filepath.Join(parent, "x", "pwned"))
}
