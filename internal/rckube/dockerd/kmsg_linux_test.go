//go:build linux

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

package dockerd

import (
	"bytes"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module/moduletest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

type mknodCall struct {
	name string
	mode uint32
	dev  int
}

type chmodCall struct {
	name string
	mode os.FileMode
}

// fakeKmsgFS records Stat, Mknod, and Chmod calls without requiring CAP_MKNOD.
type fakeKmsgFS struct {
	mu       sync.Mutex
	exists   bool
	statErr  error
	mknodErr error
	chmodErr error
	onMknod  func()

	calls  []string
	mknods []mknodCall
	chmods []chmodCall
}

func (f *fakeKmsgFS) Stat(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, "stat:"+name)

	if f.statErr != nil {
		return &fs.PathError{
			Op:   "stat",
			Path: name,
			Err:  f.statErr,
		}
	}

	if !f.exists {
		return &fs.PathError{
			Op:   "stat",
			Path: name,
			Err:  fs.ErrNotExist,
		}
	}

	return nil
}

func (f *fakeKmsgFS) Mknod(name string, mode uint32, dev int) error {
	if f.onMknod != nil {
		f.onMknod()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, "mknod:"+name)
	f.mknods = append(f.mknods, mknodCall{
		name: name,
		mode: mode,
		dev:  dev,
	})

	if f.mknodErr != nil {
		return &os.PathError{
			Op:   "mknod",
			Path: name,
			Err:  f.mknodErr,
		}
	}

	f.exists = true

	return nil
}

func (f *fakeKmsgFS) Chmod(name string, mode os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, "chmod:"+name)
	f.chmods = append(f.chmods, chmodCall{
		name: name,
		mode: mode,
	})

	if f.chmodErr != nil {
		return &fs.PathError{
			Op:   "chmod",
			Path: name,
			Err:  f.chmodErr,
		}
	}

	return nil
}

func TestEnsureKmsg(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// In Kata Containers microVMs, the privileged Docker sidecar container's
	// /dev omits /dev/kmsg even though the guest kernel supports char device
	// 1:11. Nested Kubernetes workloads such as kind fail immediately when
	// kubelet tries to open /dev/kmsg.
	//
	// The docker Module now creates /dev/kmsg (char 1:11, 0644) before
	// starting dockerd in VM-isolated privileged mode.
	t.Run("creates char device 1:11 with 0644 and chmod when missing", func(t *testing.T) {
		t.Parallel()

		fake := &fakeKmsgFS{}

		created, err := ensureKmsg(fake)
		require.NoError(t, err)
		assert.True(t, created)

		assert.Equal(t, []string{
			"stat:/dev/kmsg",
			"mknod:/dev/kmsg",
			"chmod:/dev/kmsg",
		}, fake.calls)
		assert.Equal(t, []mknodCall{
			{
				name: "/dev/kmsg",
				mode: unix.S_IFCHR | 0o644,
				dev:  int(unix.Mkdev(1, 11)),
			},
		}, fake.mknods)
		assert.Equal(t, []chmodCall{
			{
				name: "/dev/kmsg",
				mode: 0o644,
			},
		}, fake.chmods)
	})

	t.Run("does nothing when /dev/kmsg already exists", func(t *testing.T) {
		t.Parallel()

		fake := &fakeKmsgFS{exists: true}

		created, err := ensureKmsg(fake)
		require.NoError(t, err)
		assert.False(t, created)

		assert.Equal(t, []string{"stat:/dev/kmsg"}, fake.calls)
		assert.Empty(t, fake.mknods)
		assert.Empty(t, fake.chmods)
	})

	t.Run("does nothing on rootFS when /dev/kmsg already exists", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(root, "dev"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, "dev", "kmsg"), nil, 0o600))

		created, err := ensureKmsg(newKmsgFS(root))
		require.NoError(t, err)
		assert.False(t, created)
	})

	t.Run("tolerates an EEXIST race during mknod", func(t *testing.T) {
		t.Parallel()

		fake := &fakeKmsgFS{mknodErr: unix.EEXIST}

		created, err := ensureKmsg(fake)
		require.NoError(t, err)
		assert.False(t, created)

		assert.Len(t, fake.mknods, 1)
		assert.Empty(t, fake.chmods)
	})

	t.Run("returns an error when stat fails unexpectedly", func(t *testing.T) {
		t.Parallel()

		fake := &fakeKmsgFS{statErr: unix.EACCES}

		created, err := ensureKmsg(fake)
		require.ErrorIs(t, err, unix.EACCES)
		assert.False(t, created)

		assert.Empty(t, fake.mknods)
		assert.Empty(t, fake.chmods)
	})

	t.Run("returns an error when mknod fails with EPERM", func(t *testing.T) {
		t.Parallel()

		fake := &fakeKmsgFS{mknodErr: unix.EPERM}

		created, err := ensureKmsg(fake)
		require.ErrorIs(t, err, unix.EPERM)
		assert.False(t, created)

		assert.Len(t, fake.mknods, 1)
		assert.Empty(t, fake.chmods)
	})

	t.Run("returns an error when chmod fails", func(t *testing.T) {
		t.Parallel()

		fake := &fakeKmsgFS{chmodErr: unix.EPERM}

		created, err := ensureKmsg(fake)
		require.ErrorIs(t, err, unix.EPERM)
		assert.False(t, created)

		assert.Len(t, fake.mknods, 1)
		assert.Len(t, fake.chmods, 1)
	})
}

func TestModulePrepareKmsg(t *testing.T) {
	t.Parallel()

	newTestModule := func(t *testing.T, mode runtimedef.DockerMode, kmsg kmsgFS, logs *bytes.Buffer) *Module {
		t.Helper()

		m, err := NewModule()(NewModuleParams{
			Config: &podmanifest.Docker{
				Mode:   mode,
				Socket: "/run/docker.sock",
			},
			Daemon: []string{fakeDockerdCommand},
			Logger: slog.New(slog.NewTextHandler(logs, nil)),
		})
		require.NoError(t, err)

		m.kmsg = kmsg

		return m
	}

	t.Run("logs info when /dev/kmsg is created in privileged mode", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer

		fake := &fakeKmsgFS{}
		m := newTestModule(t, runtimedef.DockerModePrivileged, fake, &logs)

		m.prepareKmsg()

		assert.Len(t, fake.mknods, 1)
		assert.Len(t, fake.chmods, 1)
		assert.Contains(t, logs.String(), "level=INFO")
		assert.Contains(t, logs.String(), "Prepared /dev/kmsg for dockerd")
	})

	t.Run("does not log when /dev/kmsg already exists", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer

		fake := &fakeKmsgFS{exists: true}
		m := newTestModule(t, runtimedef.DockerModePrivileged, fake, &logs)

		m.prepareKmsg()

		assert.Empty(t, fake.mknods)
		assert.Empty(t, logs.String())
	})

	t.Run("logs a warning on EPERM without failing", func(t *testing.T) {
		t.Parallel()

		var logs bytes.Buffer

		fake := &fakeKmsgFS{mknodErr: unix.EPERM}
		m := newTestModule(t, runtimedef.DockerModePrivileged, fake, &logs)

		m.prepareKmsg()

		assert.Len(t, fake.mknods, 1)
		assert.Contains(t, logs.String(), "level=WARN")
		assert.Contains(t, logs.String(), "Could not prepare /dev/kmsg for dockerd")
		assert.Contains(t, logs.String(), unix.EPERM.Error())
	})

	for _, mode := range []runtimedef.DockerMode{
		runtimedef.DockerModeUnprivileged,
		runtimedef.DockerModeUnsafePrivileged,
	} {
		t.Run(fmt.Sprintf("skips %s mode", mode), func(t *testing.T) {
			t.Parallel()

			var logs bytes.Buffer

			fake := &fakeKmsgFS{}
			m := newTestModule(t, mode, fake, &logs)

			m.prepareKmsg()

			assert.Empty(t, fake.calls)
			assert.Empty(t, logs.String())
		})
	}

	for _, lazy := range []bool{true, false} {
		t.Run(fmt.Sprintf("prepares /dev/kmsg before the first dockerd start with lazy %t", lazy), func(t *testing.T) {
			t.Parallel()

			p := newDockerPod(t, runtimedef.DockerModePrivileged, lazy)
			fake := &fakeKmsgFS{}

			var startsAtKmsg atomic.Int64

			startsAtKmsg.Store(-1)

			fake.onMknod = func() { startsAtKmsg.CompareAndSwap(-1, int64(len(p.pids()))) }
			p.kmsg = fake

			runner := p.runner("serve")
			start(t, runner)

			require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
			assert.Equal(t, "ping", echo(t, p.config.Socket))
			assert.Equal(t, int64(0), startsAtKmsg.Load(), "dockerd started before /dev/kmsg was prepared")
			assert.Len(t, fake.mknods, 1)
			assert.Len(t, fake.chmods, 1)
		})
	}

	t.Run("starts dockerd when preparing /dev/kmsg fails with EPERM", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		fake := &fakeKmsgFS{mknodErr: unix.EPERM}
		p.kmsg = fake

		runner := p.runner("serve")
		start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		assert.Equal(t, "ping", echo(t, p.config.Socket))
		assert.Len(t, p.pids(), 1)
		assert.Len(t, fake.mknods, 1)
	})

	for _, mode := range []runtimedef.DockerMode{
		runtimedef.DockerModeUnprivileged,
		runtimedef.DockerModeUnsafePrivileged,
	} {
		t.Run(fmt.Sprintf("does not touch /dev/kmsg during Serve in %s mode", mode), func(t *testing.T) {
			t.Parallel()

			p := newDockerPod(t, mode, false)
			if mode == runtimedef.DockerModeUnprivileged {
				p.pod.Capabilities(moduletest.DefaultCapabilities)
			}

			fake := &fakeKmsgFS{}
			p.kmsg = fake

			runner := p.runner("serve")
			start(t, runner)

			require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
			assert.Equal(t, "ping", echo(t, p.config.Socket))
			assert.Empty(t, fake.calls)
		})
	}
}
