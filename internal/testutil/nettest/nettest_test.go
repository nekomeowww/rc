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

package nettest

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func echoOnce(t *testing.T, addr string) {
	t.Helper()

	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(t.Context(), "tcp", addr)
	require.NoError(t, err)

	defer func() { _ = conn.Close() }()

	_, err = conn.Write([]byte("ping"))
	require.NoError(t, err)

	got := make([]byte, 4)
	_, err = io.ReadFull(conn, got)
	require.NoError(t, err)
	assert.Equal(t, "ping", string(got))
}

func serveEcho(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}

		go func() {
			defer func() { _ = conn.Close() }()

			_, _ = io.Copy(conn, conn)
		}()
	}
}

func TestListeners(t *testing.T) {
	t.Parallel()

	t.Run("serves a lease, releases it, and leases the same address again", func(t *testing.T) {
		t.Parallel()

		listeners := New(t)
		addr := listeners.Bind(t)
		require.True(t, listeners.Released(addr))

		first, err := listeners.Listen(t.Context(), "tcp", addr)
		require.NoError(t, err)
		assert.Equal(t, addr, first.Addr().String())
		assert.False(t, listeners.Released(addr))

		_, err = listeners.Listen(t.Context(), "tcp", addr)
		require.Error(t, err, "a leased address is in use")

		go serveEcho(first)

		echoOnce(t, addr)

		require.NoError(t, first.Close())
		assert.True(t, listeners.Released(addr))

		_, err = first.Accept()
		require.ErrorIs(t, err, net.ErrClosed)

		second, err := listeners.Listen(t.Context(), "tcp", addr)
		require.NoError(t, err)

		go serveEcho(second)

		echoOnce(t, addr)
		require.NoError(t, second.Close())
	})

	t.Run("hands queued sockets to ephemeral requests in order", func(t *testing.T) {
		t.Parallel()

		listeners := New(t)
		first := listeners.BindEphemeral(t)
		second := listeners.BindEphemeral(t)

		for _, want := range []string{first, second} {
			got, err := listeners.Listen(t.Context(), "tcp", Ephemeral)
			require.NoError(t, err)
			assert.Equal(t, want, got.Addr().String())
		}
	})

	t.Run("leases an aliased address on its bound socket", func(t *testing.T) {
		t.Parallel()

		listeners := New(t)
		bound := listeners.Bind(t)
		_, port, err := net.SplitHostPort(bound)
		require.NoError(t, err)

		wildcard := net.JoinHostPort("0.0.0.0", port)
		listeners.Alias(wildcard, bound)

		listener, err := listeners.Listen(t.Context(), "tcp", wildcard)
		require.NoError(t, err)

		go serveEcho(listener)

		echoOnce(t, bound)
		require.NoError(t, listener.Close())
		assert.True(t, listeners.Released(wildcard))
	})

	t.Run("binds an unknown address for real", func(t *testing.T) {
		t.Parallel()

		listener, err := New(t).Listen(context.Background(), "tcp", Ephemeral)
		require.NoError(t, err)

		defer func() { _ = listener.Close() }()

		_, leased := listener.(*lease)
		assert.False(t, leased)
		assert.NotEqual(t, Ephemeral, listener.Addr().String())
	})
}
