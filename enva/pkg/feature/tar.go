package feature

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// gzipMagic are the first bytes of a gzip stream.
// Reference: https://www.rfc-editor.org/rfc/rfc1952#section-2.3.1
var gzipMagic = []byte{
	0x1f,
	0x8b,
}

// openTar returns a tar reader over br, decompressing it when it starts
// with the gzip magic bytes, and the closer of the decompressor.
func openTar(br *bufio.Reader) (*tar.Reader, io.Closer, error) {
	magic, err := br.Peek(len(gzipMagic))
	if len(magic) == 0 {
		if errors.Is(err, io.EOF) {
			return nil, nil, errors.New("tar archive is empty")
		}
		return nil, nil, fmt.Errorf("read tar archive: %w", err)
	}
	if bytes.Equal(magic, gzipMagic) {
		gzr, err := gzip.NewReader(br)
		if err != nil {
			return nil, nil, fmt.Errorf("open gzip tar reader: %w", err)
		}
		return tar.NewReader(gzr), gzr, nil
	}

	return tar.NewReader(br), io.NopCloser(nil), nil
}

// ExtractTar safely extracts a tar or gzipped tar archive read from r into
// destDir, guarding against path traversal and escaping symlinks. It reads
// r to its end, so a reader that verifies its content at the end, such as
// a registry layer checked against its digest, reports a mismatch.
func ExtractTar(r io.Reader, destDir string) error {
	br := bufio.NewReader(r)
	tr, closer, err := openTar(br)
	if err != nil {
		return err
	}
	defer func() { _ = closer.Close() }()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return fmt.Errorf("resolve destination dir: %w", err)
	}
	if err := os.MkdirAll(absDest, 0o755); err != nil {
		return fmt.Errorf("create destination dir: %w", err)
	}
	// Every write goes through os.Root, which refuses to resolve a path
	// outside absDest, so a chain of symlinks that each look safe on their
	// own cannot redirect a later entry out of it.
	root, err := os.OpenRoot(absDest)
	if err != nil {
		return fmt.Errorf("open destination dir: %w", err)
	}
	defer func() { _ = root.Close() }()

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar header: %w", err)
		}

		rel, err := localTarPath(hdr.Name)
		if err != nil {
			return err
		}
		if rel == "." {
			continue
		}

		if err := extractTarEntry(tr, hdr, root, absDest, rel); err != nil {
			return err
		}
	}

	if _, err := io.Copy(io.Discard, br); err != nil {
		return fmt.Errorf("read tar archive: %w", err)
	}

	return nil
}

func extractTarEntry(tr *tar.Reader, hdr *tar.Header, root *os.Root, absDest, rel string) error {
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := root.MkdirAll(rel, 0o755); err != nil {
			return fmt.Errorf("create dir %q: %w", hdr.Name, err)
		}
	case tar.TypeReg:
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return fmt.Errorf("create parent dir for %q: %w", hdr.Name, err)
		}
		mode := normalizedFileMode(fs.FileMode(hdr.Mode), false)
		f, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return fmt.Errorf("create file %q: %w", hdr.Name, err)
		}
		if _, err := io.Copy(f, tr); err != nil {
			_ = f.Close()
			return fmt.Errorf("write file %q: %w", hdr.Name, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("close file %q: %w", hdr.Name, err)
		}
	case tar.TypeSymlink:
		if err := validateSymlinkTarget(absDest, filepath.Join(absDest, rel), hdr.Linkname); err != nil {
			return err
		}
		if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			return fmt.Errorf("create parent dir for symlink %q: %w", hdr.Name, err)
		}
		_ = root.Remove(rel)
		if err := root.Symlink(hdr.Linkname, rel); err != nil {
			return fmt.Errorf("create symlink %q -> %q: %w", hdr.Name, hdr.Linkname, err)
		}
	case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
		// Metadata headers handled transparently by archive/tar.
	default:
		return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
	}
	return nil
}

// localTarPath returns the entry name as a clean path relative to the
// destination, or an error when it would leave it.
func localTarPath(entryName string) (string, error) {
	if strings.ContainsRune(entryName, '\x00') {
		return "", fmt.Errorf("tar entry %q contains null byte", entryName)
	}
	rel := filepath.Clean(filepath.FromSlash(entryName))
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("tar entry %q escapes destination directory", entryName)
	}

	return rel, nil
}

// validateSymlinkTarget rejects a symlink whose target leaves absDest.
// os.Root keeps every write inside absDest but creates a symlink with any
// target, which a later reader of the directory would follow.
func validateSymlinkTarget(absDest, linkPath, linkTarget string) error {
	if filepath.IsAbs(linkTarget) {
		return fmt.Errorf("tar symlink %q uses absolute target %q", linkPath, linkTarget)
	}
	resolved := filepath.Join(filepath.Dir(linkPath), linkTarget)
	rel, err := filepath.Rel(absDest, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("tar symlink %q -> %q escapes destination directory", linkPath, linkTarget)
	}
	return nil
}

func normalizedFileMode(mode fs.FileMode, isDir bool) fs.FileMode {
	if isDir {
		return 0o755
	}
	if mode&0o111 != 0 {
		return 0o755
	}
	return 0o644
}
