// Package detect runs toolchain detectors over a repository and collects what
// they find.
//
// A Detector looks for one toolchain, such as pixi or Go, and reports Results.
// A Registry runs every registered Detector, even when some fail, and returns
// the Results ordered by Group so callers can process them one group at a time.
package detect

import (
	"context"
	"io/fs"
)

// Detector finds one toolchain in a repository.
type Detector interface {
	// Name identifies the detector in results and errors. It must be unique
	// within a Registry.
	Name() string
	// Detect inspects fsys, the repository root, and returns what it found.
	// It returns no results and no error when the toolchain is absent.
	Detect(ctx context.Context, fsys fs.FS) ([]Result, error)
}
