// Package tar reads and writes tar archives for enva: extracting an
// untrusted archive, such as a Dev Container Feature layer, without
// letting it write outside its destination, and reading or writing the
// entries of a small archive by name.
package tar

import (
	archivetar "archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
)

// gzipMagic are the first bytes of a gzip stream.
// Reference: https://www.rfc-editor.org/rfc/rfc1952#section-2.3.1
var gzipMagic = []byte{
	0x1f,
	0x8b,
}

// newReader returns a tar reader over br, decompressing it when it starts
// with the gzip magic bytes, and the closer of the decompressor.
func newReader(br *bufio.Reader) (*archivetar.Reader, io.Closer, error) {
	magic, err := br.Peek(len(gzipMagic))
	if len(magic) == 0 {
		if errors.Is(err, io.EOF) {
			return nil, nil, errors.New("tar archive is empty")
		}

		return nil, nil, fmt.Errorf("read tar archive: %w", err)
	}

	if !bytes.Equal(magic, gzipMagic) {
		return archivetar.NewReader(br), io.NopCloser(nil), nil
	}

	gzr, err := gzip.NewReader(br)
	if err != nil {
		return nil, nil, fmt.Errorf("open gzip tar reader: %w", err)
	}

	return archivetar.NewReader(gzr), gzr, nil
}

// ReadEntries reads the tar or gzipped tar archive r and returns every
// entry by name, with the content of a regular file or "" for any other
// entry. It holds the whole content in memory, so it suits small archives,
// such as the layers tests build.
func ReadEntries(r io.Reader) (map[string]string, error) {
	tarReader, closer, err := newReader(bufio.NewReader(r))
	if err != nil {
		return nil, err
	}

	defer func() {
		_ = closer.Close()
	}()

	entries := make(map[string]string)

	for {
		hdr, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			return entries, nil
		}

		if err != nil {
			return nil, fmt.Errorf("read tar header: %w", err)
		}

		body, err := io.ReadAll(tarReader)
		if err != nil {
			return nil, fmt.Errorf("read tar entry %q: %w", hdr.Name, err)
		}

		entries[hdr.Name] = string(body)
	}
}

// WriteFiles writes files, by path, to w as an uncompressed tar archive of
// regular files with mode 0644, in path order so equal input gives equal
// bytes. It closes the archive, not w.
func WriteFiles(w io.Writer, files map[string]string) error {
	tw := archivetar.NewWriter(w)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		err := tw.WriteHeader(&archivetar.Header{
			Name:     name,
			Typeflag: archivetar.TypeReg,
			Mode:     0o644,
			Size:     int64(len(files[name])),
		})
		if err != nil {
			return fmt.Errorf("write tar header %q: %w", name, err)
		}

		_, err = io.WriteString(tw, files[name])
		if err != nil {
			return fmt.Errorf("write tar entry %q: %w", name, err)
		}
	}

	wrapErr := tw.Close()
	if wrapErr != nil {
		return fmt.Errorf("close: %w", wrapErr)
	}

	return nil
}
