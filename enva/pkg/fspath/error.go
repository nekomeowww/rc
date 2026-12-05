package fspath

import (
	"errors"
	"fmt"
)

var (
	// ErrNotAbsolute reports a path that should be absolute and is not.
	ErrNotAbsolute = errors.New("not an absolute slash path")
	// ErrNotClean reports a path that path.Clean would change, or an empty
	// one.
	ErrNotClean = errors.New("not a clean path")
	// ErrNotLocal reports a path that leaves its root: absolute, on a
	// volume, or with a ".." element.
	ErrNotLocal = errors.New("leaves its root")
	// ErrForbidden reports a path with a NUL byte or a backslash.
	ErrForbidden = errors.New("contains a forbidden character")
)

// Error is a path that failed validation. Err is one of the Err values of
// this package, so errors.Is matches it.
type Error struct {
	Path string
	Err  error
}

func (e *Error) Error() string {
	return fmt.Sprintf("path %q %v", e.Path, e.Err)
}

func (e *Error) Unwrap() error {
	return e.Err
}
