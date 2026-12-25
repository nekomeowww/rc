// Package fslayer records a root filesystem before and after a setup runs and
// writes what changed as one OCI image layer.
//
// It lets a setup run in place, as root inside its sandbox, and still produce
// an image layer, without a build daemon or access to the container runtime.
package fslayer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/exp/collection/set"
)

// Options selects the tree to record.
type Options struct {
	// Root is the directory to record, usually "/".
	Root string
	// Skip lists paths, relative to Root or absolute within it, that are not
	// recorded together with everything below them, such as mount points.
	Skip []string
}

// entry is the recorded state of one path.
type entry struct {
	mode     fs.FileMode
	size     int64
	uid      uint32
	gid      uint32
	mtimeNs  int64
	ctimeNs  int64
	linkname string
}

// Snapshot is the recorded state of a tree.
type Snapshot struct {
	root    string
	entries map[string]entry
}

// Len returns the number of recorded paths.
func (s *Snapshot) Len() int {
	return len(s.entries)
}

// Empty returns the snapshot of an empty tree at root, to capture everything
// under root when diffed against a recording of it.
func Empty(root string) *Snapshot {
	return &Snapshot{
		root:    filepath.Clean(root),
		entries: make(map[string]entry),
	}
}

// Take records the tree under opts.Root without following symlinks.
func Take(opts Options) (*Snapshot, error) {
	root := filepath.Clean(opts.Root)

	skip := make(set.Set[string], len(opts.Skip))

	for _, p := range opts.Skip {
		if rel := relPath(p); rel != "" {
			skip.Insert(rel)
		}
	}

	snap := &Snapshot{
		root:    root,
		entries: make(map[string]entry),
	}

	err := filepath.WalkDir(root, func(curPath string, dirEntry fs.DirEntry, err error) error {
		if err != nil {
			// Temporary files may vanish while the tree is walked.
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			return err
		}

		if curPath == root {
			return nil
		}

		rel, err := filepath.Rel(root, curPath)
		if err != nil {
			return fmt.Errorf("rel: %w", err)
		}

		rel = filepath.ToSlash(rel)
		if skip.Contains(rel) {
			if dirEntry.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}
		// A tar layer cannot hold sockets.
		if dirEntry.Type()&fs.ModeSocket != 0 {
			return nil
		}

		info, err := dirEntry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}

			return fmt.Errorf("info: %w", err)
		}

		e, err := newEntry(curPath, info)
		if err != nil {
			return err
		}

		snap.entries[rel] = e

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("record %s: %w", root, err)
	}

	return snap, nil
}

func newEntry(p string, info fs.FileInfo) (entry, error) {
	st := statOf(info)

	elem := entry{
		mode:    info.Mode(),
		size:    info.Size(),
		uid:     st.uid,
		gid:     st.gid,
		mtimeNs: info.ModTime().UnixNano(),
		ctimeNs: st.ctimeNs,
	}

	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return entry{}, fmt.Errorf("read symlink %s: %w", p, err)
		}

		elem.linkname = target
	}

	if !info.Mode().IsRegular() {
		elem.size = 0
	}

	return elem, nil
}

// relPath turns an absolute or relative path into a clean path relative to
// the recorded root, or "" for the root itself.
func relPath(p string) string {
	return strings.TrimPrefix(path.Clean("/"+filepath.ToSlash(p)), "/")
}

// ChangeKind says how a path changed between two snapshots.
type ChangeKind int

const (
	// Added means the path exists only after the setup.
	Added ChangeKind = iota
	// Modified means the path exists in both snapshots with different state.
	Modified
	// Deleted means the path exists only before the setup.
	Deleted
)

// Change is one changed path, relative to the recorded root.
type Change struct {
	Path string
	Kind ChangeKind
}

// Diff returns the changes from before to after, sorted by path so parents
// come before their children.
//
// A deleted directory is reported once; paths below it, and paths below a
// directory that became another type, are not reported as deleted.
func Diff(before, after *Snapshot) []Change {
	var changes []Change

	for p, a := range after.entries {
		b, ok := before.entries[p]

		switch {
		case !ok:
			changes = append(changes, Change{
				Path: p,
				Kind: Added,
			})
		case a != b:
			changes = append(changes, Change{
				Path: p,
				Kind: Modified,
			})
		}
	}

	deleted := make(set.Set[string])

	for p := range before.entries {
		if _, ok := after.entries[p]; !ok {
			deleted.Insert(p)
		}
	}

	for p := range deleted {
		if coveredByAncestor(p, deleted, after) {
			continue
		}

		changes = append(changes, Change{
			Path: p,
			Kind: Deleted,
		})
	}

	slices.SortFunc(changes, compareChanges)

	return changes
}

func compareChanges(a, b Change) int {
	return strings.Compare(a.Path, b.Path)
}

// coveredByAncestor reports whether removing p is already implied by an
// ancestor that was deleted or replaced by a non-directory.
func coveredByAncestor(p string, deleted set.Set[string], after *Snapshot) bool {
	for anc := path.Dir(p); anc != "." && anc != "/"; anc = path.Dir(anc) {
		if deleted.Contains(anc) {
			return true
		}

		if e, ok := after.entries[anc]; ok && !e.mode.IsDir() {
			return true
		}
	}

	return false
}
