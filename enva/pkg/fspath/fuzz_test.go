package fspath

import (
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const runtimeOSWindows = "windows"

func FuzzNewRel(f *testing.F) {
	for _, seed := range []string{
		".",
		"a/b",
		".config/app",
		"../x",
		testWindowsTraversal,
		`a\..\..\b`,
		testWindowsDrive,
		testDriveRelative,
		testUNC,
		"con",
		"a/nul.txt",
		"a:b",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, s string) {
		r, err := NewRel(s)
		if err != nil {
			return
		}

		assert.Equal(t, s, r.String())

		// A Rel that localizes stays local and converts back to itself.
		// On non-Windows, every valid UTF-8 Rel must localize cleanly; invalid
		// UTF-8 (on darwin) or Windows reserved names/colons must fail with
		// *Error naming r.String().
		local, err := r.Localize("")
		if err != nil {
			if utf8.ValidString(s) && runtime.GOOS != runtimeOSWindows {
				require.NoError(t, err, "valid UTF-8 Rel(%q) must localize on %s", s, runtime.GOOS)
			}

			var pathErr *Error

			require.ErrorAs(t, err, &pathErr)
			assert.Equal(t, r.String(), pathErr.Path)

			return
		}

		assert.True(t, filepath.IsLocal(local) || local == ".", "Localize(%q) = %q is not local", s, local)
		back, err := NewRelFromLocal(local)
		require.NoError(t, err)
		assert.Equal(t, r, back)
	})
}

func FuzzAbsJoin(f *testing.F) {
	for _, seed := range [][2]string{
		{"/", "a"},
		{testMountRoot, "x/y"},
		{testMountRoot, ".config/app"},
		{testMountRoot, ".."},
		{"/a", testWindowsTraversal},
	} {
		f.Add(seed[0], seed[1])
	}

	f.Fuzz(func(t *testing.T, a, r string) {
		abs, err := NewAbs(a)
		if err != nil {
			return
		}

		rel, err := NewRel(r)
		if err != nil {
			return
		}

		joined := abs.Join(rel)
		_, err = NewAbs(joined.String())
		require.NoError(t, err)
		assert.True(t, abs.Contains(joined))
		back, err := abs.Rel(joined)
		require.NoError(t, err)
		assert.Equal(t, rel, back)
	})
}

func FuzzAbsLocalize(f *testing.F) {
	for _, seed := range []string{
		"/",
		"/a/b",
		"/.config/app",
		"/a:b",
		"/con",
		"/c:/x",
		"/a/../b",
		`/a\..\..\x`,
	} {
		f.Add(seed)
	}

	root := f.TempDir()
	f.Fuzz(func(t *testing.T, s string) {
		a, err := NewAbs(s)
		if err != nil {
			a, err = NewAbs("/" + s)
			if err != nil {
				return
			}
		}

		local, err := a.Localize(root)
		if err != nil {
			var pathErr *Error

			require.ErrorAs(t, err, &pathErr)

			if utf8.ValidString(a.String()) && runtime.GOOS != runtimeOSWindows {
				// On non-Windows, valid UTF-8 Abs.Localize only rejects paths
				// whose first segment is a Windows drive volume (e.g. "/c:/x").
				require.ErrorIs(t, err, ErrNotLocal)
			}

			return
		}

		back, err := NewAbsFromLocal(root, local)
		require.NoError(t, err)
		assert.Equal(t, a, back)
	})
}
