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

package editsession

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/adrg/xdg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/enva/pkg/fsproposal"
)

// writeTestFile writes content to path under root, creating its directory.
func writeTestFile(tb testing.TB, root, path, content string) {
	tb.Helper()

	full := filepath.Join(root, filepath.FromSlash(path))
	require.NoError(tb, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(tb, os.WriteFile(full, []byte(content), 0o644))
}

// change is the fsproposal.Change of path under root.
func change(root, path string, kind fsproposal.ChangeKind) fsproposal.Change {
	return fsproposal.Change{
		Path: containerChangePath(filepath.Join(root, filepath.FromSlash(path))),
		Kind: kind,
	}
}

func newTrackedHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	writeTestFile(t, home, ".bashrc", "one")
	writeTestFile(t, home, "proj/config.ini", "x=1")
	writeTestFile(t, home, "old/a/b.txt", "b")

	return home
}

func TestSessionTrackingComputeChanges(t *testing.T) {
	t.Parallel()

	t.Run("reports every file created, modified, or deleted", func(t *testing.T) {
		t.Parallel()
		home := newTrackedHome(t)
		tracking := NewSessionTracking(home)
		baseline := tracking.TakeSnapshot()

		writeTestFile(t, home, ".bashrc", "two")
		// NOTICE: a snapshot tells a modified file by size and modification
		// time, and Windows may give a write within the same clock tick as
		// the baseline the same modification time; a real edit session is
		// slower.
		later := time.Now().Add(time.Minute)
		require.NoError(t, os.Chtimes(filepath.Join(home, ".bashrc"), later, later))
		writeTestFile(t, home, "dotfiles/vimrc", "set number")
		require.NoError(t, os.RemoveAll(filepath.Join(home, "old")))

		changes, err := tracking.ComputeChanges(baseline)

		require.NoError(t, err)

		for _, c := range changes.Changes {
			require.NoError(t, c.Validate(), "emitted change %+v must be a valid container path", c)
		}

		assert.Equal(t, []fsproposal.Change{
			change(home, ".bashrc", fsproposal.ChangeKindModify),
			change(home, "dotfiles/vimrc", fsproposal.ChangeKindCreate),
			change(home, "old", fsproposal.ChangeKindDelete),
		}, changes.Changes, "every file below a created directory, a deleted directory for what was below it")
		assert.Empty(t, changes.Unreadable)
	})

	t.Run("leaves out rc's state, caches, and history files", func(t *testing.T) {
		t.Parallel()
		home := newTrackedHome(t)
		tracking := NewSessionTracking(home, WithIgnorePatterns("history"))
		baseline := tracking.TakeSnapshot()

		writeTestFile(t, home, ".rc/processes/p/record.json", "{}")
		writeTestFile(t, home, ".cache/pip/wheel", "w")
		writeTestFile(t, home, ".bash_history", "ls")
		writeTestFile(t, home, "history", "ls")

		changes, err := tracking.ComputeChanges(baseline)

		require.NoError(t, err)
		assert.Empty(t, changes.Changes)
	})

	t.Run("tracks the prefix of a Prefix environment", func(t *testing.T) {
		t.Parallel()
		home := newTrackedHome(t)
		prefix, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		tracking := NewSessionTracking(home, WithTrackedPrefix(prefix))
		baseline := tracking.TakeSnapshot()

		writeTestFile(t, prefix, "pixi.toml", "[workspace]")

		changes, err := tracking.ComputeChanges(baseline)

		require.NoError(t, err)

		for _, c := range changes.Changes {
			require.NoError(t, c.Validate(), "emitted change %+v must be a valid container path", c)
		}

		assert.Equal(t, []fsproposal.Change{change(prefix, "pixi.toml", fsproposal.ChangeKindCreate)}, changes.Changes)
	})

	t.Run("skips what it cannot read and reports it", func(t *testing.T) {
		t.Parallel()

		if runtime.GOOS == runtimeOSWindows || os.Geteuid() == 0 {
			t.Skip("permissions do not stop root, and Windows does not use mode bits")
		}

		home := newTrackedHome(t)
		locked := filepath.Join(home, "locked")
		writeTestFile(t, home, "locked/secret", "s")
		require.NoError(t, os.Chmod(locked, 0o000))
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

		tracking := NewSessionTracking(home)
		baseline := tracking.TakeSnapshot()

		changes, err := tracking.ComputeChanges(baseline)

		require.NoError(t, err)
		assert.Equal(t, []string{locked}, changes.Unreadable)
	})

	t.Run("counts the changes past the ones it lists", func(t *testing.T) {
		t.Parallel()
		home := newTrackedHome(t)
		tracking := NewSessionTracking(home)
		baseline := tracking.TakeSnapshot()

		for index := range maxChanges + 2 {
			writeTestFile(t, home, fmt.Sprintf("many/f%04d", index), "x")
		}

		changes, err := tracking.ComputeChanges(baseline)

		require.NoError(t, err)
		assert.Len(t, changes.Changes, maxChanges)
		assert.Equal(t, 2, changes.Omitted, "nothing is left out silently")
	})

	t.Run("fails past its bound", func(t *testing.T) {
		t.Parallel()
		home := newTrackedHome(t)
		tracking := NewSessionTracking(home, WithMaxSnapshotEntries(2))

		_, err := tracking.ComputeChanges(tracking.TakeSnapshot())

		require.ErrorContains(t, err, "more than 2 paths")
	})
}

func TestPrepareSessionBaseline(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "env", "baseline.gob")
	tracking := NewSessionTracking(home)
	writeTestFile(t, home, "first", "")

	require.NoError(t, PrepareSessionBaseline(path, tracking))
	writeTestFile(t, home, "second", "")
	require.NoError(t, PrepareSessionBaseline(path, tracking))

	baseline, err := ReadRootSnapshot(path)
	require.NoError(t, err)
	assert.Contains(t, baseline.Entries, filepath.Join(home, "first"))
	assert.NotContains(t, baseline.Entries, filepath.Join(home, "second"), "a restarted rc-kube keeps the baseline of the session")
	_, err = ReadRootSnapshot(filepath.Join(home, "missing.gob"))
	require.ErrorIs(t, err, fs.ErrNotExist)
}

// TestSessionTrackingOnALargeHome checks that snapshotting and comparing a
// home of 50,000 files stays fast.
func TestSessionTrackingOnALargeHome(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("writes 50,000 files")
	}

	if runtime.GOOS == runtimeOSWindows {
		t.Skip("only Linux editor Pods track edit sessions")
	}

	home := t.TempDir()

	for directory := range 500 {
		for file := range 100 {
			writeTestFile(t, home, fmt.Sprintf("d%03d/f%03d", directory, file), "x")
		}
	}

	tracking := NewSessionTracking(home)
	path := filepath.Join(t.TempDir(), "baseline.gob")

	start := time.Now()

	require.NoError(t, tracking.TakeSnapshot().Save(path))

	begin := time.Since(start)

	writeTestFile(t, home, "d000/new", "y")

	start = time.Now()
	baseline, err := ReadRootSnapshot(path)
	require.NoError(t, err)
	changes, err := tracking.ComputeChanges(baseline)
	require.NoError(t, err)

	end := time.Since(start)

	// The timings depend on the machine, so they are logged, not asserted.
	t.Logf("50,000 files: snapshot and save %s, read, snapshot, and compare %s", begin, end)
	assert.Len(t, changes.Changes, 1)
}

func TestSessionIgnore(t *testing.T) {
	// Absolute paths on every OS: on Windows a path without a volume, such
	// as \home\user, is not absolute, and the environment's absolute paths
	// would then be taken for patterns.
	root := t.TempDir()
	home := filepath.Join(root, "home", "user")
	outside := filepath.Join(root, "var", "tmp", "rc")
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".var", "cache"))
	t.Setenv("HISTFILE", filepath.Join(home, ".history", "bash"))
	xdg.Reload()
	t.Cleanup(xdg.Reload)

	ignore := newSessionIgnore(home, append(DefaultSessionIgnorePatterns(), "**/node_modules", "logs/*.log", outside))
	ignored := func(p string) bool { return ignore.matches(filepath.Join(home, filepath.FromSlash(p))) }

	assert.True(t, ignored(".rc/processes/p/record.json"), "a pattern that matches a directory covers what is below it")
	assert.True(t, ignored(".bash_history"))
	assert.True(t, ignored(".var/cache/pip/wheel"), "the XDG cache directory comes from the environment")
	assert.True(t, ignored(".history/bash"), "so does $HISTFILE")
	assert.True(t, ignored("proj/web/node_modules/left-pad/index.js"), "** matches any number of directories")
	assert.True(t, ignored("logs/build.log"))
	assert.True(t, ignore.matches(filepath.Join(outside, "x")), "an absolute path outside the home is matched as it is")
	assert.True(t, ignored(".cache/pip/wheel"), "the default XDG cache directory")
	assert.False(t, ignored(".bashrc"))
	assert.False(t, ignored("logs/nested/build.log"))
	assert.False(t, ignore.matches(filepath.Join(root, "home", "other", ".rc", "x")))
}

func TestSessionTrackingToContainerAbs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{
			input: "/home/user/.bashrc",
			want:  "/home/user/.bashrc",
			ok:    true,
		},
		{
			input: `C:\Users\user\.bashrc`,
			want:  "/Users/user/.bashrc",
			ok:    true,
		},
		{
			input: "C:/Users/user/.bashrc",
			want:  "/Users/user/.bashrc",
			ok:    true,
		},
		{
			input: `C:\`,
			want:  "/",
			ok:    true,
		},
		{
			input: "**/node_modules",
			ok:    false,
		},
		{
			input: ".rc",
			ok:    false,
		},
	}
	for _, tc := range cases {
		got, ok := toContainerAbs(tc.input)
		assert.Equal(t, tc.ok, ok, "input %q", tc.input)

		if tc.ok {
			assert.Equal(t, tc.want, got.String(), "input %q", tc.input)
		}
	}
}

func TestSessionIgnoreSlashAbsolutePatternWithWindowsHome(t *testing.T) {
	t.Parallel()

	ignore := newSessionIgnore(`C:\home\user`, []string{
		"/var/tmp/rc",
		"logs/*.log",
	})

	assert.True(t, ignore.matches("/var/tmp/rc/file"), "slash-absolute pattern matches container path")
	assert.True(t, ignore.matches(`C:\var\tmp\rc\file`), "slash-absolute pattern matches localized path")
	assert.False(t, ignore.matches(`C:\home\user\var\tmp\rc\file`), "slash-absolute pattern is not treated as a relative glob under home")
	assert.True(t, ignore.matches(`C:\home\user\logs\build.log`), "relative glob still matches under Windows home")
}

func TestSessionTrackingIgnoresAddedPatternsOnBothSides(t *testing.T) {
	t.Parallel()
	home := newTrackedHome(t)
	writeTestFile(t, home, "build/out.bin", "x")
	baseline := NewSessionTracking(home).TakeSnapshot()
	require.NoError(t, os.RemoveAll(filepath.Join(home, "build")))

	changes, err := NewSessionTracking(home, WithIgnorePatterns("build")).ComputeChanges(baseline)

	require.NoError(t, err)
	assert.Empty(t, changes.Changes, "a path the baseline holds but the comparison ignores is not a deletion")
}
