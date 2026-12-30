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
	"errors"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestSystemKernel(t *testing.T) {
	t.Parallel()

	kernel := systemKernel{}

	t.Run("stats a character device with its number", func(t *testing.T) {
		t.Parallel()

		// Source: https://github.com/torvalds/linux/blob/v6.12/Documentation/admin-guide/devices.txt
		// NOTICE: /dev/null is the memory device 1:3.
		node, err := kernel.Stat("/dev/null")
		require.NoError(t, err)
		assert.Equal(t, Node{Type: NodeTypeCharDevice, Major: 1, Minor: 3}, node)
	})

	t.Run("reports a missing path as not existing", func(t *testing.T) {
		t.Parallel()

		_, err := kernel.Stat(t.TempDir() + "/missing")
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("opens /dev/null read-write", func(t *testing.T) {
		t.Parallel()

		assert.NoError(t, kernel.OpenReadWrite("/dev/null"))
	})

	t.Run("reads the filesystem magic of a directory", func(t *testing.T) {
		t.Parallel()

		magic, err := kernel.FilesystemMagic("/proc")
		require.NoError(t, err)
		assert.Equal(t, int64(unix.PROC_SUPER_MAGIC), magic)
	})

	t.Run("does not answer KVM for a missing device", func(t *testing.T) {
		t.Parallel()

		_, err := kernel.KVMAPIVersion(t.TempDir() + "/kvm")
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("marks a refused operation as denied", func(t *testing.T) {
		t.Parallel()

		require.ErrorIs(t, denied(&fs.PathError{Op: "open", Path: "/dev/kvm", Err: unix.EACCES}), ErrDenied)
		assert.NotErrorIs(t, denied(&fs.PathError{Op: "open", Path: "/dev/kvm", Err: unix.ENOENT}), ErrDenied)
	})
}

// ROOT CAUSE:
//
// CreateUserNamespace ran os.Executable() with "help" in a new user namespace
// and waited for it to exit. In a test binary that child ignores "help" and
// runs the whole suite again, and a suite that runs the probe (rc-kube modules
// --probe in cmd/rc-kube) re-executes itself from every probe, so processes
// grow without bound wherever unprivileged user namespaces are allowed.
//
// The probe now kills the child as soon as it has started: a started child
// already proves that clone(CLONE_NEWUSER) and the ID maps succeeded.
func TestSystemKernelCreateUserNamespace(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "child-ran")
	t.Setenv(childMarkerVariable, marker)

	err := systemKernel{}.CreateUserNamespace(context.Background())
	if errors.Is(err, ErrDenied) {
		t.Skip("this kernel or sandbox refuses unprivileged user namespaces: " + err.Error())
	}

	require.NoError(t, err)

	assert.NoFileExists(t, marker, "the probe child is stopped before it runs this executable")
}

func TestKVMGetAPIVersion(t *testing.T) {
	t.Parallel()

	// _IO(0xAE, 0x00): direction none, size 0, type 0xAE, number 0x00.
	assert.Equal(t, 0xAE00, kvmGetAPIVersion)
}
