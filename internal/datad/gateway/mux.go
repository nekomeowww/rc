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

package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/nekomeowww/rc/internal/datad/pki"
	"github.com/nekomeowww/rc/pkg/tlsmux"
)

const (
	defaultUnifiedHandshakeTimeout = 15 * time.Second
	defaultWakePollInterval        = 200 * time.Millisecond
	sshALPN                        = "ssh"
)

// UnifiedTLSServer multiplexes SSH and HTTPS (OpenSandbox execd + E2B envd) on
// a single TLS listener (for example :443) via pkg/tlsmux:
//  1. TLS ALPN ("ssh" or "rc-ssh-v1") routes immediately to SSHServer.
//  2. Otherwise, a 4-byte Peek checks for the RFC 4253 "SSH-" client banner so
//     TLS tunnels without ALPN still route to SSH.
//  3. All remaining connections are enqueued into a tlsmux.ChanListener feeding
//     the HTTP server, where Host + Path/Header routing dispatches execd vs envd.
type UnifiedTLSServer struct {
	httpHandler      http.Handler
	sshServer        *SSHServer
	handshakeTimeout time.Duration
}

// NewUnifiedTLSServer creates a single-port TLS protocol demuxer fronting both
// the HTTP Data Plane Gateway and the SSH Data Plane Gateway.
func NewUnifiedTLSServer(httpHandler http.Handler, sshServer *SSHServer) *UnifiedTLSServer {
	return &UnifiedTLSServer{
		httpHandler:      httpHandler,
		sshServer:        sshServer,
		handshakeTimeout: defaultUnifiedHandshakeTimeout,
	}
}

// Serve binds addr and serves unified TLS connections until ctx is cancelled.
func (u *UnifiedTLSServer) Serve(ctx context.Context, addr string, tlsCfg *tls.Config) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on unified tls gateway %s: %w", addr, err)
	}
	return u.ServeListener(ctx, ln, tlsCfg)
}

// ServeListener serves unified TLS connections on ln until ctx is cancelled.
func (u *UnifiedTLSServer) ServeListener(ctx context.Context, ln net.Listener, tlsCfg *tls.Config) error {
	if tlsCfg == nil {
		_ = ln.Close()
		return errors.New("tls config is required for UnifiedTLSServer")
	}
	cloned := tlsCfg.Clone()
	if cloned.MinVersion == 0 {
		cloned.MinVersion = tls.VersionTLS13
	}
	if len(cloned.NextProtos) == 0 {
		cloned.NextProtos = []string{"h2", "http/1.1", sshALPN, pki.SSHProtocolALPN}
	}

	httpLn := tlsmux.NewChanListener(ln.Addr(), 128)
	mux, err := tlsmux.New(
		cloned,
		tlsmux.WithHandshakeTimeout(u.handshakeTimeout),
		tlsmux.WithDefaultHandler(func(_ context.Context, conn net.Conn, _ tlsmux.ConnMeta) {
			if !httpLn.Enqueue(conn) {
				_ = conn.Close()
			}
		}),
	)
	if err != nil {
		_ = ln.Close()
		_ = httpLn.Close()
		return err
	}

	if u.sshServer != nil {
		sshHandler := func(connCtx context.Context, conn net.Conn, meta tlsmux.ConnMeta) {
			u.sshServer.HandleAuthenticatedTransportConn(connCtx, conn, meta.ServerName)
		}
		mux.HandleALPN(sshHandler, sshALPN, pki.SSHProtocolALPN)
		mux.Handle(tlsmux.MatchSSHPrefix(), sshHandler)
	}

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	httpServer := &http.Server{
		Handler:           u.httpHandler,
		Protocols:         protocols,
		ReadHeaderTimeout: 30 * time.Second,
	}

	httpErrCh := make(chan error, 1)
	go func() {
		srvErr := httpServer.Serve(httpLn)
		if errors.Is(srvErr, http.ErrServerClosed) || errors.Is(srvErr, net.ErrClosed) {
			srvErr = nil
		}
		httpErrCh <- srvErr
	}()

	muxErr := mux.ServeListener(ctx, ln)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	_ = httpLn.Close()

	httpErr := <-httpErrCh
	if muxErr != nil {
		return muxErr
	}
	return httpErr
}

// HostResolver maps an incoming HTTP Host header (for example
// "k7x9m2p4q1ab.example.com") to a local-cluster (namespace, workspace).
type HostResolver func(ctx context.Context, host string) (namespace, workspace string, err error)

// detectHTTPProtocol classifies a root-level Data Plane HTTP request as either
// OpenSandbox execd or E2B envd based on protocol-specific headers and paths.
func detectHTTPProtocol(r *http.Request, path string) string {
	if r.Header.Get("X-EXECD-ACCESS-TOKEN") != "" {
		return protocolExecd
	}
	if r.Header.Get("X-Access-Token") != "" || r.URL.Query().Get("signature") != "" {
		return protocolEnvd
	}
	switch {
	case path == "/ping",
		path == "/pty",
		path == "/command",
		strings.HasPrefix(path, "/command/"),
		path == "/directories",
		strings.HasPrefix(path, "/directories/"),
		strings.HasPrefix(path, "/files/"),
		(path == "/files" && r.Method == http.MethodDelete):
		return protocolExecd
	default:
		return protocolEnvd
	}
}

type readyWaiter struct {
	group singleflight.Group
}

// waitReady polls resolver with singleflight coalescing until target.Ready is
// true (and checkReady(target) is true) or timeout/ctx expires.
func (w *readyWaiter) waitReady(
	ctx context.Context,
	resolver Resolver,
	namespace string,
	name string,
	timeout time.Duration,
	checkReady func(Target) bool,
) (Target, error) {
	target, err := resolver.Resolve(ctx, namespace, name)
	if err != nil || checkReady(target) || timeout <= 0 {
		return target, err
	}

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	key := namespace + "/" + name
	ch := w.group.DoChan(key, func() (any, error) {
		ticker := time.NewTicker(defaultWakePollInterval)
		defer ticker.Stop()

		for {
			select {
			case <-waitCtx.Done():
				return target, nil
			case <-ticker.C:
				latest, resolveErr := resolver.Resolve(waitCtx, namespace, name)
				if resolveErr != nil {
					if errors.Is(resolveErr, ErrNotFound) {
						return Target{}, resolveErr
					}
					continue
				}
				target = latest
				if checkReady(latest) {
					return latest, nil
				}
			}
		}
	})

	select {
	case <-waitCtx.Done():
		return target, nil
	case res := <-ch:
		if res.Err != nil {
			return Target{}, res.Err
		}
		if resolved, ok := res.Val.(Target); ok {
			return resolved, nil
		}
		return target, nil
	}
}
