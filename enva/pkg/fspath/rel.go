package fspath

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Rel is a clean, local, slash-separated relative path: no ".." element,
// no leading "/", no volume such as "C:", no backslash, no NUL byte. "."
// names the directory it is joined to. The zero Rel is ".".
type Rel struct {
	p string
}

// NewRel returns s as a Rel. It fails with ErrForbidden for a NUL byte or a
// backslash, with ErrNotLocal for an absolute path, a volume, or a ".."
// element, and with ErrNotClean for an empty path or one path.Clean would
// change.
func NewRel(srv string) (Rel, error) {
	if strings.ContainsAny(srv, "\x00\\") {
		return Rel{}, &Error{Path: srv, Err: ErrForbidden}
	}

	if srv == "" {
		return Rel{}, &Error{Path: srv, Err: ErrNotClean}
	}

	if path.IsAbs(srv) || hasVolume(srv) || slices.Contains(strings.Split(srv, "/"), "..") {
		return Rel{}, &Error{Path: srv, Err: ErrNotLocal}
	}

	if path.Clean(srv) != srv {
		return Rel{}, &Error{Path: srv, Err: ErrNotClean}
	}

	if srv == "." {
		return Rel{}, nil
	}

	return Rel{p: srv}, nil
}

// MustNewRel is NewRel that panics on an invalid s. Use it for
// package-level well-known paths only.
func MustNewRel(s string) Rel {
	r, err := NewRel(s)
	if err != nil {
		panic(err)
	}

	return r
}

// NewRelFromLocal returns the Rel of the relative OS path local, the
// inverse of Rel.Localize with an empty root. It fails with ErrNotLocal
// when local is absolute or leaves its root (filepath.IsLocal), and with
// ErrForbidden when an element holds a backslash on an OS where that is
// not a separator.
func NewRelFromLocal(local string) (Rel, error) {
	clean := filepath.Clean(local)
	if clean != "." && !filepath.IsLocal(clean) {
		return Rel{}, &Error{Path: local, Err: ErrNotLocal}
	}

	return NewRel(filepath.ToSlash(clean))
}

// String returns the path; "." for the zero Rel.
func (r Rel) String() string {
	if r.p == "" {
		return "."
	}

	return r.p
}

// IsZero reports whether r is ".", the zero Rel.
func (r Rel) IsZero() bool {
	return r.p == ""
}

// Join returns s under r.
func (r Rel) Join(s Rel) Rel {
	return Rel{p: path.Join(r.p, s.p)}
}

// Dir returns the parent of r; the parent of a single element is ".".
func (r Rel) Dir() Rel {
	d := path.Dir(r.String())
	if d == "." {
		return Rel{}
	}

	return Rel{p: d}
}

// Base returns the last element of r, or "." for ".".
func (r Rel) Base() string {
	return path.Base(r.String())
}

// Localize returns the OS path of r under the OS directory root, or the
// relative OS path of r when root is empty. The result never leaves root.
// It fails when an element is not a valid name on this OS, such as "con"
// or "a:b" on Windows (filepath.Localize).
func (r Rel) Localize(root string) (string, error) {
	local, err := filepath.Localize(r.String())
	if err != nil {
		return "", &Error{Path: r.String(), Err: err}
	}

	return filepath.Join(root, local), nil
}

// MarshalText returns the path, so Rel encodes as a plain string.
func (r Rel) MarshalText() ([]byte, error) {
	return []byte(r.String()), nil
}

// UnmarshalText validates text with NewRel. Empty text is ".".
func (r *Rel) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*r = Rel{}
		return nil
	}

	parsed, err := NewRel(string(text))
	if err != nil {
		return err
	}

	*r = parsed

	return nil
}

// hasVolume reports whether s starts with a drive letter such as "C:",
// which Windows reads as a volume.
func hasVolume(s string) bool {
	return len(s) >= 2 && s[1] == ':' && ('a' <= s[0] && s[0] <= 'z' || 'A' <= s[0] && s[0] <= 'Z')
}
