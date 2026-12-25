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
	"log/slog"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
