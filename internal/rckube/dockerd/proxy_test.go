//go:build !windows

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

// NOTICE: the Docker sidecar only runs in Linux Pods, and these tests use
// Unix sockets like module_test.go, so they do not build on Windows.

package dockerd

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

// guard bounds a wait that only a regression makes long.
const guard = 5 * time.Second

// flakyListener fails its first Accept with err, then blocks every later
// Accept until it is closed, and reports each later Accept on retried.
type flakyListener struct {
	err     error
	failed  bool
	retried chan struct{}
	closed  chan struct{}
}

func newFlakyListener(err error) *flakyListener {
	return &flakyListener{err: err, retried: make(chan struct{}, 1), closed: make(chan struct{})}
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if !l.failed {
		l.failed = true

		return nil, l.err
	}

	select {
	case l.retried <- struct{}{}:
	default:
	}

	<-l.closed

	return nil, net.ErrClosed
}

func (l *flakyListener) Close() error {
	close(l.closed)

	return nil
}

func (l *flakyListener) Addr() net.Addr { return &net.UnixAddr{Name: "flaky", Net: "unix"} }

func TestAccept(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// accept returned on every Accept error. A transient error such as
	// EMFILE, when the sidecar ran out of file descriptors, ended the loop
	// for good while the public socket stayed bound, so later Docker
	// clients hung and the Module still reported Running.
	//
	// accept now retries an error with a bounded backoff and returns only
	// when ctx ends or the listener is closed.
	t.Run("retries a transient Accept error", func(t *testing.T) {
		t.Parallel()

		listener := newFlakyListener(&net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept", syscall.EMFILE)})
		m := &Module{listener: listener, logger: slog.New(slog.DiscardHandler)}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		returned := make(chan struct{})

		go func() {
			defer close(returned)

			m.accept(ctx)
		}()

		select {
		case <-listener.retried:
		case <-returned:
			t.Fatal("accept returned on a transient Accept error")
		case <-time.After(guard):
			t.Fatal("accept did not call Accept again")
		}

		cancel()
		require.NoError(t, listener.Close())
		<-returned
	})
}

// unixPair returns both ends of a connected Unix socket pair.
func unixPair(t *testing.T, dir string) (*net.UnixConn, *net.UnixConn) {
	t.Helper()

	var lc net.ListenConfig

	listener, err := lc.Listen(t.Context(), "unix", filepath.Join(dir, "pair.sock"))
	require.NoError(t, err)

	defer func() { _ = listener.Close() }()

	var dialer net.Dialer

	client, err := dialer.DialContext(t.Context(), "unix", listener.Addr().String())
	require.NoError(t, err)

	server, err := listener.Accept()
	require.NoError(t, err)

	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})

	return client.(*net.UnixConn), server.(*net.UnixConn)
}

func TestForward(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Once forward copied bytes, neither copy observed ctx. When dockerd
	// exited on shutdown, the copy from dockerd ended and half-closed the
	// client, but the copy from the client kept reading a client that
	// left its write half open. accept, and with it Serve, waited for that
	// copy past the Runner's stop timeout.
	//
	// forward now closes both connections when ctx ends.
	t.Run("returns on shutdown while the client keeps writing open", func(t *testing.T) {
		t.Parallel()

		//nolint:usetesting // macOS t.TempDir() paths can exceed the 104-byte sun_path limit.
		dir, err := os.MkdirTemp("", "rcd-*")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(dir) })

		var lc net.ListenConfig

		daemon, err := lc.Listen(t.Context(), "unix", filepath.Join(dir, "dockerd.sock"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = daemon.Close() })

		// The daemon accepts one connection and exits at once.
		go func() {
			conn, err := daemon.Accept()
			if err == nil {
				_ = conn.Close()
			}
		}()

		up := make(chan struct{})
		close(up)

		m := &Module{
			config:   podmanifest.Docker{DaemonSocket: daemon.Addr().String()},
			activate: make(chan struct{}),
			up:       up,
			ready:    guard,
			stderr:   io.Discard,
		}

		client, server := unixPair(t, dir)
		ctx, cancel := context.WithCancel(t.Context())
		returned := make(chan struct{})

		go func() {
			defer close(returned)

			m.forward(ctx, server)
		}()

		// The daemon's exit reaches the client as EOF.
		require.NoError(t, client.SetReadDeadline(time.Now().Add(guard)))

		_, err = client.Read(make([]byte, 1))
		require.ErrorIs(t, err, io.EOF)

		cancel()

		select {
		case <-returned:
		case <-time.After(guard):
			t.Fatal("forward kept copying from an open client after ctx ended")
		}
	})
}
