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
	"time"

	"github.com/nekomeowww/rc/pkg/sshproto"
	"github.com/nekomeowww/rc/pkg/tlsmux"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	defaultUnifiedHandshakeTimeout = 15 * time.Second
	defaultWakePollInterval        = 200 * time.Millisecond
	http11ALPN                     = "http/1.1"
	sshALPN                        = "ssh"
)

// UnifiedTLSServer multiplexes SSH and HTTPS (OpenSandbox execd + E2B envd) on
// a single listener (for example :443) via pkg/tlsmux:
//  1. Pre-TLS 4-byte Peek checks for the RFC 4253 "SSH-" client banner so
//     direct `ssh -p 443` clients connect without ProxyCommand.
//  2. TLS ALPN ("ssh" or "rc-ssh-v1") routes immediately to SSHServer.
//  3. Otherwise, a post-TLS 4-byte Peek checks for "SSH-" so TLS tunnels
//     without ALPN still route to SSH.
//  4. All remaining TLS connections fall back to the HTTP server, where Host +
//     Path/Header heuristics dispatch execd vs envd.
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
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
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
	if len(cloned.NextProtos) == 0 {
		cloned.NextProtos = []string{"h2", http11ALPN, sshALPN, sshproto.ProtocolALPN}
	}

	mux, err := tlsmux.New(
		cloned,
		tlsmux.WithHandshakeTimeout(u.handshakeTimeout),
		tlsmux.WithHTTPFallback(u.httpHandler),
		tlsmux.WithAcceptErrorHandler(func(err error, retryIn time.Duration) {
			ctrl.Log.WithName("data-plane-gateway").Error(err, "Could not accept a unified TLS connection", "retryIn", retryIn)
		}),
	)
	if err != nil {
		_ = ln.Close()
		return err
	}

	if u.sshServer != nil {
		sshHandler := func(connCtx context.Context, conn net.Conn, meta tlsmux.ConnMeta) {
			u.sshServer.HandleAuthenticatedTransportConn(connCtx, conn, meta.ServerName)
		}
		mux.HandlePlaintext(tlsmux.MatchSSHPrefix(), sshHandler)
		mux.HandleALPN(sshHandler, sshALPN, sshproto.ProtocolALPN)
		mux.Handle(tlsmux.MatchSSHPrefix(), sshHandler)
	}

	return mux.ServeListener(ctx, ln)
}

// HostResolver maps an incoming HTTP Host header (for example
// "k7x9m2p4q1ab.example.com") to a local-cluster (namespace, workspace).
type HostResolver func(ctx context.Context, host string) (namespace, workspace string, err error)
