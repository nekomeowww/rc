package tar

import (
	archivetar "archive/tar"
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
)

// Extract safely extracts a tar or gzipped tar archive read from r into
// destDir, guarding against path traversal and escaping symlinks. It
// creates directories, regular files (mode 0755 when any execute bit is
// set, 0644 otherwise), and symlinks whose target stays inside destDir,
// and fails on any other entry type. It reads r to its end, so a reader
// that verifies its content at the end, such as a registry layer checked
// against its digest, reports a mismatch.
func Extract(r io.Reader, destDir string) error {
	bufReader := bufio.NewReader(r)

	tarReader, closer, err := newReader(bufReader)
	if err != nil {
		return err
	}

	defer func() {
		_ = closer.Close()
	}()

	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return fmt.Errorf("resolve destination dir: %w", err)
	}

	err = os.MkdirAll(absDest, 0o755)
	if err != nil {
		return fmt.Errorf("create destination dir: %w", err)
	}
	// Every write goes through os.Root, which refuses to resolve a path
	// outside absDest, so a chain of symlinks that each look safe on their
	// own cannot redirect a later entry out of it.
	root, err := os.OpenRoot(absDest)
	if err != nil {
		return fmt.Errorf("open destination dir: %w", err)
	}

	defer func() {
		_ = root.Close()
	}()

	for {
		hdr, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return fmt.Errorf("read tar header: %w", err)
		}

		rel, err := parseEntryPath(hdr.Name)
		if err != nil {
			return err
		}

		if rel.IsZero() {
			continue
		}

		localRel, err := rel.Localize("")
		if err != nil {
			return fmt.Errorf("tar entry %q: %w", hdr.Name, err)
		}

		err = extractEntry(tarReader, hdr, root, rel, localRel)
		if err != nil {
			return err
		}
	}

	_, err = io.Copy(io.Discard, bufReader)
	if err != nil {
		return fmt.Errorf("read tar archive: %w", err)
	}

	return nil
}

// extractEntry writes the entry hdr, whose content tr holds, at localRel in
// root. rel is its validated slash path inside the archive.
func extractEntry(tr *archivetar.Reader, hdr *archivetar.Header, root *os.Root, rel fspath.Rel, localRel string) error {
	switch hdr.Typeflag {
	case archivetar.TypeDir:
		err := root.MkdirAll(localRel, 0o755)
		if err != nil {
			return fmt.Errorf("create dir %q: %w", hdr.Name, err)
		}
	case archivetar.TypeReg:
		err := root.MkdirAll(filepath.Dir(localRel), 0o755)
		if err != nil {
			return fmt.Errorf("create parent dir for %q: %w", hdr.Name, err)
		}

		f, err := root.OpenFile(localRel, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fileMode(fs.FileMode(hdr.Mode)))
		if err != nil {
			return fmt.Errorf("create file %q: %w", hdr.Name, err)
		}

		_, err = io.Copy(f, tr)
		if err != nil {
			_ = f.Close()
			return fmt.Errorf("write file %q: %w", hdr.Name, err)
		}

		err = f.Close()
		if err != nil {
			return fmt.Errorf("close file %q: %w", hdr.Name, err)
		}
	case archivetar.TypeSymlink:
		err := checkSymlinkTarget(rel, hdr.Linkname)
		if err != nil {
			return err
		}

		err = root.MkdirAll(filepath.Dir(localRel), 0o755)
		if err != nil {
			return fmt.Errorf("create parent dir for symlink %q: %w", hdr.Name, err)
		}

		_ = root.Remove(localRel)

		err = root.Symlink(hdr.Linkname, localRel)
		if err != nil {
			return fmt.Errorf("create symlink %q -> %q: %w", hdr.Name, hdr.Linkname, err)
		}
	case archivetar.TypeXHeader, archivetar.TypeXGlobalHeader, archivetar.TypeGNULongName, archivetar.TypeGNULongLink:
		// Metadata headers handled transparently by archive/tar.
	default:
		return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
	}

	return nil
}

// parseEntryPath returns the entry name as a clean relative slash path inside
// the destination, or an error when it would leave it or carries forbidden
// characters such as backslashes or NUL bytes.
func parseEntryPath(entryName string) (fspath.Rel, error) {
	if entryName == "" {
		return fspath.Rel{}, fmt.Errorf("tar entry %q escapes destination directory", entryName)
	}

	if strings.ContainsAny(entryName, "\x00\\") {
		return fspath.Rel{}, fmt.Errorf("tar entry %q contains forbidden character", entryName)
	}

	rel, err := fspath.NewRel(path.Clean(entryName))
	if err != nil {
		return fspath.Rel{}, fmt.Errorf("tar entry %q escapes destination directory: %w", entryName, err)
	}

	return rel, nil
}

// checkSymlinkTarget rejects a symlink whose target is absolute or leaves the
// archive root. os.Root keeps every write inside destDir but creates a symlink
// with any target, which a later reader of the directory would follow.
func checkSymlinkTarget(linkRel fspath.Rel, linkTarget string) error {
	if linkTarget == "" {
		return fmt.Errorf("tar symlink %q has empty target", linkRel)
	}

	if strings.ContainsAny(linkTarget, "\x00\\") {
		return fmt.Errorf("tar symlink %q -> %q contains forbidden character", linkRel, linkTarget)
	}

	if strings.HasPrefix(linkTarget, "/") || filepath.IsAbs(linkTarget) || hasDriveVolume(linkTarget) {
		return fmt.Errorf("tar symlink %q uses absolute target %q", linkRel, linkTarget)
	}

	resolved := path.Join(linkRel.Dir().String(), linkTarget)

	_, err := fspath.NewRel(resolved)
	if err != nil {
		return fmt.Errorf("tar symlink %q -> %q escapes destination directory: %w", linkRel, linkTarget, err)
	}

	return nil
}

func hasDriveVolume(s string) bool {
	return len(s) >= 2 && s[1] == ':' && ('a' <= s[0] && s[0] <= 'z' || 'A' <= s[0] && s[0] <= 'Z')
}

// fileMode returns 0755 for a mode with any execute bit and 0644
// otherwise, dropping setuid, setgid, sticky, and other bits an archive
// asks for.
func fileMode(mode fs.FileMode) fs.FileMode {
	if mode&0o111 != 0 {
		return 0o755
	}

	return 0o644
}
