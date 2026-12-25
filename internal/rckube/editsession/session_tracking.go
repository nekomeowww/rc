/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package editsession tracks the files an environment edit session changes
// under the tracked roots of a Workspace home, so rc-kube can propose them.
package editsession

import (
	"encoding/gob"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	slashpath "path"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/samber/lo"
	"golang.org/x/sync/errgroup"

	"github.com/nekomeowww/rc/enva/pkg/fspath"
	"github.com/nekomeowww/rc/enva/pkg/fsproposal"
	"github.com/nekomeowww/rc/internal/common/podlayout"
)

// runtimeOSWindows is the runtime.GOOS value of Windows builds.
const runtimeOSWindows = "windows"

const (
	// DefaultMaxSnapshotEntries bounds a RootSnapshot. A larger tree is not
	// tracked: a commit could not tell what changed in it.
	//
	// NOTICE: a snapshot walks every path under the roots when the session
	// starts and again for a proposal, so the bound keeps both to about a
	// second, measured on a home of 50,000 files. Measure on a node with
	// `go test ./internal/rckube/editsession -run TestSessionTrackingOnALargeHome -v`.
	DefaultMaxSnapshotEntries = 250_000
	// maxChanges bounds the changes ComputeChanges lists, so a proposal and
	// its review stay readable; SessionChanges.Omitted counts the rest.
	maxChanges = 1000
)

// RootEntry is the cheap state of one path in a RootSnapshot.
type RootEntry struct {
	Size    int64
	ModTime int64
	Mode    fs.FileMode
}

// RootSnapshot is the state of the tracked roots of an edit session: path,
// size, modification time, and mode of everything under them.
type RootSnapshot struct {
	// Roots are the walked directories.
	Roots []string
	// Entries hold every path under Roots, by absolute path.
	Entries map[string]RootEntry
	// Unreadable are the paths that could not be read, so their changes are
	// unknown.
	Unreadable []string
	// Truncated reports that the walk stopped at its bound, so the snapshot
	// says nothing about what it did not reach.
	Truncated bool
}

// SessionTracking says what the comparison of an edit session with its
// start tracks: the roots it walks, the home first and, for a Prefix
// environment, the prefix, and the paths it never reports.
type SessionTracking struct {
	roots      []string
	patterns   []string
	ignore     sessionIgnore
	maxEntries int
}

// SessionTrackingOption configures NewSessionTracking.
type SessionTrackingOption func(*SessionTracking)

// WithMaxSnapshotEntries bounds a snapshot to limit paths instead of
// DefaultMaxSnapshotEntries.
func WithMaxSnapshotEntries(limit int) SessionTrackingOption {
	return func(tracking *SessionTracking) {
		tracking.maxEntries = limit
	}
}

// WithTrackedPrefix tracks the directory of a Prefix environment as well. An
// empty prefix changes nothing.
func WithTrackedPrefix(prefix string) SessionTrackingOption {
	return func(tracking *SessionTracking) {
		if prefix != "" {
			tracking.roots = append(tracking.roots, filepath.Clean(prefix))
		}
	}
}

// WithIgnorePatterns adds what is never reported to
// DefaultSessionIgnorePatterns: gitignore-style patterns relative to the
// home, or absolute paths.
func WithIgnorePatterns(patterns ...string) SessionTrackingOption {
	return func(tracking *SessionTracking) {
		tracking.patterns = append(tracking.patterns, patterns...)
	}
}

// NewSessionTracking returns the tracking of an edit session whose home is
// home. It walks the home, and the prefix of WithTrackedPrefix, never the
// whole filesystem.
func NewSessionTracking(home string, opts ...SessionTrackingOption) SessionTracking {
	tracking := SessionTracking{
		roots:      []string{filepath.Clean(home)},
		patterns:   DefaultSessionIgnorePatterns(),
		maxEntries: DefaultMaxSnapshotEntries,
	}
	for _, opt := range opts {
		opt(&tracking)
	}

	tracking.roots = lo.Uniq(tracking.roots)
	tracking.ignore = newSessionIgnore(home, tracking.patterns)

	return tracking
}

// baselineFileName names the baseline of an edit session in the
// environments directory.
const baselineFileName = "baseline.gob"

// BaselineFile is where an editor Pod keeps the snapshot that its rc-kube
// takes when the edit session starts.
func BaselineFile() string {
	return filepath.Join(podlayout.Current().Run, podlayout.EnvDirectoryName, baselineFileName)
}

// PrepareSessionBaseline snapshots what tracking tracks into path when the
// edit session starts, unless the session already has a baseline, as after
// a restart of the editor's rc-kube. `rc-kube env propose` compares it with
// the end of the session.
func PrepareSessionBaseline(path string, tracking SessionTracking) error {
	_, err := os.Stat(path)
	if err == nil {
		return nil
	}

	return tracking.TakeSnapshot().Save(path)
}

// TakeSnapshot walks the roots without following symlinks, one directory
// below each root per CPU at a time. It skips what it cannot read and lists
// it in Unreadable, and stops at the bound with Truncated set.
func (tracking SessionTracking) TakeSnapshot() *RootSnapshot {
	snapshot := &RootSnapshot{
		Roots:   slices.Clone(tracking.roots),
		Entries: make(map[string]RootEntry),
	}

	var (
		mu    sync.Mutex
		count atomic.Int64
		group errgroup.Group
	)

	group.SetLimit(goruntime.GOMAXPROCS(0))
	// walk records the tree at directory into its own map and merges it.
	walk := func(directory string) {
		entries := make(map[string]RootEntry)

		var unreadable []string

		truncated := false
		_ = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrPermission) {
					unreadable = append(unreadable, path)
				}
				// A path that vanished during the walk, or a root that does
				// not exist, has nothing to record.
				return nil
			}

			if tracking.skips(path) {
				if entry.IsDir() {
					return filepath.SkipDir
				}

				return nil
			}

			if count.Add(1) > int64(tracking.maxEntries) {
				truncated = true
				return filepath.SkipAll
			}

			info, err := entry.Info()
			if err != nil {
				return nil //nolint:nilerr // the path vanished during the walk
			}

			entries[path] = RootEntry{
				Size:    lo.Ternary(info.Mode().IsRegular(), info.Size(), 0),
				ModTime: info.ModTime().UnixNano(),
				Mode:    info.Mode(),
			}

			return nil
		})

		mu.Lock()
		defer mu.Unlock()

		maps.Copy(snapshot.Entries, entries)
		snapshot.Unreadable = append(snapshot.Unreadable, unreadable...)
		snapshot.Truncated = snapshot.Truncated || truncated
	}

	for _, root := range tracking.roots {
		children, err := os.ReadDir(root)
		if errors.Is(err, fs.ErrPermission) {
			snapshot.Unreadable = append(snapshot.Unreadable, root)
		}

		for _, child := range children {
			path := filepath.Join(root, child.Name())

			group.Go(func() error {
				walk(path)
				return nil
			})
		}
	}

	_ = group.Wait()

	slices.Sort(snapshot.Unreadable)

	return snapshot
}

// SessionChanges is what an edit session changed since its baseline.
type SessionChanges struct {
	// Changes holds the first maxChanges changed files, sorted by path.
	Changes []fsproposal.Change
	// Omitted counts the changed files past maxChanges, which Changes
	// leaves out so a proposal and its review stay readable.
	Omitted int
	// Unreadable are the paths either snapshot could not read, whose
	// changes are unknown.
	Unreadable []string
}

// ComputeChanges returns what changed under the roots since baseline: each
// created or modified regular file, also below a created directory, and
// each deleted path, a deleted directory standing for what was below it.
// Paths are absolute and slash-separated. It fails when a snapshot stopped
// at its bound.
func (tracking SessionTracking) ComputeChanges(baseline *RootSnapshot) (SessionChanges, error) {
	after := tracking.TakeSnapshot()
	if baseline.Truncated || after.Truncated {
		return SessionChanges{}, fmt.Errorf("the edit session tracks more than %d paths, so its changes are unknown", tracking.maxEntries)
	}

	var changes []fsproposal.Change

	for localPath, entry := range after.Entries {
		if !entry.Mode.IsRegular() {
			continue
		}

		previous, existed := baseline.Entries[localPath]

		switch {
		case !existed:
			changes = append(changes, fsproposal.Change{
				Path: containerChangePath(localPath),
				Kind: fsproposal.ChangeKindCreate,
			})
		case entry != previous:
			changes = append(changes, fsproposal.Change{
				Path: containerChangePath(localPath),
				Kind: fsproposal.ChangeKindModify,
			})
		}
	}

	for localPath := range baseline.Entries {
		if _, exists := after.Entries[localPath]; exists || tracking.skips(localPath) {
			continue
		}
		// A deleted directory stands for what was below it.
		_, parentExisted := baseline.Entries[filepath.Dir(localPath)]

		_, parentExists := after.Entries[filepath.Dir(localPath)]

		if parentExisted && !parentExists {
			continue
		}

		changes = append(changes, fsproposal.Change{
			Path: containerChangePath(localPath),
			Kind: fsproposal.ChangeKindDelete,
		})
	}

	slices.SortFunc(changes, func(a, b fsproposal.Change) int { return strings.Compare(a.Path, b.Path) })

	unreadable := lo.Uniq(append(slices.Clone(baseline.Unreadable), after.Unreadable...))
	slices.Sort(unreadable)

	return SessionChanges{
		Changes:    changes[:min(len(changes), maxChanges)],
		Omitted:    max(0, len(changes)-maxChanges),
		Unreadable: unreadable,
	}, nil
}

// skips reports whether path is never reported.
func (tracking SessionTracking) skips(path string) bool {
	return tracking.ignore.matches(path)
}

// containerChangePath turns a walked OS path into an absolute slash path for
// fsproposal.Change, dropping any Windows drive volume.
func containerChangePath(local string) string {
	if abs, ok := toContainerAbs(local); ok {
		return abs.String()
	}

	return filepath.ToSlash(local)
}

// toContainerAbs converts an OS absolute path (such as /home/user/.bashrc or
// C:\Users\user\.bashrc) or a slash-absolute container path (/var/tmp/rc) to
// a clean fspath.Abs. It returns false for relative paths and globs.
func toContainerAbs(val string) (fspath.Abs, bool) {
	if val == "" {
		return fspath.Abs{}, false
	}

	if vol := filepath.VolumeName(val); vol != "" {
		abs, err := fspath.NewAbsFromLocal(vol+string(filepath.Separator), filepath.Clean(val))
		return abs, err == nil
	}

	if hasDriveRoot(val) {
		rest := strings.ReplaceAll(val[2:], `\`, "/")
		abs, err := fspath.NewAbs(slashpath.Clean(rest))

		return abs, err == nil
	}

	if strings.HasPrefix(val, "/") {
		abs, err := fspath.NewAbs(slashpath.Clean(val))
		return abs, err == nil
	}

	if filepath.IsAbs(val) {
		abs, err := fspath.NewAbsFromLocal(string(filepath.Separator), filepath.Clean(val))
		return abs, err == nil
	}

	return fspath.Abs{}, false
}

func hasDriveRoot(p string) bool {
	return len(p) >= 3 && p[1] == ':' &&
		('a' <= p[0] && p[0] <= 'z' || 'A' <= p[0] && p[0] <= 'Z') &&
		(p[2] == '/' || p[2] == '\\')
}

// Save writes the snapshot to path, creating its directory.
func (snapshot *RootSnapshot) Save(path string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open snapshot: %w", err)
	}

	err = gob.NewEncoder(file).Encode(snapshot)
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("encode snapshot: %w", err)
	}

	wrapErr := file.Close()
	if wrapErr != nil {
		return fmt.Errorf("close: %w", wrapErr)
	}

	return nil
}

// ReadRootSnapshot reads the snapshot that Save wrote to path. A missing
// file is an error that wraps fs.ErrNotExist.
func ReadRootSnapshot(path string) (*RootSnapshot, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open snapshot: %w", err)
	}

	defer func() {
		_ = file.Close()
	}()

	snapshot := new(RootSnapshot)

	err = gob.NewDecoder(file).Decode(snapshot)
	if err != nil {
		return nil, fmt.Errorf("decode snapshot: %w", err)
	}

	return snapshot, nil
}
