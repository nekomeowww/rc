package fsproposal

import (
	"errors"
	"fmt"
	"slices"
)

// ChangeKind is how an edit session changed a path.
type ChangeKind string

const (
	// ChangeKindCreate is a file that did not exist when the session started.
	ChangeKindCreate ChangeKind = "create"
	// ChangeKindModify is a file whose content or metadata changed.
	ChangeKindModify ChangeKind = "modify"
	// ChangeKindDelete is a path the session removed.
	ChangeKindDelete ChangeKind = "delete"
)

var changeKindValues = []ChangeKind{
	ChangeKindCreate,
	ChangeKindModify,
	ChangeKindDelete,
}

// String returns the change kind name.
func (k ChangeKind) String() string {
	return string(k)
}

// Valid reports whether k is a known change kind.
func (k ChangeKind) Valid() bool {
	return slices.Contains(changeKindValues, k)
}

// Change is one path an edit session changed, as a comparison of the files
// at the start and at the end of the session finds it.
type Change struct {
	// Path is the absolute, slash-separated path that changed.
	Path string     `json:"path"`
	Kind ChangeKind `json:"kind"`
}

// Validate checks that c names an absolute path and a valid kind.
func (c Change) Validate() error {
	var errs []error
	if len(c.Path) == 0 || c.Path[0] != '/' {
		errs = append(errs, fmt.Errorf("path %q must be absolute", c.Path))
	}

	if !c.Kind.Valid() {
		errs = append(errs, fmt.Errorf("kind %q is invalid: must be one of %q", c.Kind, changeKindValues))
	}

	return errors.Join(errs...)
}
