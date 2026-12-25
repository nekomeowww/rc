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
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// listenSocket binds the public Docker socket of lazy mode, owned by group
// and writable by it.
func listenSocket(ctx context.Context, path string, group int64) (net.Listener, error) {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return nil, fmt.Errorf("create socket directory: %w", err)
	}

	_ = os.Remove(path)

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen on %s: %w", path, err)
	}

	// Best effort when tests run as non-root; root in the Docker sidecar
	// always succeeds, so the agent user can reach the socket.
	err = os.Chown(path, -1, int(group))
	if err != nil && os.Geteuid() == 0 {
		_ = listener.Close()

		return nil, fmt.Errorf("chown %s to group %d: %w", path, group, err)
	}

	err = os.Chmod(path, 0o660)
	if err != nil {
		_ = listener.Close()

		return nil, fmt.Errorf("chmod %s: %w", path, err)
	}

	return listener, nil
}

// Bounds of the wait before accept calls Accept again after an error.
//
// Source: https://github.com/golang/go/blob/go1.27.5/src/net/http/server.go#L3574-L3594
// NOTICE: the same backoff as net/http.Server.Serve, which retries
// temporary Accept errors such as EMFILE from 5ms, doubling up to 1s.
const (
	minAcceptRetry = 5 * time.Millisecond
	maxAcceptRetry = time.Second
)

// accept serves client connections of lazy mode until ctx ends or the
// listener closes. Any other Accept error, such as EMFILE when the sidecar
// runs out of file descriptors, is logged and retried with a bounded
// backoff, so the public socket keeps serving once it clears.
func (m *Module) accept(ctx context.Context) {
	var handlers sync.WaitGroup
	defer handlers.Wait()

	var retry time.Duration

	for {
		conn, err := m.listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}

			retry = min(max(2*retry, minAcceptRetry), maxAcceptRetry)
			m.logger.Error("Could not accept a Docker client connection", "error", err, "retryIn", retry)

			select {
			case <-time.After(retry):
			case <-ctx.Done():
				return
			}

			continue
		}

		retry = 0

		handlers.Go(func() { m.forward(ctx, conn) })
	}
}

// forward starts dockerd on the first connection, waits until it serves,
// and copies bytes between the client and dockerd until both directions end
// or ctx ends. A client that arrives while dockerd is down waits up to the
// ready timeout.
func (m *Module) forward(ctx context.Context, client net.Conn) {
	defer func() { _ = client.Close() }()

	m.activateOnce.Do(func() { close(m.activate) })

	waitCtx, cancel := context.WithTimeout(ctx, m.ready)
	defer cancel()

	select {
	case <-m.upChannel():
	case <-waitCtx.Done():
		_, _ = fmt.Fprintf(m.stderr, "rc-kube docker: dockerd is not serving; closed a client connection\n")

		return
	}

	var dialer net.Dialer

	upstream, err := dialer.DialContext(ctx, "unix", m.config.DaemonSocket)
	if err != nil {
		_, _ = fmt.Fprintf(m.stderr, "rc-kube docker: dial %s: %v\n", m.config.DaemonSocket, err)

		return
	}

	defer func() { _ = upstream.Close() }()

	// Neither copy observes ctx, and a client may keep its write half open
	// after dockerd exits, so shutdown closes both ends.
	stop := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = upstream.Close()
	})
	defer stop()

	proxyUnixPair(client, upstream)
}

// proxyUnixPair copies bytes both ways between two Unix sockets. CloseWrite
// on EOF passes half-closed streams on, which Docker's HTTP connection
// hijacking needs (`docker exec -it`, `docker attach`, `docker build`).
func proxyUnixPair(a, b net.Conn) {
	var wg sync.WaitGroup

	copyTo := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)

		if uc, ok := dst.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
	}

	wg.Go(func() { copyTo(b, a) })
	wg.Go(func() { copyTo(a, b) })

	wg.Wait()
}
