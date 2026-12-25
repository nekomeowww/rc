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

package deviceserver

import (
	"io"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{
		now: start,
	}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *testClock) Advance(delta time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(delta)

	return c.now
}

func startEchoUpstream(t *testing.T) string {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			wg.Go(func() {
				defer func() { _ = conn.Close() }()

				_, _ = io.Copy(conn, conn)
			})
		}
	})

	t.Cleanup(func() {
		_ = ln.Close()

		wg.Wait()
	})

	return ln.Addr().String()
}

// flakyListener fails the first Accept calls like a process that has no free
// file descriptors.
type flakyListener struct {
	net.Listener

	failures int
}

func (l *flakyListener) Accept() (net.Conn, error) {
	if l.failures > 0 {
		l.failures--

		return nil, syscall.EMFILE
	}

	return l.Listener.Accept()
}

// dialHalfClosingProxy connects a client through a proxy that has the given
// half-close idle timeout. The upstream runs serve and then closes.
func dialHalfClosingProxy(
	t *testing.T,
	idleTimeout time.Duration,
	serve func(upstream net.Conn, stop <-chan struct{}),
) (*ActivityTracker, *net.TCPConn) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	stop := make(chan struct{})

	var wg sync.WaitGroup
	wg.Go(func() {
		upstream, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}

		defer func() { _ = upstream.Close() }()

		serve(upstream, stop)
	})
	t.Cleanup(func() {
		close(stop)

		_ = ln.Close()

		wg.Wait()
	})

	tracker := NewActivityTracker()
	proxy, err := NewDisplayStreamProxy(
		"127.0.0.1:0",
		ln.Addr().String(),
		tracker,
		WithStreamProxyHalfCloseIdleTimeout(idleTimeout),
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, proxy.Close())
	})

	conn, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.Eventually(t, func() bool {
		_, _, active := tracker.Snapshot()

		return active == 1
	}, 2*time.Second, 10*time.Millisecond)

	tcpConn, ok := conn.(*net.TCPConn)
	require.True(t, ok)

	return tracker, tcpConn
}

func TestDisplayStreamProxy(t *testing.T) {
	t.Parallel()

	t.Run("validates required constructor arguments", func(t *testing.T) {
		t.Parallel()

		_, err := NewDisplayStreamProxy("127.0.0.1:0", "", NewActivityTracker())
		require.EqualError(t, err, "upstream address is required")

		_, err = NewDisplayStreamProxy("", "127.0.0.1:7380", NewActivityTracker())
		require.EqualError(t, err, "listen address or listener is required")
	})

	t.Run("tracks connect, bidirectional data, and disconnect on ActivityTracker", func(t *testing.T) {
		t.Parallel()

		upstreamAddr := startEchoUpstream(t)
		baseTime := time.Now().Add(time.Hour).UTC()
		clk := newTestClock(baseTime)
		tracker := NewActivityTracker()

		proxy, err := NewDisplayStreamProxy(
			"127.0.0.1:0",
			upstreamAddr,
			tracker,
			WithStreamProxyClock(clk.Now),
			WithStreamProxyThrottle(time.Second),
		)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conn, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 1
		}, 2*time.Second, 10*time.Millisecond, "connecting should increment ActiveStreams to 1")

		lastAct, lastStream, active := tracker.Snapshot()
		assert.Equal(t, int32(1), active)
		assert.Equal(t, baseTime, lastStream)
		assert.Equal(t, baseTime, lastAct)

		payload := []byte("display-frame-001")
		_, err = conn.Write(payload)
		require.NoError(t, err)

		got := make([]byte, len(payload))
		_, err = io.ReadFull(conn, got)
		require.NoError(t, err)
		assert.Equal(t, payload, got)

		disconnectTime := clk.Advance(15 * time.Second)

		require.NoError(t, conn.Close())

		require.Eventually(t, func() bool {
			_, _, count := tracker.Snapshot()

			return count == 0
		}, 2*time.Second, 10*time.Millisecond, "disconnecting should decrement ActiveStreams to 0")

		lastAct, lastStream, active = tracker.Snapshot()
		assert.Equal(t, int32(0), active)
		assert.Equal(t, disconnectTime, lastStream, "disconnect time should be recorded in LastStreamActivityTime")
		assert.Equal(t, disconnectTime, lastAct, "disconnect time should be recorded in LastActivityTime")
	})

	t.Run("tracks concurrent connections accurately and returns to zero on disconnect", func(t *testing.T) {
		t.Parallel()

		const clientCount = 8

		upstreamAddr := startEchoUpstream(t)
		tracker := NewActivityTracker()

		proxy, err := NewDisplayStreamProxy(
			"127.0.0.1:0",
			upstreamAddr,
			tracker,
			WithStreamProxyThrottle(50*time.Millisecond),
		)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conns := make([]net.Conn, 0, clientCount)
		for range clientCount {
			conn, dialErr := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
			require.NoError(t, dialErr)

			conns = append(conns, conn)
		}

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == clientCount
		}, 2*time.Second, 10*time.Millisecond, "all concurrent clients should be tracked")

		errCh := make(chan error, clientCount)

		var wg sync.WaitGroup
		for _, conn := range conns {
			wg.Go(func() {
				msg := []byte("ping-stream")
				_, writeErr := conn.Write(msg)
				if writeErr != nil {
					errCh <- writeErr

					return
				}

				buf := make([]byte, len(msg))
				_, readErr := io.ReadFull(conn, buf)
				if readErr != nil {
					errCh <- readErr

					return
				}

				assert.Equal(t, msg, buf)

				closeErr := conn.Close()
				if closeErr != nil {
					errCh <- closeErr
				}
			})
		}

		wg.Wait()
		close(errCh)

		for clientErr := range errCh {
			require.NoError(t, clientErr)
		}

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 0
		}, 2*time.Second, 10*time.Millisecond, "ActiveStreams should return to 0 after all clients close")
	})

	t.Run("throttles traffic timestamp refreshes and updates after interval elapses", func(t *testing.T) {
		t.Parallel()

		upstreamAddr := startEchoUpstream(t)
		baseTime := time.Now().Add(time.Hour).UTC()
		clk := newTestClock(baseTime)
		tracker := NewActivityTracker()

		proxy, err := NewDisplayStreamProxy(
			"127.0.0.1:0",
			upstreamAddr,
			tracker,
			WithStreamProxyClock(clk.Now),
			WithStreamProxyThrottle(5*time.Second),
		)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conn, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 1
		}, 2*time.Second, 10*time.Millisecond)

		// Within the 5s throttle window, traffic must not churn the tracker timestamps.
		clk.Advance(2 * time.Second)

		_, err = conn.Write([]byte("chunk-1"))
		require.NoError(t, err)

		buf := make([]byte, len("chunk-1"))
		_, err = io.ReadFull(conn, buf)
		require.NoError(t, err)
		assert.Equal(t, []byte("chunk-1"), buf)

		lastAct, lastStream, _ := tracker.Snapshot()
		assert.Equal(t, baseTime, lastStream, "traffic inside throttle interval should be throttled")
		assert.Equal(t, baseTime, lastAct)

		// Once the throttle interval elapses, traffic refreshes both timestamps.
		refreshedTime := clk.Advance(4 * time.Second)
		_, err = conn.Write([]byte("chunk-2"))
		require.NoError(t, err)

		_, err = io.ReadFull(conn, buf)
		require.NoError(t, err)
		assert.Equal(t, []byte("chunk-2"), buf)

		require.Eventually(t, func() bool {
			act, stream, _ := tracker.Snapshot()

			return act.Equal(refreshedTime) && stream.Equal(refreshedTime)
		}, 2*time.Second, 10*time.Millisecond, "traffic after throttle interval should refresh timestamps")
	})

	t.Run("preserves TCP half-close so upstream finishes response", func(t *testing.T) {
		t.Parallel()

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		var upstreamWG sync.WaitGroup
		upstreamWG.Go(func() {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}

			defer func() { _ = conn.Close() }()

			body, readErr := io.ReadAll(conn)
			if readErr != nil {
				return
			}

			_, _ = conn.Write(append([]byte("resp:"), body...))
		})
		t.Cleanup(func() {
			_ = ln.Close()

			upstreamWG.Wait()
		})

		tracker := NewActivityTracker()
		proxy, err := NewDisplayStreamProxy("127.0.0.1:0", ln.Addr().String(), tracker)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conn, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		tcpConn, ok := conn.(*net.TCPConn)
		require.True(t, ok, "expected *net.TCPConn for half-close test")

		_, err = tcpConn.Write([]byte("hello"))
		require.NoError(t, err)
		require.NoError(t, tcpConn.CloseWrite())

		resp, err := io.ReadAll(tcpConn)
		require.NoError(t, err)
		assert.Equal(t, []byte("resp:hello"), resp)

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 0
		}, 2*time.Second, 10*time.Millisecond)
	})

	// ROOT CAUSE:
	//
	// After the client closed its side, the proxy only closed the write side of
	// the upstream connection. An upstream that ignored the end of the stream and
	// sent no data kept the connection open. ActiveStreams stayed at 1, so the
	// Device never became idle.
	//
	// The remaining direction now ends after halfCloseIdleTimeout without data.
	t.Run("releases the stream when upstream stays silent after the client closes", func(t *testing.T) {
		t.Parallel()

		tracker, conn := dialHalfClosingProxy(t, 100*time.Millisecond, func(_ net.Conn, stop <-chan struct{}) {
			<-stop
		})
		require.NoError(t, conn.Close())

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 0
		}, 5*time.Second, 10*time.Millisecond)
	})

	t.Run("keeps a half-closed stream open while upstream sends data", func(t *testing.T) {
		t.Parallel()

		const frames = 10

		// The frames take longer than the idle timeout in total.
		_, conn := dialHalfClosingProxy(t, time.Second, func(upstream net.Conn, _ <-chan struct{}) {
			_, _ = io.Copy(io.Discard, upstream)

			for range frames {
				time.Sleep(150 * time.Millisecond)

				_, _ = upstream.Write([]byte("f"))
			}
		})
		require.NoError(t, conn.CloseWrite())

		got, err := io.ReadAll(conn)
		require.NoError(t, err)
		assert.Len(t, got, frames)
	})

	// ROOT CAUSE:
	//
	// The accept loop returned on any error that was not a timeout, such as
	// EMFILE. The listener stayed open, so clients connected but were never
	// served until the Device restarted.
	//
	// The loop now waits and tries again until the listener is closed.
	t.Run("keeps accepting after a temporary Accept error", func(t *testing.T) {
		t.Parallel()

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		proxy, err := NewDisplayStreamProxy(
			"",
			startEchoUpstream(t),
			NewActivityTracker(),
			WithStreamProxyListener(&flakyListener{Listener: ln, failures: 3}),
		)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conn, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))

		_, err = conn.Write([]byte("ping"))
		require.NoError(t, err)

		got := make([]byte, len("ping"))
		_, err = io.ReadFull(conn, got)
		require.NoError(t, err)
		assert.Equal(t, []byte("ping"), got)
	})

	t.Run("ignores failed upstream dials without incrementing ActiveStreams", func(t *testing.T) {
		t.Parallel()

		// Reserve and immediately close a loopback port so upstream dials fail with ECONNREFUSED.
		closedLn, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		unreachableAddr := closedLn.Addr().String()
		require.NoError(t, closedLn.Close())

		tracker := NewActivityTracker()
		proxy, err := NewDisplayStreamProxy("127.0.0.1:0", unreachableAddr, tracker)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conn, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		// Proxy closes client side once upstream dial fails.
		buf := make([]byte, 1)
		_, readErr := conn.Read(buf)
		require.Error(t, readErr)

		_, lastStream, active := tracker.Snapshot()
		assert.Equal(t, int32(0), active)
		assert.True(t, lastStream.IsZero(), "failed upstream dial must not record stream activity")
	})

	t.Run("CloseConnections drops active viewers while keeping listener open", func(t *testing.T) {
		t.Parallel()

		upstreamAddr := startEchoUpstream(t)
		tracker := NewActivityTracker()

		proxy, err := NewDisplayStreamProxy("127.0.0.1:0", upstreamAddr, tracker)
		require.NoError(t, err)
		t.Cleanup(func() {
			assert.NoError(t, proxy.Close())
		})

		conn1, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn1.Close() })

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 1
		}, 2*time.Second, 10*time.Millisecond)

		proxy.CloseConnections()

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 0
		}, 2*time.Second, 10*time.Millisecond)

		// Listener must still accept a new client after CloseConnections.
		conn2, err := net.DialTimeout("tcp", proxy.Addr().String(), 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn2.Close() })

		_, err = conn2.Write([]byte("resumed"))
		require.NoError(t, err)

		got := make([]byte, len("resumed"))
		_, err = io.ReadFull(conn2, got)
		require.NoError(t, err)
		assert.Equal(t, []byte("resumed"), got)
	})

	t.Run("Close cancels in-flight connections cleanly and releases the bound port", func(t *testing.T) {
		t.Parallel()

		// Upstream that holds connections open without closing until test cleanup.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		stopUpstream := make(chan struct{})

		var upstreamWG sync.WaitGroup
		upstreamWG.Go(func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}

				upstreamWG.Go(func() {
					defer func() { _ = conn.Close() }()

					<-stopUpstream
				})
			}
		})
		t.Cleanup(func() {
			close(stopUpstream)

			_ = ln.Close()

			upstreamWG.Wait()
		})

		tracker := NewActivityTracker()
		proxy, err := NewDisplayStreamProxy("127.0.0.1:0", ln.Addr().String(), tracker)
		require.NoError(t, err)

		listenAddr := proxy.Addr().String()

		conn, err := net.DialTimeout("tcp", listenAddr, 2*time.Second)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		require.Eventually(t, func() bool {
			_, _, active := tracker.Snapshot()

			return active == 1
		}, 2*time.Second, 10*time.Millisecond)

		closeDone := make(chan error, 1)
		go func() {
			closeDone <- proxy.Close()
		}()

		select {
		case closeErr := <-closeDone:
			require.NoError(t, closeErr)
		case <-time.After(2 * time.Second):
			t.Fatal("proxy.Close() hung with an active blocked connection")
		}

		// Calling Close a second time is idempotent.
		require.NoError(t, proxy.Close())

		_, _, active := tracker.Snapshot()
		assert.Equal(t, int32(0), active, "Close must wait for all connections to unregister")

		// Bound port must be re-bindable after Close returns. Retry, because a
		// parallel test can hold the port for a moment: its listener can get the
		// same port, and its new child process has a copy of the open sockets
		// until exec.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			rebound, listenErr := net.Listen("tcp", listenAddr)
			require.NoError(c, listenErr)
			assert.NoError(c, rebound.Close())
		}, 5*time.Second, 50*time.Millisecond)
	})
}
