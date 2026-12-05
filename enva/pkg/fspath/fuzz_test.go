package fspath

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func FuzzNewRel(f *testing.F) {
	for _, seed := range []string{
		".",
		"a/b",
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
		local, err := r.Localize("")
		if err != nil {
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
		"/a:b",
		"/con",
		"/a/../b",
		`/a\..\..\x`,
	} {
		f.Add(seed)
	}
	root := f.TempDir()
	f.Fuzz(func(t *testing.T, s string) {
		a, err := NewAbs(s)
		if err != nil {
			return
		}
		local, err := a.Localize(root)
		if err != nil {
			return
		}
		back, err := NewAbsFromLocal(root, local)
		require.NoError(t, err)
		assert.Equal(t, a, back)
	})
}
