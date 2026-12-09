package detect

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
)

// ReadFile reads name from fsys. It reports false, and no error, when the
// file does not exist, is a directory, or is under a path that is a file
// (mise/config.toml where mise is the mise binary), so a detector can
// treat a missing manifest as an absent toolchain.
func ReadFile(fsys fs.FS, name string) ([]byte, bool, error) {
	info, err := fs.Stat(fsys, name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("stat %s: %w", name, err)
	}

	if info.IsDir() {
		return nil, false, nil
	}

	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", name, err)
	}

	return data, true, nil
}
