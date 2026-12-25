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

package module

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// terminationWriter rewrites the container termination message file.
//
// NOTICE: the kubelet bind-mounts a host file at terminationMessagePath, so
// the usual write-to-temp-and-rename cannot replace it (rename(2) onto a
// mount point fails with EBUSY). The writer truncates and rewrites the file
// in one write instead. The kubelet reads the file only after the container
// exits, so a reader never sees a partial table unless the process dies in
// the middle of that one write.
type terminationWriter struct {
	path     string
	disabled bool
}

// newTerminationWriter returns a writer for path. An empty path writes
// nothing.
func newTerminationWriter(path string) *terminationWriter {
	return &terminationWriter{path: path, disabled: path == ""}
}

// write replaces the file content with data. A missing file means rc-kube
// runs outside a kubelet-managed container; the writer then turns itself off
// instead of creating the file.
func (w *terminationWriter) write(data []byte) error {
	if w.disabled {
		return nil
	}

	file, err := os.OpenFile(w.path, os.O_WRONLY|os.O_TRUNC, 0)
	if errors.Is(err, fs.ErrNotExist) {
		w.disabled = true

		return nil
	}

	if err != nil {
		return fmt.Errorf("open termination message: %w", err)
	}

	_, err = file.Write(data)

	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("write termination message: %w", err)
	}

	if closeErr != nil {
		return fmt.Errorf("close termination message: %w", closeErr)
	}

	return nil
}
