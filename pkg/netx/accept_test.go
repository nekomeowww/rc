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

package netx_test

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/netx"
)

// flakyListener fails the first failures calls to Accept, then returns
// conn, and returns net.ErrClosed once closed.
type flakyListener struct {
	mu       sync.Mutex
	failures int
	conn     net.Conn
	closed   bool
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	switch {
	case l.closed:
		return nil, net.ErrClosed
	case l.failures > 0:
		l.failures--
		return nil, errors.New("accept tcp: too many open files")
	default:
		return l.conn, nil
	}
}

func (l *flakyListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.closed = true

	return nil
}

func (l *flakyListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

func TestAccept(t *testing.T) {
	t.Parallel()

	t.Run("retries with doubling delays until a connection arrives", func(t *testing.T) {
		t.Parallel()

		server, client := net.Pipe()
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()

		ln := &flakyListener{failures: 3, conn: server}

		var (
			errs   []error
			delays []time.Duration
		)

		conn, err := netx.Accept(t.Context(), ln, func(err error, retryIn time.Duration) {
			errs = append(errs, err)
			delays = append(delays, retryIn)
		})
		require.NoError(t, err)
		require.Len(t, errs, 3)
		require.EqualError(t, errs[0], "accept tcp: too many open files")
		assert.Same(t, server, conn)
		assert.Equal(t, []time.Duration{
			5 * time.Millisecond,
			10 * time.Millisecond,
			20 * time.Millisecond,
		}, delays)
	})

	t.Run("returns net.ErrClosed for a closed listener", func(t *testing.T) {
		t.Parallel()

		ln := &flakyListener{closed: true}

		_, err := netx.Accept(t.Context(), ln, nil)
		require.ErrorIs(t, err, net.ErrClosed)
	})

	t.Run("returns the context error during a delay", func(t *testing.T) {
		t.Parallel()

		ln := &flakyListener{failures: 1 << 30}

		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()

		_, err := netx.Accept(ctx, ln, nil)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})
}
