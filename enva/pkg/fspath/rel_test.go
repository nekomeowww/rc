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

func TestNewRel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		err  error
	}{
		{name: "Root", in: "."},
		{name: "Name", in: "a"},
		{name: "Nested", in: "a/b/c"},
		{name: "DotFile", in: ".cache/x"},
		{name: "DotDotPrefixedName", in: "..a/b"},
		{name: "Empty", in: "", err: ErrNotClean},
		{name: "Absolute", in: "/a", err: ErrNotLocal},
		{name: "DotDot", in: "..", err: ErrNotLocal},
		{name: "DotDotPrefix", in: "../x", err: ErrNotLocal},
		{name: "DotDotInside", in: "a/../../b", err: ErrNotLocal},
		{name: "DotDotClean", in: "a/../b", err: ErrNotLocal},
		{name: "DotPrefix", in: "./a", err: ErrNotClean},
		{name: "DoubleSlash", in: "a//b", err: ErrNotClean},
		{name: "TrailingSlash", in: "a/", err: ErrNotClean},
		{name: "NUL", in: "a\x00b", err: ErrForbidden},
		{name: "WindowsTraversal", in: testWindowsTraversal, err: ErrForbidden},
		{name: "WindowsTraversalInside", in: `a\..\..\b`, err: ErrForbidden},
		{name: "WindowsSeparator", in: `a\b`, err: ErrForbidden},
		{name: "WindowsDrive", in: testWindowsDrive, err: ErrForbidden},
		{name: "WindowsDriveSlash", in: "C:/x", err: ErrNotLocal},
		{name: "WindowsDriveRelative", in: testDriveRelative, err: ErrNotLocal},
		{name: "WindowsDriveOnly", in: "c:", err: ErrNotLocal},
		{name: "UNC", in: testUNC, err: ErrForbidden},
		{name: "UNCSlash", in: "//server/share", err: ErrNotLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r, err := NewRel(tc.in)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				var pathErr *Error

				require.ErrorAs(t, err, &pathErr)
				assert.Equal(t, tc.in, pathErr.Path)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.in, r.String())
		})
	}
}

func TestMustNewRel(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a/b", MustNewRel("a/b").String())

	var recovered any

	func() {
		defer func() {
			recovered = recover()
		}()

		MustNewRel("../a")
	}()

	err, ok := recovered.(error)
	require.True(t, ok, "expected MustNewRel to panic with an error, got %T", recovered)
	require.ErrorIs(t, err, ErrNotLocal)
}

func TestRelZero(t *testing.T) {
	t.Parallel()

	var r Rel

	assert.True(t, r.IsZero())
	assert.Equal(t, ".", r.String())
	assert.Equal(t, MustNewRel("."), r)
}

func TestRelJoinDirBase(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a/b/c", MustNewRel("a").Join(MustNewRel("b/c")).String())
	assert.Equal(t, "b", MustNewRel(".").Join(MustNewRel("b")).String())
	assert.Equal(t, ".config/app", MustNewRel(".config").Join(MustNewRel("app")).String())
	assert.Equal(t, "a/.env", MustNewRel("a").Join(MustNewRel(".env")).String())
	assert.Equal(t, ".hidden", MustNewRel(".").Join(MustNewRel(".hidden")).String())
	assert.Equal(t, ".config", MustNewRel(".config").Join(Rel{}).String())
	assert.Equal(t, "a", MustNewRel("a/b").Dir().String())
	assert.Equal(t, ".", MustNewRel("a").Dir().String())
	assert.Equal(t, ".hidden", MustNewRel(".hidden/file").Dir().String())
	assert.True(t, MustNewRel(".hidden").Dir().IsZero())
	assert.True(t, (Rel{}).Dir().IsZero())
	assert.Equal(t, "b", MustNewRel("a/b").Base())
	assert.Equal(t, ".", MustNewRel(".").Base())
}

func TestRelLocalize(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	p, err := MustNewRel("a/b").Localize(root)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, "a", "b"), p)

	p, err = MustNewRel(".").Localize(root)
	require.NoError(t, err)
	assert.Equal(t, root, p)

	p, err = MustNewRel("a/b").Localize("")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("a", "b"), p)
}

func TestNewRelFromLocal(t *testing.T) {
	t.Parallel()

	r, err := NewRelFromLocal(filepath.Join("a", "b"))
	require.NoError(t, err)
	assert.Equal(t, "a/b", r.String())

	r, err = NewRelFromLocal(".")
	require.NoError(t, err)
	assert.Equal(t, ".", r.String())

	_, err = NewRelFromLocal(filepath.Join("..", "a"))
	require.ErrorIs(t, err, ErrNotLocal)

	_, err = NewRelFromLocal(t.TempDir())
	require.ErrorIs(t, err, ErrNotLocal)
}

func TestRelText(t *testing.T) {
	t.Parallel()

	type doc struct {
		Path Rel `json:"path"`
	}

	data, err := json.Marshal(doc{Path: MustNewRel("a/b")})
	require.NoError(t, err)
	assert.JSONEq(t, `{"path":"a/b"}`, string(data))

	var d doc

	require.NoError(t, json.Unmarshal([]byte(`{"path":"x/y"}`), &d))
	assert.Equal(t, "x/y", d.Path.String())

	require.ErrorIs(t, json.Unmarshal([]byte(`{"path":"../b"}`), &d), ErrNotLocal)
	require.ErrorIs(t, json.Unmarshal([]byte(`{"path":"a\\b"}`), &d), ErrForbidden)
}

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
