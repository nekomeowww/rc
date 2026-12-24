package fspath

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Windows-style inputs every test feeds both types: each must give the
// same result on every GOOS.
const (
	testWindowsTraversal = `..\..\x`
	testWindowsDrive     = `C:\x`
	testDriveRelative    = "C:x"
	testUNC              = `\\server\share`
	testMountRoot        = "/mnt/env"
)

func TestNewAbs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		err  error
	}{
		{name: "Root", in: "/"},
		{name: "Nested", in: "/opt/example/envs"},
		{name: "DotFile", in: "/home/user/.cache"},
		{name: "Colon", in: "/a:b"},
		{name: "Empty", in: "", err: ErrNotAbsolute},
		{name: "Relative", in: "a/b", err: ErrNotAbsolute},
		{name: "Tilde", in: "~", err: ErrNotAbsolute},
		{name: "DoubleSlash", in: "//x", err: ErrNotClean},
		{name: "TrailingSlash", in: "/a/", err: ErrNotClean},
		{name: "Dot", in: "/a/./b", err: ErrNotClean},
		{name: "DotDot", in: "/a/../b", err: ErrNotClean},
		{name: "DotDotAtRoot", in: "/..", err: ErrNotClean},
		{name: "NUL", in: "/a\x00b", err: ErrForbidden},
		{name: "WindowsDrive", in: testWindowsDrive, err: ErrForbidden},
		{name: "WindowsDriveSlash", in: "C:/x", err: ErrNotAbsolute},
		{name: "WindowsDriveRelative", in: testDriveRelative, err: ErrNotAbsolute},
		{name: "UNC", in: testUNC, err: ErrForbidden},
		{name: "Backslash", in: `/a\b`, err: ErrForbidden},
		{name: "BackslashTraversal", in: `/a\..\..\x`, err: ErrForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, err := NewAbs(tc.in)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
				assert.True(t, a.IsZero())

				var pathErr *Error

				require.ErrorAs(t, err, &pathErr)
				assert.Equal(t, tc.in, pathErr.Path)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.in, a.String())
			assert.False(t, a.IsZero())
		})
	}
}

func TestMustNewAbs(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/run/example", MustNewAbs("/run/example").String())

	var recovered any

	func() {
		defer func() {
			recovered = recover()
		}()

		MustNewAbs("run/example")
	}()

	err, ok := recovered.(error)
	require.True(t, ok, "expected MustNewAbs to panic with an error, got %T", recovered)
	require.ErrorIs(t, err, ErrNotAbsolute)
}

func TestAbsJoin(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/a/b/c", MustNewAbs("/a").Join(MustNewRel("b/c")).String())
	assert.Equal(t, "/b", MustNewAbs("/").Join(MustNewRel("b")).String())
	assert.Equal(t, "/a", MustNewAbs("/a").Join(MustNewRel(".")).String())
	assert.Equal(t, "/a", MustNewAbs("/a").Join(Rel{}).String())
}

func TestAbsDirBase(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "/a", MustNewAbs("/a/b").Dir().String())
	assert.Equal(t, "/", MustNewAbs("/a").Dir().String())
	assert.Equal(t, "/", MustNewAbs("/").Dir().String())
	assert.Equal(t, "b", MustNewAbs("/a/b").Base())
	assert.Equal(t, "/", MustNewAbs("/").Base())
}

func TestAbsContains(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "Same", a: testMountRoot, b: testMountRoot, want: true},
		{name: "Child", a: testMountRoot, b: "/mnt/env/x", want: true},
		{name: "SiblingPrefix", a: testMountRoot, b: "/mnt/env2/x", want: false},
		{name: "SiblingPrefixNoSlash", a: testMountRoot, b: "/mnt/envfoo", want: false},
		{name: "Parent", a: testMountRoot, b: "/mnt", want: false},
		{name: "RootContainsAll", a: "/", b: "/x/y", want: true},
		{name: "RootContainsRoot", a: "/", b: "/", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, MustNewAbs(tc.a).Contains(MustNewAbs(tc.b)))
		})
	}
}

func TestAbsRel(t *testing.T) {
	t.Parallel()

	r, err := MustNewAbs(testMountRoot).Rel(MustNewAbs("/mnt/env/a/b"))
	require.NoError(t, err)
	assert.Equal(t, "a/b", r.String())

	r, err = MustNewAbs(testMountRoot).Rel(MustNewAbs(testMountRoot))
	require.NoError(t, err)
	assert.Equal(t, ".", r.String())

	r, err = MustNewAbs("/").Rel(MustNewAbs("/x"))
	require.NoError(t, err)
	assert.Equal(t, "x", r.String())

	_, err = MustNewAbs(testMountRoot).Rel(MustNewAbs("/mnt/env2/x"))
	require.ErrorIs(t, err, ErrNotLocal)
}

func TestAbsLocalize(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	p, err := MustNewAbs("/a/b").Localize(root)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "a", "b"), p)

	p, err = MustNewAbs("/").Localize(root)
	require.NoError(t, err)
	assert.Equal(t, root, p)
}

func TestNewAbsFromLocal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	a, err := NewAbsFromLocal(root, filepath.Join(root, "a", "b"))
	require.NoError(t, err)
	assert.Equal(t, "/a/b", a.String())

	a, err = NewAbsFromLocal(root, root)
	require.NoError(t, err)
	assert.Equal(t, "/", a.String())

	_, err = NewAbsFromLocal(root, filepath.Dir(root))
	require.ErrorIs(t, err, ErrNotLocal)

	_, err = NewAbsFromLocal(filepath.Join(root, "env"), filepath.Join(root, "env2", "x"))
	require.ErrorIs(t, err, ErrNotLocal)
}

func TestAbsText(t *testing.T) {
	t.Parallel()

	type doc struct {
		Path Abs `json:"path"`
	}

	data, err := json.Marshal(doc{Path: MustNewAbs("/a/b")})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"/a/b"}`, string(data))

	var d doc

	require.NoError(t, json.Unmarshal([]byte(`{"path":"/x/y"}`), &d))
	assert.Equal(t, "/x/y", d.Path.String())

	require.NoError(t, json.Unmarshal([]byte(`{"path":""}`), &d))
	assert.True(t, d.Path.IsZero())

	require.ErrorIs(t, json.Unmarshal([]byte(`{"path":"/a/../b"}`), &d), ErrNotClean)
	require.ErrorIs(t, json.Unmarshal([]byte(`{"path":"x"}`), &d), ErrNotAbsolute)
}

func TestAbsRelVolume(t *testing.T) {
	t.Parallel()

	_, err := MustNewAbs("/").Rel(MustNewAbs("/c:/x"))
	require.ErrorIs(t, err, ErrNotLocal)

	_, err = MustNewAbs("/c:").Localize(t.TempDir())
	require.ErrorIs(t, err, ErrNotLocal)
}

const runtimeOSWindows = "windows"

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
