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
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeKernel answers Kernel calls from tables keyed by in-Pod absolute path.
// Stat falls back to the real file under the root, so a test declares only
// the device nodes and sockets a temporary directory cannot hold.
type fakeKernel struct {
	root      string
	nodes     map[string]Node
	statErrs  map[string]error
	openErrs  map[string]error
	magic     int64
	magicErr  error
	kvm       int
	kvmErr    error
	usernsErr error
}

func (k *fakeKernel) Stat(path string) (Node, error) {
	abs := k.abs(path)
	if err, ok := k.statErrs[abs]; ok {
		return Node{}, err
	}

	if node, ok := k.nodes[abs]; ok {
		return node, nil
	}

	info, err := os.Stat(path)
	if err != nil {
		return Node{}, err
	}

	switch {
	case info.IsDir():
		return Node{Type: NodeTypeDirectory}, nil
	case info.Mode().IsRegular():
		return Node{Type: NodeTypeRegular, Size: info.Size()}, nil
	default:
		return Node{Type: NodeTypeOther}, nil
	}
}

func (k *fakeKernel) FilesystemMagic(string) (int64, error) { return k.magic, k.magicErr }

func (k *fakeKernel) OpenReadWrite(path string) error { return k.openErrs[k.abs(path)] }

func (k *fakeKernel) KVMAPIVersion(string) (int, error) { return k.kvm, k.kvmErr }

func (k *fakeKernel) CreateUserNamespace(context.Context) error { return k.usernsErr }

func (k *fakeKernel) abs(path string) string {
	rel, err := filepath.Rel(k.root, path)
	if err != nil {
		return path
	}

	return "/" + filepath.ToSlash(rel)
}

// testHost is a fake Pod: a temporary root directory and a fakeKernel.
type testHost struct {
	t      *testing.T
	root   string
	kernel *fakeKernel
	env    []string
}

func newTestHost(t *testing.T) *testHost {
	t.Helper()

	root := t.TempDir()

	return &testHost{
		t:    t,
		root: root,
		env:  make([]string, 0),
		kernel: &fakeKernel{
			root:     root,
			nodes:    map[string]Node{},
			statErrs: map[string]error{},
			openErrs: map[string]error{},
		},
	}
}

// file writes content at the in-Pod path abs.
func (h *testHost) file(abs, content string) *testHost {
	h.t.Helper()

	full := filepath.Join(h.root, filepath.FromSlash(strings.TrimPrefix(abs, "/")))
	require.NoError(h.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(h.t, os.WriteFile(full, []byte(content), 0o644))

	return h
}

// node creates an empty placeholder at abs and makes Stat report node.
func (h *testHost) node(abs string, node Node) *testHost {
	h.t.Helper()

	h.file(abs, "")
	h.kernel.nodes[abs] = node

	return h
}

func (h *testHost) charDevice(abs string, major, minor uint32) *testHost {
	return h.node(abs, Node{Type: NodeTypeCharDevice, Major: major, Minor: minor})
}

func (h *testHost) blockDevice(abs string, major, minor uint32) *testHost {
	return h.node(abs, Node{Type: NodeTypeBlockDevice, Major: major, Minor: minor})
}

// skipOnWindows skips a test whose fake Linux host cannot be built on Windows.
func skipOnWindows(t *testing.T, reason string) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip(reason)
	}
}

// unreadable makes the in-Pod path abs unreadable for a non-root user.
func (h *testHost) unreadable(abs string) *testHost {
	return h.chmod(abs, 0)
}

// chmod changes the mode of the in-Pod path abs. Root ignores file modes, so
// the test is skipped when it runs as root.
func (h *testHost) chmod(abs string, mode os.FileMode) *testHost {
	h.t.Helper()

	if os.Geteuid() == 0 {
		h.t.Skip("root ignores file modes")
	}

	skipOnWindows(h.t, "Windows has no Unix file modes")

	full := filepath.Join(h.root, filepath.FromSlash(strings.TrimPrefix(abs, "/")))
	require.NoError(h.t, os.Chmod(full, mode))
	h.t.Cleanup(func() { _ = os.Chmod(full, 0o755) })

	return h
}

func (h *testHost) build() *Host {
	host := NewHost(WithRoot(h.root), WithEnviron(h.env), WithKernel(h.kernel))
	// NOTICE: the probes check Linux interfaces; the fake root answers them
	// on any GOOS, so the tests pretend to run on Linux.
	host.goos = "linux"

	return host
}

// run runs probe on the fake Pod.
func (h *testHost) run(probe ProbeName, opts ...ProbeOption) ProbeResult {
	h.t.Helper()

	for _, p := range NewProbes(opts...) {
		if p.Name == probe {
			return p.Run(h.t.Context(), h.build())
		}
	}

	h.t.Fatalf("no probe %s", probe)

	return ProbeResult{}
}

var errPermission = &fs.PathError{Op: "stat", Path: "fake", Err: fs.ErrPermission}
