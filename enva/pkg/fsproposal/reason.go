package fsproposal

import (
	"slices"
)

// Reason says why an Entry is part of a proposal or left out of it.
type Reason string

const (
	// ReasonDeclared keeps a manifest, such as pixi.toml, that a
	// declaration of the proposal installs from, so the replay installs
	// what the file describes rather than copying what the session built.
	ReasonDeclared Reason = "declared"
	// ReasonRebuilt keeps a file that the session installed into the
	// directory of a declared overlay, such as a pixi environment, which
	// the replay installs again from the overlay's manifest.
	ReasonRebuilt Reason = "rebuilt"
	// ReasonFile keeps a changed text file up to MaxFileBytes as an inline
	// file.
	ReasonFile Reason = "file"
	// ReasonBinaryFile leaves out a changed file that is not text. It lives
	// only in the environment's snapshot or image.
	ReasonBinaryFile Reason = "binary-file"
	// ReasonLargeFile leaves out a changed file larger than MaxFileBytes. It
	// lives only in the environment's snapshot or image.
	ReasonLargeFile Reason = "large-file"
	// ReasonUnsupportedPath leaves out a changed file outside the paths an
	// inline file may have (~/ and /workspace/).
	ReasonUnsupportedPath Reason = "unsupported-path"
	// ReasonMissingFile leaves out a changed file that no longer exists.
	ReasonMissingFile Reason = "missing-file"
	// ReasonDeletedFile leaves out a deleted path: a replay starts from a
	// state that lacks it only when nothing recreates it.
	ReasonDeletedFile Reason = "deleted"
)

var keptReasons = []Reason{
	ReasonDeclared,
	ReasonRebuilt,
	ReasonFile,
}

// String returns the reason name.
func (r Reason) String() string {
	return string(r)
}

// Kept reports whether an entry with reason r is part of the proposed
// EnvSpec.
func (r Reason) Kept() bool {
	return slices.Contains(keptReasons, r)
}
