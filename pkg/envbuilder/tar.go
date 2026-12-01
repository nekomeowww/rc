package envbuilder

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
	"time"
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

		if err := extractTarEntry(tr, hdr, absDest, targetPath); err != nil {
			return err
		}
	}

	return nil
}

func extractTarEntry(tr *tar.Reader, hdr *tar.Header, absDest, targetPath string) error {
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := os.MkdirAll(targetPath, 0o755); err != nil {
			return fmt.Errorf("create dir %q: %w", hdr.Name, err)
		}
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return fmt.Errorf("create parent dir for %q: %w", hdr.Name, err)
		}
		mode := normalizedFileMode(fs.FileMode(hdr.Mode), false)
		f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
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
		if err := validateSymlinkTarget(absDest, targetPath, hdr.Linkname); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return fmt.Errorf("create parent dir for symlink %q: %w", hdr.Name, err)
		}
		_ = os.Remove(targetPath)
		if err := os.Symlink(hdr.Linkname, targetPath); err != nil {
			return fmt.Errorf("create symlink %q -> %q: %w", hdr.Name, hdr.Linkname, err)
		}
	case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
		// Metadata headers handled transparently by archive/tar.
	default:
		return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
	}
	return nil
}

// NormalizeTar reads a POSIX tar stream (or gzip-compressed tar stream) from r
// and writes a normalized uncompressed POSIX tar stream to w with:
//   - ownership set to 0:0 (root:root)
//   - directory permissions set to 0755
//   - file permissions set to 0755 if any execute bit is set, otherwise 0644
//   - deterministic zeroed access/change timestamps
//
// This guarantees read-only Kubernetes ImageVolume layers are readable and
// executable by non-root runtime users (uid=1000) without fsGroup chown.
func NormalizeTar(r io.Reader, w io.Writer) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("read input tar: %w", err)
	}
	tr, closer, _, err := SniffAndOpenTar(raw)
	if err != nil {
		return err
	}
	if closer != nil {
		defer func() { _ = closer.Close() }()
	}

	tw := tar.NewWriter(w)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = tw.Close()
			return fmt.Errorf("read tar header: %w", err)
		}

		outHdr := *hdr
		outHdr.Uid = 0
		outHdr.Gid = 0
		outHdr.Uname = "root"
		outHdr.Gname = "root"
		outHdr.AccessTime = time.Time{}
		outHdr.ChangeTime = time.Time{}

		switch hdr.Typeflag {
		case tar.TypeDir:
			outHdr.Mode = 0o755
		case tar.TypeReg:
			outHdr.Mode = int64(normalizedFileMode(fs.FileMode(hdr.Mode), false))
		case tar.TypeSymlink, tar.TypeLink:
			outHdr.Mode = 0o777
		default:
			// Skip non-regular special entries (devices, FIFOs) in setup bundles.
			continue
		}

		if err := tw.WriteHeader(&outHdr); err != nil {
			_ = tw.Close()
			return fmt.Errorf("write normalized tar header %q: %w", hdr.Name, err)
		}
		if hdr.Typeflag == tar.TypeReg && hdr.Size > 0 {
			if _, err := io.Copy(tw, tr); err != nil {
				_ = tw.Close()
				return fmt.Errorf("copy tar entry %q: %w", hdr.Name, err)
			}
		}
	}

	if err := tw.Close(); err != nil {
		return fmt.Errorf("close normalized tar writer: %w", err)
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
