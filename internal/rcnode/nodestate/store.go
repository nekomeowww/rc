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
// Package nodestate is what rc-node keeps on the node across restarts, below
// its state directory:
//
//	<state-dir>/records/<pod-uid>.json   attachments made in a Workspace Pod
//	<state-dir>/volumes/<volume-id>.json  bus volumes kubelet published
//	<state-dir>/buses/<pod-uid>/<role>/   the bus directories themselves
//
// It also holds BusLock, which orders bus publishing against attaches.
package nodestate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	busesDir   = "buses"
	recordsDir = "records"
	volumesDir = "volumes"
	jsonSuffix = ".json"
)

// BusesDir returns the directory of the bus directories below stateDir.
func BusesDir(stateDir string) string {
	return filepath.Join(stateDir, busesDir)
}

// jsonFiles keeps one JSON document per name in a directory.
type jsonFiles struct {
	dir string
}

func newJSONFiles(dir string) (*jsonFiles, error) {
	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		return nil, fmt.Errorf("create directory %s: %w", dir, err)
	}

	return &jsonFiles{dir: dir}, nil
}

func (f *jsonFiles) path(name string) string {
	return filepath.Join(f.dir, name+jsonSuffix)
}

// names lists the documents in the directory.
func (f *jsonFiles) names() ([]string, error) {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return nil, fmt.Errorf("read directory %s: %w", f.dir, err)
	}

	names := make([]string, 0, len(entries))

	for _, entry := range entries {
		// Temporary files of an interrupted write have no .json suffix.
		name, ok := strings.CutSuffix(entry.Name(), jsonSuffix)
		if ok && !entry.IsDir() {
			names = append(names, name)
		}
	}

	return names, nil
}

// read decodes the document name into v. It reports false when there is no
// such document.
func (f *jsonFiles) read(name string, v any) (bool, error) {
	data, err := os.ReadFile(f.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read %s: %w", name, err)
	}

	err = json.Unmarshal(data, v)
	if err != nil {
		return false, fmt.Errorf("decode %s: %w", name, err)
	}

	return true, nil
}

// write replaces the document name atomically: a crash leaves either the
// old or the new document, never a partial one.
func (f *jsonFiles) write(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", name, err)
	}

	tmp, err := os.CreateTemp(f.dir, "."+name+"-*")
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}

	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}

	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}

	if err == nil {
		err = os.Rename(tmp.Name(), f.path(name))
	}

	if err != nil {
		_ = os.Remove(tmp.Name())

		return fmt.Errorf("write %s: %w", name, err)
	}

	return nil
}

// remove deletes the document name; a missing one is not an error.
func (f *jsonFiles) remove(name string) error {
	err := os.Remove(f.path(name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", name, err)
	}

	return nil
}
