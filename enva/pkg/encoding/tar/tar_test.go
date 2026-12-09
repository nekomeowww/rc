package tar

import (
	archivetar "archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testMetadataFile  = "devcontainer-feature.json"
	testMetadata      = `{"id":"go"}`
	testInstallScript = "install.sh"
)

// testEntry is one entry of an archive built by buildArchive.
type testEntry struct {
	header archivetar.Header
	body   string
}

func regularFile(name, body string, mode int64) testEntry {
	return testEntry{
		header: archivetar.Header{
			Name:     name,
			Typeflag: archivetar.TypeReg,
			Mode:     mode,
		},
		body: body,
	}
}

func symlink(name, target string) testEntry {
	return testEntry{
		header: archivetar.Header{
			Name:     name,
			Typeflag: archivetar.TypeSymlink,
			Linkname: target,
		},
	}
}

// buildArchive returns a tar archive of entries, gzipped when compress is
// set.
func buildArchive(t *testing.T, compress bool, entries ...testEntry) []byte {
	t.Helper()

	var (
		buf bytes.Buffer
		gzw *gzip.Writer
	)

	tw := archivetar.NewWriter(&buf)
	if compress {
		gzw = gzip.NewWriter(&buf)
		tw = archivetar.NewWriter(gzw)
	}

	for _, e := range entries {
		hdr := e.header
		hdr.Size = int64(len(e.body))
		require.NoError(t, tw.WriteHeader(&hdr))
		_, err := tw.Write([]byte(e.body))
		require.NoError(t, err)
	}

	require.NoError(t, tw.Close())

	if gzw != nil {
		require.NoError(t, gzw.Close())
	}

	return buf.Bytes()
}

func TestNewReader(t *testing.T) {
	t.Parallel()

	t.Run("reads an uncompressed POSIX tar", func(t *testing.T) {
		t.Parallel()

		raw := buildArchive(t, false, regularFile(testMetadataFile, testMetadata, 0o644))
		tr, closer, err := newReader(bufio.NewReader(bytes.NewReader(raw)))
		require.NoError(t, err)
		assert.NotNil(t, closer)

		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, testMetadataFile, hdr.Name)
	})

	t.Run("decompresses a gzipped tar", func(t *testing.T) {
		t.Parallel()

		raw := buildArchive(t, true, regularFile(testMetadataFile, testMetadata, 0o644))
		tr, closer, err := newReader(bufio.NewReader(bytes.NewReader(raw)))
		require.NoError(t, err)

		_, isGzip := closer.(*gzip.Reader)
		assert.True(t, isGzip)

		defer func() {
			_ = closer.Close()
		}()

		hdr, err := tr.Next()
		require.NoError(t, err)
		assert.Equal(t, testMetadataFile, hdr.Name)
	})

	t.Run("rejects empty input", func(t *testing.T) {
		t.Parallel()

		_, _, err := newReader(bufio.NewReader(bytes.NewReader(nil)))
		require.ErrorContains(t, err, "empty")
	})
}

func TestReadEntries(t *testing.T) {
	t.Parallel()

	t.Run("reads every entry by name", func(t *testing.T) {
		t.Parallel()

		raw := buildArchive(t, true,
			regularFile(testMetadataFile, testMetadata, 0o644),
			symlink("latest", "."),
		)

		entries, err := ReadEntries(bytes.NewReader(raw))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			testMetadataFile: testMetadata,
			"latest":         "",
		}, entries)
	})
}

func TestWriteFiles(t *testing.T) {
	t.Parallel()

	t.Run("writes regular files in path order", func(t *testing.T) {
		t.Parallel()

		files := map[string]string{
			"usr/bin/jq":  "jq-binary",
			"etc/jq.conf": "",
		}

		var buf bytes.Buffer
		require.NoError(t, WriteFiles(&buf, files))

		tr := archivetar.NewReader(bytes.NewReader(buf.Bytes()))

		var names []string

		for {
			hdr, err := tr.Next()
			if err != nil {
				break
			}

			assert.Equal(t, byte(archivetar.TypeReg), hdr.Typeflag)
			assert.Equal(t, int64(0o644), hdr.Mode)
			names = append(names, hdr.Name)
		}

		assert.Equal(t, []string{
			"etc/jq.conf",
			"usr/bin/jq",
		}, names)

		entries, err := ReadEntries(bytes.NewReader(buf.Bytes()))
		require.NoError(t, err)
		assert.Equal(t, files, entries)
	})
}
