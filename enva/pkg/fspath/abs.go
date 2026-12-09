package fspath

import (
	"path"
	"path/filepath"
	"strings"
)

// Abs is a clean, absolute, slash-separated path in a workload's
// filesystem. Its meaning never depends on the GOOS running the code. The
// zero Abs is no path; IsZero reports it.
type Abs struct {
	p string
}

var root = Abs{p: "/"}

// NewAbs returns s as an Abs. It fails when s is not absolute, is not
// clean (path.Clean would change it, so no "..", "." or empty element), or
// holds a NUL byte or a backslash.
func NewAbs(s string) (Abs, error) {
	if strings.ContainsAny(s, "\x00\\") {
		return Abs{}, &Error{Path: s, Err: ErrForbidden}
	}

	if !strings.HasPrefix(s, "/") {
		return Abs{}, &Error{Path: s, Err: ErrNotAbsolute}
	}

	if path.Clean(s) != s {
		return Abs{}, &Error{Path: s, Err: ErrNotClean}
	}

	return Abs{p: s}, nil
}

// MustNewAbs is NewAbs that panics on an invalid s. Use it for
// package-level well-known paths only.
func MustNewAbs(s string) Abs {
	a, err := NewAbs(s)
	if err != nil {
		panic(err)
	}

	return a
}

// NewAbsFromLocal returns the Abs of the OS path local in a filesystem
// whose "/" is the OS directory root, the inverse of Abs.Localize. It fails
// with ErrNotLocal when local is not under root.
func NewAbsFromLocal(root, local string) (Abs, error) {
	rel, err := filepath.Rel(root, local)
	if err != nil {
		return Abs{}, &Error{Path: local, Err: ErrNotLocal}
	}

	r, err := NewRelFromLocal(rel)
	if err != nil {
		return Abs{}, &Error{Path: local, Err: ErrNotLocal}
	}

	return Abs{p: "/"}.Join(r), nil
}

// String returns the path, or "" for the zero Abs.
func (a Abs) String() string {
	return a.p
}

// IsZero reports whether a is the zero Abs.
func (a Abs) IsZero() bool {
	return a.p == ""
}

// Join returns r under a. The result cannot leave a.
func (a Abs) Join(r Rel) Abs {
	return Abs{p: path.Join(a.p, r.p)}
}

// Dir returns the parent of a; the parent of "/" is "/".
func (a Abs) Dir() Abs {
	return Abs{p: path.Dir(a.p)}
}

// Base returns the last element of a, or "/" for "/".
func (a Abs) Base() string {
	return path.Base(a.p)
}

// Contains reports whether b is a or below it, comparing whole elements:
// /mnt/env contains /mnt/env/x but not /mnt/env2.
func (a Abs) Contains(b Abs) bool {
	return a.p == root.p || b.p == a.p || strings.HasPrefix(b.p, a.p+"/")
}

// Rel returns b relative to a. It fails with ErrNotLocal when a does not
// contain b, or when the result starts with a volume such as "C:", which
// a Rel never does.
func (a Abs) Rel(b Abs) (Rel, error) {
	if !a.Contains(b) {
		return Rel{}, &Error{Path: b.p, Err: ErrNotLocal}
	}

	if a.p == b.p {
		return Rel{}, nil
	}

	return NewRel(strings.TrimPrefix(strings.TrimPrefix(b.p, a.p), "/"))
}

// Localize returns the OS path of a in a filesystem whose "/" is the OS
// directory root, such as a host directory holding a container's root
// filesystem. The result is always under root. It fails when an element is
// not a valid name on this OS, such as "con" or "a:b" on Windows.
func (a Abs) Localize(root string) (string, error) {
	r, err := Abs{p: "/"}.Rel(a)
	if err != nil {
		return "", err
	}

	return r.Localize(root)
}

// MarshalText returns the path, so Abs encodes as a plain string.
func (a Abs) MarshalText() ([]byte, error) {
	return []byte(a.p), nil
}

// UnmarshalText validates text with NewAbs. Empty text is the zero Abs.
func (a *Abs) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*a = Abs{}
		return nil
	}

	parsed, err := NewAbs(string(text))
	if err != nil {
		return err
	}

	*a = parsed

	return nil
}
