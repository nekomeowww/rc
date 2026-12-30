//go:build !linux

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package safemount

import (
	"errors"
	"os"
)

// Dir is an O_PATH handle on a directory. It exists only on Linux.
type Dir struct{}

// OpenRoot is supported only on Linux.
func OpenRoot(string) (*Dir, error) { return nil, errors.ErrUnsupported }

// Close is supported only on Linux.
func (*Dir) Close() error { return errors.ErrUnsupported }

// OpenBeneath is supported only on Linux.
func (*Dir) OpenBeneath(string) (*Dir, error) { return nil, errors.ErrUnsupported }

// MkdirAllBeneath is supported only on Linux.
func (*Dir) MkdirAllBeneath(string, os.FileMode, int, int) (*Dir, error) {
	return nil, errors.ErrUnsupported
}

// WriteFileBeneath is supported only on Linux.
func (*Dir) WriteFileBeneath(string, []byte, os.FileMode) error { return errors.ErrUnsupported }

// IsMountPoint is supported only on Linux.
func (*Dir) IsMountPoint() (bool, error) { return false, errors.ErrUnsupported }

// Device is supported only on Linux.
func (*Dir) Device() (uint64, error) { return 0, errors.ErrUnsupported }

// PathInFilesystem is supported only on Linux.
func (*Dir) PathInFilesystem() (string, error) { return "", errors.ErrUnsupported }

// DetachBeneath is supported only on Linux.
func (*Dir) DetachBeneath(string) error { return errors.ErrUnsupported }

// RemoveAllBeneath is supported only on Linux.
func (*Dir) RemoveAllBeneath(string) error { return errors.ErrUnsupported }
