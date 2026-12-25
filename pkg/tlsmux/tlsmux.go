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

// Package tlsmux provides a zero-dependency TLS protocol demultiplexer built on
// Go's standard library. It terminates TLS, inspects negotiated ALPN and SNI,
// optionally peeks initial plaintext bytes without consuming them, and
// dispatches connections to protocol-specific handlers or channel-backed
// net.Listeners (such as http.Server or an SSH server).
package tlsmux

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nekomeowww/rc/pkg/netx"
)

const (
	defaultHandshakeTimeout = 15 * time.Second
	defaultPeekBytes        = 4
	defaultChanBacklog      = 128
)

var sshBannerPrefix = []byte("SSH-")

// PeekedConn wraps a net.Conn whose initial bytes were inspected via a
// bufio.Reader so downstream protocol handlers read the complete, unmodified
// byte stream.
type PeekedConn struct {
	net.Conn

	reader *bufio.Reader
}

// NewPeekedConn wraps conn with a buffered reader sized to at least bufSize
// bytes.
func NewPeekedConn(conn net.Conn, bufSize int) *PeekedConn {
	if bufSize < 16 {
		bufSize = 16
	}

	return &PeekedConn{
		Conn:   conn,
		reader: bufio.NewReaderSize(conn, bufSize),
	}
}

// Peek returns the next n bytes without advancing the reader.
func (c *PeekedConn) Peek(n int) ([]byte, error) {
	return c.reader.Peek(n) //nolint:wrapcheck // preserve io.EOF and bufio.Reader errors
}

// Read reads from the buffered reader, replaying any previously peeked bytes
// before reading directly from the underlying net.Conn.
func (c *PeekedConn) Read(p []byte) (int, error) {
	return c.reader.Read(p) //nolint:wrapcheck // preserve io.EOF on net.Conn.Read
}

// ChanListener is an in-memory net.Listener that accepts connections enqueued
// by a multiplexer, allowing standard Go servers (such as http.Server or
// grpc.Server) to serve demuxed connections.
type ChanListener struct {
	addr   net.Addr
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

// NewChanListener creates a ChanListener advertising addr with the given queue
// capacity (defaults to 128 when backlog <= 0).
func NewChanListener(addr net.Addr, backlog int) *ChanListener {
	if backlog <= 0 {
		backlog = defaultChanBacklog
	}

	return &ChanListener{
		addr:   addr,
		conns:  make(chan net.Conn, backlog),
		closed: make(chan struct{}),
	}
}

// Accept waits for and returns the next enqueued connection, or net.ErrClosed
// once Close has been called.
func (l *ChanListener) Accept() (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	default:
	}

	select {
	case <-l.closed:
		return nil, net.ErrClosed
	case conn := <-l.conns:
		return conn, nil
	}
}

// Close stops accepting new connections and unblocks any waiting Accept calls.
func (l *ChanListener) Close() error {
	l.once.Do(func() {
		close(l.closed)
	})

	return nil
}

// Addr returns the listener's network address.
func (l *ChanListener) Addr() net.Addr {
	return l.addr
}

// Enqueue delivers conn to Accept. It returns false if the listener is already
// closed.
func (l *ChanListener) Enqueue(conn net.Conn) bool {
	select {
	case <-l.closed:
		return false
	default:
	}

	select {
	case <-l.closed:
		return false
	case l.conns <- conn:
		return true
	}
}

// ConnMeta describes the TLS handshake metadata and peeked plaintext prefix
// extracted for an accepted connection.
type ConnMeta struct {
	ServerName string
	ALPN       string
	Prefix     []byte
}

// Matcher reports whether a connection's metadata matches a route.
type Matcher func(meta ConnMeta) bool

// Handler handles a matched connection. Ownership of conn transfers to Handler
// (the handler is responsible for closing conn).
type Handler func(ctx context.Context, conn net.Conn, meta ConnMeta)

// MatchALPN matches connections whose negotiated TLS ALPN equals any of protos.
func MatchALPN(protos ...string) Matcher {
	allowed := slices.Clone(protos)

	return func(meta ConnMeta) bool {
		return slices.Contains(allowed, meta.ALPN)
	}
}

// MatchPrefix matches connections whose peeked plaintext begins with prefix.
func MatchPrefix(prefix []byte) Matcher {
	want := bytes.Clone(prefix)

	return func(meta ConnMeta) bool {
		return len(want) > 0 && bytes.HasPrefix(meta.Prefix, want)
	}
}

// MatchSSHPrefix matches connections whose peeked plaintext begins with the
// RFC 4253 "SSH-" client banner.
func MatchSSHPrefix() Matcher {
	return MatchPrefix(sshBannerPrefix)
}

// MatchAny returns true if any of the given matchers returns true.
func MatchAny(matchers ...Matcher) Matcher {
	list := slices.Clone(matchers)

	return func(meta ConnMeta) bool {
		for _, m := range list {
			if m != nil && m(meta) {
				return true
			}
		}

		return false
	}
}

type route struct {
	alpnOnly bool
	match    Matcher
	handler  Handler
}

// Option configures a Mux.
type Option func(*Mux)

// WithHandshakeTimeout sets the deadline covering TLS handshake and initial
// byte peeking (defaults to 15s).
func WithHandshakeTimeout(d time.Duration) Option {
	return func(m *Mux) {
		if d > 0 {
			m.handshakeTimeout = d
		}
	}
}

// WithPeekBytes sets how many plaintext bytes are peeked after TLS termination
// when no ALPN-only route matched (defaults to 4).
func WithPeekBytes(n int) Option {
	return func(m *Mux) {
		if n > 0 {
			m.peekBytes = n
		}
	}
}

// WithDefaultHandler registers a fallback handler invoked when no registered
// route matches. When unset, unmatched connections are closed.
func WithDefaultHandler(h Handler) Option {
	return func(m *Mux) {
		m.defaultHandler = h
	}
}

// WithAcceptErrorHandler sets a function that ServeListener calls with each
// Accept error other than a closed listener, and the delay before it calls
// Accept again. Without it, such errors are retried without a report.
func WithAcceptErrorHandler(handler func(err error, retryIn time.Duration)) Option {
	return func(m *Mux) {
		m.acceptErrorHandler = handler
	}
}

// WithHTTPFallback serves unmatched TLS connections with an internal
// http.Server (HTTP/1.1 + HTTP/2) backed by a ChanListener and gracefully
// shuts it down when ServeListener exits.
func WithHTTPFallback(handler http.Handler) Option {
	return func(m *Mux) {
		m.httpFallback = handler
	}
}

// Mux terminates TLS on a single listener and dispatches connections by
// optional pre-TLS plaintext prefix, negotiated ALPN, and/or post-TLS peeked
// plaintext prefix.
type Mux struct {
	tlsConfig          *tls.Config
	acceptErrorHandler func(err error, retryIn time.Duration)
	handshakeTimeout   time.Duration
	peekBytes          int
	plaintextRoutes    []route
	routes             []route
	defaultHandler     Handler
	httpFallback       http.Handler
}

// New creates a TLS protocol demultiplexer using a defensive clone of tlsCfg.
func New(tlsCfg *tls.Config, opts ...Option) (*Mux, error) {
	if tlsCfg == nil {
		return nil, errors.New("tls config is required")
	}

	m := &Mux{
		tlsConfig:        tlsCfg.Clone(),
		handshakeTimeout: defaultHandshakeTimeout,
		peekBytes:        defaultPeekBytes,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}

	return m, nil
}

// HandlePlaintext registers a pre-TLS route evaluated against the initial raw
// TCP bytes before performing a TLS handshake (for example, routing direct
// "SSH-" clients on port 443 alongside TLS/HTTPS). Routes are checked in
// registration order.
func (m *Mux) HandlePlaintext(match Matcher, handler Handler) {
	if match == nil || handler == nil {
		return
	}

	m.plaintextRoutes = append(m.plaintextRoutes, route{
		match:   match,
		handler: handler,
	})
}

// HandleALPN registers a fast-path route matched solely on negotiated TLS ALPN,
// avoiding any plaintext peek wait.
func (m *Mux) HandleALPN(handler Handler, protos ...string) {
	if handler == nil || len(protos) == 0 {
		return
	}

	m.routes = append(m.routes, route{
		alpnOnly: true,
		match:    MatchALPN(protos...),
		handler:  handler,
	})
}

// Handle registers a route evaluated after TLS handshake and plaintext peeking.
// Routes are checked in registration order.
func (m *Mux) Handle(match Matcher, handler Handler) {
	if match == nil || handler == nil {
		return
	}

	m.routes = append(m.routes, route{
		match:   match,
		handler: handler,
	})
}

// Serve binds addr and serves connections until ctx is cancelled.
func (m *Mux) Serve(ctx context.Context, addr string) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}

	return m.ServeListener(ctx, ln)
}

// ServeListener serves connections on ln until ctx is cancelled, waiting for
// all active handler goroutines to return before exiting.
func (m *Mux) ServeListener(ctx context.Context, ln net.Listener) error {
	serveCtx, serveCancel := context.WithCancel(ctx)
	defer serveCancel()

	var (
		httpLn     *ChanListener
		httpServer *http.Server
		httpErrCh  chan error
	)

	if m.httpFallback != nil && m.defaultHandler == nil {
		httpLn = NewChanListener(ln.Addr(), defaultChanBacklog)
		httpDeliver := func(_ context.Context, conn net.Conn, _ ConnMeta) {
			if !httpLn.Enqueue(conn) {
				_ = conn.Close()
			}
		}
		m.defaultHandler = httpDeliver
		// NOTICE: net/http.Server only enables HTTP/2 (via TLSNextProto["h2"])
		// when the accepted net.Conn is a bare *tls.Conn. Wrapping it in
		// *PeekedConn causes http.Server to silently fall back to HTTP/1.1 even
		// after TLS ALPN negotiated "h2", breaking HTTP/2 clients and reverse
		// proxies (for example Cloudflare 520 errors). Fast-pathing "h2" and
		// "http/1.1" through HandleALPN delivers the raw *tls.Conn directly.
		m.HandleALPN(httpDeliver, "h2", "http/1.1")

		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)
		httpServer = &http.Server{
			Handler:           m.httpFallback,
			Protocols:         protocols,
			ReadHeaderTimeout: 30 * time.Second,
		}
		httpErrCh = make(chan error, 1)

		go func() {
			srvErr := httpServer.Serve(httpLn)
			if errors.Is(srvErr, http.ErrServerClosed) || errors.Is(srvErr, net.ErrClosed) {
				srvErr = nil
			}

			httpErrCh <- srvErr
		}()
	}

	go func() {
		<-serveCtx.Done()

		_ = ln.Close()
	}()

	var (
		wg      sync.WaitGroup
		backoff netx.AcceptBackoff
	)

	for {
		rawConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}

			retry := backoff.Next()
			if m.acceptErrorHandler != nil {
				m.acceptErrorHandler(err, retry)
			}

			if !netx.Sleep(serveCtx, retry) {
				break
			}

			continue
		}

		backoff.Reset()

		wg.Go(func() {
			m.dispatch(serveCtx, rawConn)
		})
	}

	serveCancel()
	wg.Wait()

	if httpServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_ = httpServer.Shutdown(shutdownCtx)
		_ = httpLn.Close()

		return <-httpErrCh
	}

	return nil
}

func (m *Mux) dispatch(ctx context.Context, rawConn net.Conn) {
	deadline := time.Now().Add(m.handshakeTimeout)
	if len(m.plaintextRoutes) > 0 {
		err := rawConn.SetDeadline(deadline)
		if err != nil {
			_ = rawConn.Close()
			return
		}

		rawPeeked := NewPeekedConn(rawConn, max(m.peekBytes, 4096))

		prefix, peekErr := rawPeeked.Peek(m.peekBytes)

		if peekErr != nil && len(prefix) == 0 {
			_ = rawPeeked.Close()
			return
		}

		meta := ConnMeta{
			Prefix: bytes.Clone(prefix),
		}
		for _, r := range m.plaintextRoutes {
			if r.match(meta) {
				_ = rawConn.SetDeadline(time.Time{})

				r.handler(ctx, rawPeeked, meta)

				return
			}
		}

		rawConn = rawPeeked
	}

	tlsConn := tls.Server(rawConn, m.tlsConfig)

	err := tlsConn.SetDeadline(deadline)
	if err != nil {
		_ = tlsConn.Close()
		return
	}

	err = tlsConn.HandshakeContext(ctx)
	if err != nil {
		_ = tlsConn.Close()
		return
	}

	state := tlsConn.ConnectionState()
	meta := ConnMeta{
		ServerName: strings.TrimSpace(state.ServerName),
		ALPN:       state.NegotiatedProtocol,
	}

	// Fast path: check ALPN-only routes before reading any application bytes.
	for _, r := range m.routes {
		if r.alpnOnly && r.match(meta) {
			_ = tlsConn.SetDeadline(time.Time{})
			r.handler(ctx, tlsConn, meta)

			return
		}
	}

	peeked := NewPeekedConn(tlsConn, max(m.peekBytes, 16))
	prefix, peekErr := peeked.Peek(m.peekBytes)

	_ = tlsConn.SetDeadline(time.Time{})

	if peekErr != nil && len(prefix) == 0 {
		_ = tlsConn.Close()
		return
	}

	meta.Prefix = bytes.Clone(prefix)

	for _, r := range m.routes {
		if !r.alpnOnly && r.match(meta) {
			r.handler(ctx, peeked, meta)
			return
		}
	}

	if m.defaultHandler != nil {
		m.defaultHandler(ctx, peeked, meta)
		return
	}

	_ = peeked.Close()
}
