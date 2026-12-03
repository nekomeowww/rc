package feature

import (
	"archive/tar"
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

const (
	gzipMagicByte0 = 0x1f
	gzipMagicByte1 = 0x8b
)

// SniffAndOpenTar inspects the leading magic bytes of data to detect whether
// it is gzip-compressed or an uncompressed POSIX tar archive (common for Dev
// Container Feature OCI blobs whose title annotation ends in ".tgz" despite
// being plain tar). Callers must close the returned io.Closer when non-nil.
func SniffAndOpenTar(data []byte) (*tar.Reader, io.Closer, bool, error) {
	if len(data) == 0 {
		return nil, nil, false, errors.New("tar archive is empty")
	}

	if len(data) >= 2 && data[0] == gzipMagicByte0 && data[1] == gzipMagicByte1 {
		gzr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, nil, true, fmt.Errorf("open gzip tar reader: %w", err)
		}
		return tar.NewReader(gzr), gzr, true, nil
	}

	return tar.NewReader(bytes.NewReader(data)), nil, false, nil
}

// ExtractTar safely extracts a tar or gzipped tar archive into destDir,
// guarding against path traversal and escaping symlinks.
func ExtractTar(data []byte, destDir string) error {
	tr, closer, _, err := SniffAndOpenTar(data)
	if err != nil {
		return err
	}
	if closer != nil {
		defer func() { _ = closer.Close() }()
	}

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

		targetPath, err := safeJoinTarPath(absDest, hdr.Name)
		if err != nil {
			return err
		}
		if targetPath == absDest {
			continue
		}
		rel, err := filepath.Rel(absDest, targetPath)
		if err != nil {
			return fmt.Errorf("tar entry %q: %w", hdr.Name, err)
		}

		if err := extractTarEntry(tr, hdr, root, absDest, rel); err != nil {
			return err
		}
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

func safeJoinTarPath(absDest, entryName string) (string, error) {
	if strings.ContainsRune(entryName, '\x00') {
		return "", fmt.Errorf("tar entry %q contains null byte", entryName)
	}
	cleaned := filepath.Clean(entryName)
	if cleaned == "." || cleaned == "" {
		return absDest, nil
	}
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("tar entry %q escapes destination directory", entryName)
	}
	joined := filepath.Join(absDest, cleaned)
	rel, err := filepath.Rel(absDest, joined)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("tar entry %q escapes destination directory", entryName)
	}
	return joined, nil
}

func validateSymlinkTarget(absDest, linkPath, linkTarget string) error {
	if filepath.IsAbs(linkTarget) {
		return fmt.Errorf("tar symlink %q uses absolute target %q", linkPath, linkTarget)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), linkTarget))
	rel, err := filepath.Rel(absDest, resolved)
	if err != nil || strings.HasPrefix(rel, "..") {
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
