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

// Tree is a detached mount. It exists only on Linux.
type Tree struct{}

// CloneTree is supported only on Linux.
func CloneTree(*Dir) (*Tree, error) { return nil, errors.ErrUnsupported }

// Close is supported only on Linux.
func (*Tree) Close() error { return errors.ErrUnsupported }

// SetReadOnly is supported only on Linux.
func (*Tree) SetReadOnly() error { return errors.ErrUnsupported }

// SetIDMap is supported only on Linux.
func (*Tree) SetIDMap(*os.File) error { return errors.ErrUnsupported }

// AttachTo is supported only on Linux.
func (*Tree) AttachTo(*Dir) error { return errors.ErrUnsupported }

// Detach is supported only on Linux.
func (*Tree) Detach() error { return errors.ErrUnsupported }
