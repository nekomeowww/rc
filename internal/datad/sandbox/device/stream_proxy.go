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

package device

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	defaultStreamActivityThrottle = 2 * time.Second
	defaultStreamDialTimeout      = 5 * time.Second

	// acceptRetryDelay is the wait after a failed Accept call.
	acceptRetryDelay = 100 * time.Millisecond
)

type displayStreamProxyOptions struct {
	listener    net.Listener
	throttle    time.Duration
	throttleSet bool
	dialTimeout time.Duration
	now         func() time.Time
}

// DisplayStreamProxyOption configures NewDisplayStreamProxy.
type DisplayStreamProxyOption func(*displayStreamProxyOptions)

// WithStreamProxyListener supplies a pre-bound listener for the proxy.
// The proxy takes ownership of closing the listener on Close.
func WithStreamProxyListener(ln net.Listener) DisplayStreamProxyOption {
	return func(o *displayStreamProxyOptions) {
		o.listener = ln
	}
}

// WithStreamProxyThrottle configures the minimum interval between per-direction
// traffic activity refreshes on ActivityTracker. Pass 0 to disable throttling.
func WithStreamProxyThrottle(interval time.Duration) DisplayStreamProxyOption {
	return func(o *displayStreamProxyOptions) {
		o.throttle = max(interval, 0)
		o.throttleSet = true
	}
}

// WithStreamProxyClock overrides the clock used for activity timestamps.
func WithStreamProxyClock(now func() time.Time) DisplayStreamProxyOption {
	return func(o *displayStreamProxyOptions) {
		o.now = now
	}
}

// WithStreamProxyDialTimeout overrides the TCP dial timeout to the upstream
// display server.
func WithStreamProxyDialTimeout(timeout time.Duration) DisplayStreamProxyOption {
	return func(o *displayStreamProxyOptions) {
		o.dialTimeout = timeout
	}
}

type proxiedConn struct {
	client   net.Conn
	upstream net.Conn
}

func (c *proxiedConn) close() {
	_ = c.client.Close()
	_ = c.upstream.Close()
}

// DisplayStreamProxy transparently proxies TCP connections from an externally
// exposed display port to a loopback display server while reporting active
// stream counts and throttled traffic timestamps to ActivityTracker.
type DisplayStreamProxy struct {
	listener     net.Listener
	upstreamAddr string
	tracker      *ActivityTracker
	throttle     time.Duration
	dialTimeout  time.Duration
	now          func() time.Time

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	closed    bool
	conns     map[*proxiedConn]struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewDisplayStreamProxy binds listenAddr (unless WithStreamProxyListener is
// provided) and starts forwarding TCP connections to upstreamAddr.
func NewDisplayStreamProxy(
	listenAddr string,
	upstreamAddr string,
	tracker *ActivityTracker,
	opts ...DisplayStreamProxyOption,
) (*DisplayStreamProxy, error) {
	upstreamAddr = strings.TrimSpace(upstreamAddr)
	if upstreamAddr == "" {
		return nil, errors.New("upstream address is required")
	}

	var cfg displayStreamProxyOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	listener := cfg.listener
	if listener == nil {
		listenAddr = strings.TrimSpace(listenAddr)
		if listenAddr == "" {
			return nil, errors.New("listen address or listener is required")
		}

		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", listenAddr)
		if err != nil {
			return nil, fmt.Errorf("listen display stream proxy %s: %w", listenAddr, err)
		}

		listener = ln
	}

	throttle := defaultStreamActivityThrottle
	if cfg.throttleSet {
		throttle = cfg.throttle
	}

	dialTimeout := cfg.dialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultStreamDialTimeout
	}

	nowFn := cfg.now
	if nowFn == nil {
		nowFn = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())

	proxy := &DisplayStreamProxy{
		listener:     listener,
		upstreamAddr: upstreamAddr,
		tracker:      tracker,
		throttle:     throttle,
		dialTimeout:  dialTimeout,
		now:          nowFn,
		ctx:          ctx,
		cancel:       cancel,
		conns:        make(map[*proxiedConn]struct{}),
	}

	proxy.wg.Go(proxy.acceptLoop)

	return proxy, nil
}

// Addr returns the listener's network address.
func (p *DisplayStreamProxy) Addr() net.Addr {
	return p.listener.Addr()
}

// ActiveConnections returns the number of currently active proxied connections.
func (p *DisplayStreamProxy) ActiveConnections() int32 {
	p.mu.Lock()
	defer p.mu.Unlock()

	return int32(len(p.conns))
}

// CloseConnections closes all currently active proxied connections while
// keeping the listener open for future connections.
func (p *DisplayStreamProxy) CloseConnections() {
	p.mu.Lock()

	active := make([]*proxiedConn, 0, len(p.conns))
	for pair := range p.conns {
		active = append(active, pair)
	}
	p.mu.Unlock()

	for _, pair := range active {
		pair.close()
	}
}

// Close stops accepting new connections, closes all active proxied connections,
// and waits for all proxy goroutines to exit. Safe to call multiple times.
func (p *DisplayStreamProxy) Close() error {
	var closeErr error

	p.closeOnce.Do(func() {
		p.cancel()

		p.mu.Lock()
		p.closed = true

		active := make([]*proxiedConn, 0, len(p.conns))
		for pair := range p.conns {
			active = append(active, pair)
		}
		p.mu.Unlock()

		err := p.listener.Close()
		if err != nil && !errors.Is(err, net.ErrClosed) {
			closeErr = fmt.Errorf("close display stream proxy listener: %w", err)
		}

		for _, pair := range active {
			pair.close()
		}

		p.wg.Wait()
	})

	return closeErr
}

func (p *DisplayStreamProxy) acceptLoop() {
	for {
		conn, err := p.listener.Accept()
		if err != nil {
			// Until Close, the listener stays open. Errors such as EMFILE end when
			// other connections close, so stopping here would leave new clients
			// connected but never served.
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(acceptRetryDelay):
				continue
			}
		}

		p.wg.Go(func() {
			p.handleConn(conn)
		})
	}
}

func (p *DisplayStreamProxy) handleConn(clientConn net.Conn) {
	defer func() {
		_ = clientConn.Close()
	}()

	dialer := net.Dialer{
		Timeout: p.dialTimeout,
	}

	upstreamConn, err := dialer.DialContext(p.ctx, "tcp", p.upstreamAddr)
	if err != nil {
		return
	}

	defer func() {
		_ = upstreamConn.Close()
	}()

	pair := &proxiedConn{
		client:   clientConn,
		upstream: upstreamConn,
	}

	connectTime, registered := p.registerConn(pair)
	if !registered {
		return
	}

	defer p.unregisterConn(pair)

	p.relay(clientConn, upstreamConn, connectTime)
}

func (p *DisplayStreamProxy) registerConn(pair *proxiedConn) (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return time.Time{}, false
	}

	p.conns[pair] = struct{}{}

	now := p.now()
	if p.tracker != nil {
		p.tracker.SetActiveStreams(int32(len(p.conns)), now)
	}

	return now, true
}

func (p *DisplayStreamProxy) unregisterConn(pair *proxiedConn) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.conns[pair]; !exists {
		return
	}

	delete(p.conns, pair)

	if p.tracker != nil {
		now := p.now()
		p.tracker.TouchStream(now)
		p.tracker.SetActiveStreams(int32(len(p.conns)), now)
	}
}

func (p *DisplayStreamProxy) relay(clientConn, upstreamConn net.Conn, connectTime time.Time) {
	var wg sync.WaitGroup

	wg.Go(func() {
		p.copyDirection(upstreamConn, clientConn, connectTime)
	})
	wg.Go(func() {
		p.copyDirection(clientConn, upstreamConn, connectTime)
	})
	wg.Wait()
}

func (p *DisplayStreamProxy) copyDirection(dst, src net.Conn, connectTime time.Time) {
	reader := &activityReader{
		r:        src,
		interval: p.throttle,
		now:      p.now,
		last:     connectTime,
		onTouch: func(now time.Time) {
			if p.tracker != nil {
				p.tracker.TouchStream(now)
			}
		},
	}

	_, err := io.Copy(dst, reader)
	if err != nil {
		_ = dst.Close()
		_ = src.Close()

		return
	}

	closeWriteOrClose(dst)
}

func closeWriteOrClose(conn net.Conn) {
	if halfCloser, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = halfCloser.CloseWrite()

		return
	}

	_ = conn.Close()
}

type activityReader struct {
	r        io.Reader
	interval time.Duration
	now      func() time.Time
	last     time.Time
	onTouch  func(time.Time)
}

func (a *activityReader) Read(buf []byte) (int, error) {
	n, err := a.r.Read(buf)
	if n > 0 && a.onTouch != nil {
		now := a.now()
		if a.interval <= 0 || a.last.IsZero() || now.Sub(a.last) >= a.interval {
			a.last = now
			a.onTouch(now)
		}
	}

	return n, err //nolint:wrapcheck // io.Reader.Read must preserve io.EOF unwrapped for io.Copy
}
