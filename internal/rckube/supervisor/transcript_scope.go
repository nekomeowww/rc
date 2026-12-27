package supervisor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PrepareTranscriptScope prevents Environment PVC clones from carrying another
// target's transcripts and history indefinitely. Call before starting the
// supervisor. A matching scope preserves history on restart. An absent legacy
// marker adopts the existing history without deleting it, for explicit upgrade
// compatibility. Ownership tombstones are always retained, even when copied
// from another scope.
func PrepareTranscriptScope(stateDirectory, scope string) error {
	if scope == "" {
		return nil
	}

	err := os.MkdirAll(stateDirectory, 0o700)
	if err != nil {
		return fmt.Errorf("mkdir all: %w", err)
	}

	root, err := os.OpenRoot(stateDirectory)
	if err != nil {
		return fmt.Errorf("open root: %w", err)
	}

	defer func() { _ = root.Close() }()

	const marker = ".scope"

	previous, err := root.ReadFile(marker)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read file: %w", err)
	}

	if string(previous) == scope {
		return nil
	}

	if len(previous) > 0 {
		// An inherited history database describes another target's processes.
		err := root.Remove(historyDBFileName)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove inherited process history database: %w", err)
		}

		directory, err := root.Open(".")
		if err != nil {
			return fmt.Errorf("open: %w", err)
		}

		entries, readErr := directory.ReadDir(-1)

		closeErr := directory.Close()

		err = errors.Join(readErr, closeErr)
		if err != nil {
			return err
		}

		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}

			err := root.Remove(filepath.Join(entry.Name(), "transcript.log"))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove inherited transcript: %w", err)
			}

			err = root.Remove(filepath.Join(entry.Name(), dataPlaneLogFileName))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove inherited data plane log: %w", err)
			}
		}
	}

	// Publish only after pruning succeeds. A crash before this rename repeats
	// idempotent cleanup before any new process can write its own transcript.
	return writeFileAtomic(root, marker, []byte(scope))
}
