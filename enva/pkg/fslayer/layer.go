package fslayer

import (
	"archive/tar"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"
)

// whiteoutPrefix marks a deleted path in an OCI layer.
// See https://github.com/opencontainers/image-spec/blob/v1.1.1/layer.md#whiteouts
const whiteoutPrefix = ".wh."

// Stats summarizes a written layer.
type Stats struct {
	// Entries counts added or modified paths written to the layer.
	Entries int
	// Whiteouts counts deleted paths.
	Whiteouts int
	// ContentBytes is the size of regular file content written.
	ContentBytes int64
}

// inodeKey identifies a file across its hardlinks.
type inodeKey struct {
	dev uint64
	ino uint64
}

// WriteLayer writes changes as an uncompressed OCI layer tar, reading added
// and modified paths from the tree after was recorded from.
//
// Entries are written in path order. Paths that share an inode within the
// layer are written as hardlinks to the first one.
//
// NOTICE: this writer is not delegated to a library because the ones
// available lose what a captured layer has to keep. moby/go-archive v0.3.3
// ExportChanges drops per-file errors, truncates mtimes to seconds, and keeps
// only the security.capability xattr; containerd v2.4.3 archive.ChangeWriter
// also truncates mtimes and keeps only security.capability. umoci and
// go-mtree were rejected in
// `docs/ai/references/envspec/2026-12-02-in-sandbox-setup-capture-design.md`.
// Revisit when: a maintained writer keeps nanosecond mtimes and all xattrs,
// and reports per-file errors.
func WriteLayer(w io.Writer, after *Snapshot, changes []Change) (Stats, error) {
	sorted := slices.Clone(changes)
	slices.SortFunc(sorted, compareChanges)

	var stats Stats

	tw := tar.NewWriter(w)
	links := make(map[inodeKey]string)

	for _, c := range sorted {
		if c.Kind == Deleted {
			err := writeWhiteout(tw, c.Path)
			if err != nil {
				return stats, err
			}

			stats.Whiteouts++

			continue
		}

		n, err := writeEntry(tw, after.root, c.Path, links)
		if err != nil {
			return stats, err
		}

		stats.Entries++
		stats.ContentBytes += n
	}

	err := tw.Close()
	if err != nil {
		return stats, fmt.Errorf("close layer: %w", err)
	}

	return stats, nil
}

func writeWhiteout(tw *tar.Writer, rel string) error {
	err := tw.WriteHeader(&tar.Header{
		Name:     path.Join(path.Dir(rel), whiteoutPrefix+path.Base(rel)),
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		ModTime:  time.Unix(0, 0),
		Format:   tar.FormatPAX,
	})
	if err != nil {
		return fmt.Errorf("write whiteout for %s: %w", rel, err)
	}

	return nil
}

// writeEntry writes one path and returns the bytes of file content written.
func writeEntry(tw *tar.Writer, root, rel string, links map[inodeKey]string) (int64, error) {
	val := filepath.Join(root, filepath.FromSlash(rel))

	info, err := os.Lstat(val)
	if err != nil {
		return 0, fmt.Errorf("stat %s: %w", rel, err)
	}

	state := statOf(info)

	// NOTICE: PAX keeps ModTime below the second, which archive/tar rounds
	// away in other formats (`go doc archive/tar.Header`), so a layer keeps
	// the mtimes Diff compared in nanoseconds; it also carries the
	// SCHILY.xattr records below.
	hdr := &tar.Header{
		Name:    rel,
		Mode:    tarMode(info.Mode()),
		Uid:     int(state.uid),
		Gid:     int(state.gid),
		ModTime: info.ModTime(),
		Format:  tar.FormatPAX,
	}

	xattrs, err := readXattrs(val)
	if err != nil {
		return 0, fmt.Errorf("read xattrs of %s: %w", rel, err)
	} else if len(xattrs) > 0 {
		hdr.PAXRecords = make(map[string]string, len(xattrs))
		for name, value := range xattrs {
			hdr.PAXRecords["SCHILY.xattr."+name] = value
		}
	}

	mode := info.Mode()

	switch {
	case mode.IsDir():
		hdr.Typeflag = tar.TypeDir
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(val)
		if err != nil {
			return 0, fmt.Errorf("read symlink %s: %w", rel, err)
		}

		hdr.Typeflag = tar.TypeSymlink
		hdr.Linkname = target
	case mode&fs.ModeNamedPipe != 0:
		hdr.Typeflag = tar.TypeFifo
	case mode&fs.ModeDevice != 0:
		hdr.Typeflag = tar.TypeBlock
		if mode&fs.ModeCharDevice != 0 {
			hdr.Typeflag = tar.TypeChar
		}

		hdr.Devmajor, hdr.Devminor = state.devMajor, state.devMinor
	case mode.IsRegular():
		key := inodeKey{
			dev: state.dev,
			ino: state.ino,
		}
		if first, ok := links[key]; ok && state.nlink > 1 {
			hdr.Typeflag = tar.TypeLink
			hdr.Linkname = first

			break
		}

		if state.nlink > 1 {
			links[key] = rel
		}

		hdr.Typeflag = tar.TypeReg
		hdr.Size = info.Size()
	default:
		return 0, fmt.Errorf("unsupported file type %s at %s", mode.Type(), rel)
	}

	err = tw.WriteHeader(hdr)
	if err != nil {
		return 0, fmt.Errorf("write header for %s: %w", rel, err)
	}

	if hdr.Typeflag != tar.TypeReg {
		return 0, nil
	}

	return copyFile(tw, val, rel, hdr.Size)
}

func copyFile(tw *tar.Writer, p, rel string, size int64) (int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", rel, err)
	}

	defer func() {
		_ = f.Close()
	}()

	n, err := io.CopyN(tw, f, size)
	if err != nil {
		return n, fmt.Errorf("copy %s (%d of %d bytes, changed while capturing?): %w", rel, n, size, err)
	}

	return n, nil
}

// tarMode converts a Go file mode to the permission and special bits of a
// tar header.
func tarMode(m fs.FileMode) int64 {
	mode := int64(m.Perm())
	if m&fs.ModeSetuid != 0 {
		mode |= 0o4000
	}

	if m&fs.ModeSetgid != 0 {
		mode |= 0o2000
	}

	if m&fs.ModeSticky != 0 {
		mode |= 0o1000
	}

	return mode
}
