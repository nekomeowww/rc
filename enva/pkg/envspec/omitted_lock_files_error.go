package envspec

import (
	"fmt"
	"strings"
)

// OmittedLockFile is a lockfile NewFromDetection left out of an overlay
// because the overlay's files would exceed MaxOverlayFilesBytes with it.
type OmittedLockFile struct {
	// Overlay is the name of the overlay.
	Overlay string
	// Path is the lockfile's path among the overlay's files.
	Path string
	// Size is the lockfile's size in bytes.
	Size int
	// Digest is the lockfile's digest, "sha256:<hex>".
	Digest string
}

// OmittedLockFilesError reports the lockfiles NewFromDetection left out of
// overlays too large to inline. The EnvSpec returned with it is valid: its
// overlays carry their manifests without a lockfile, so a build solves them
// instead of installing the locked packages.
//
// TODO: carry overlay inputs by path and digest instead of inline, so a
// lockfile of any size stays in the EnvSpec. The project planning slice of
// the shared environment design adds input digests.
type OmittedLockFilesError struct {
	LockFiles []OmittedLockFile
}

// Error lists the omitted lockfiles.
func (e *OmittedLockFilesError) Error() string {
	msgs := make([]string, 0, len(e.LockFiles))
	for _, lock := range e.LockFiles {
		msgs = append(msgs, fmt.Sprintf(
			"overlay %q left out its lockfile %s (%d bytes, %s): "+
				"the files would exceed %d bytes, so the overlay solves without it",
			lock.Overlay,
			lock.Path,
			lock.Size,
			lock.Digest,
			MaxOverlayFilesBytes,
		))
	}

	return strings.Join(msgs, "; ")
}
