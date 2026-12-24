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

// Package nettest gives tests loopback TCP addresses that stay bound for the
// whole test, so code under test can "bind", "close", and "bind again" an
// address without the port ever going back to the kernel.
//
// NOTICE: reserving a port by listening on 127.0.0.1:0, closing it, and
// binding it again races every other process and parallel test package that
// asks the kernel for an ephemeral port in between; the loser fails with
// "bind: address already in use". A Listeners value keeps each socket open
// and hands out leases instead.
package nettest

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// Ephemeral is the address code asks for when it wants any free loopback
// port. Listen serves it from the sockets queued with BindEphemeral.
const Ephemeral = "127.0.0.1:0"

// Listeners is a set of loopback sockets bound for the life of a test. Its
// Listen method has the signature of net.ListenConfig.Listen, so it can
// replace a listen hook in the code under test.
type Listeners struct {
	mu        sync.Mutex
	sockets   map[string]*socket
	ephemeral []*socket
}

// New returns an empty set whose sockets close when tb ends.
func New(tb testing.TB) *Listeners {
	tb.Helper()

	l := &Listeners{sockets: make(map[string]*socket)}
	tb.Cleanup(l.closeAll)

	return l
}

// Bind binds a loopback socket and returns its address. Listen on that
// address returns a lease on the socket.
func (l *Listeners) Bind(tb testing.TB) string {
	tb.Helper()

	return l.bind(tb).addr
}

// BindEphemeral binds a loopback socket that the next Listen on Ephemeral
// returns, and returns its address.
func (l *Listeners) BindEphemeral(tb testing.TB) string {
	tb.Helper()

	s := l.bind(tb)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.ephemeral = append(l.ephemeral, s)

	return s.addr
}

// Alias makes Listen on address return a lease on the socket bound at
// bound, for code that binds a wildcard host such as 0.0.0.0:<port>.
func (l *Listeners) Alias(address, bound string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.sockets[address] = l.sockets[bound]
}

// Listen returns a lease on the socket bound at address, or on the next
// socket queued by BindEphemeral when address is Ephemeral. Any other
// address is bound for real.
func (l *Listeners) Listen(ctx context.Context, network, address string) (net.Listener, error) {
	l.mu.Lock()

	s, ok := l.sockets[address]
	if !ok && address == Ephemeral && len(l.ephemeral) > 0 {
		s, ok = l.ephemeral[0], true
		l.ephemeral = l.ephemeral[1:]
	}

	l.mu.Unlock()

	if !ok {
		return (&net.ListenConfig{}).Listen(ctx, network, address) //nolint:wrapcheck // stands in for net.ListenConfig.Listen
	}

	return s.lease()
}

// Released reports whether every lease on address is closed: the code under
// test has given the address up.
func (l *Listeners) Released(address string) bool {
	l.mu.Lock()
	s := l.sockets[address]
	l.mu.Unlock()

	if s == nil {
		return true
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.active == nil
}

func (l *Listeners) bind(tb testing.TB) *socket {
	tb.Helper()

	raw, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", Ephemeral)
	require.NoError(tb, err)

	s := &socket{raw: raw, addr: raw.Addr().String()}
	go s.dispatch()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.sockets[s.addr] = s

	return s
}

func (l *Listeners) closeAll() {
	l.mu.Lock()
	defer l.mu.Unlock()

	// An alias closes its socket a second time, which is harmless.
	for _, s := range l.sockets {
		_ = s.raw.Close()
	}
}

// socket hands each accepted connection to its open lease. A connection
// that arrives while no lease is open is closed, as a refused connection
// would be.
type socket struct {
	raw  net.Listener
	addr string

	mu     sync.Mutex
	active *lease
}

var errLeased = errors.New("nettest: address is already leased")

func (s *socket) lease() (net.Listener, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.active != nil {
		return nil, &net.OpError{Op: "listen", Net: "tcp", Addr: s.raw.Addr(), Err: errLeased}
	}

	s.active = &lease{socket: s, conns: make(chan net.Conn), done: make(chan struct{})}

	return s.active, nil
}

func (s *socket) dispatch() {
	for {
		conn, err := s.raw.Accept()
		if err != nil {
			return
		}

		s.mu.Lock()
		active := s.active
		s.mu.Unlock()

		if active == nil {
			_ = conn.Close()

			continue
		}

		select {
		case active.conns <- conn:
		case <-active.done:
			_ = conn.Close()
		}
	}
}

type lease struct {
	socket *socket
	conns  chan net.Conn
	done   chan struct{}
	once   sync.Once
}

func (l *lease) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *lease) Close() error {
	l.once.Do(func() {
		close(l.done)

		l.socket.mu.Lock()
		defer l.socket.mu.Unlock()

		if l.socket.active == l {
			l.socket.active = nil
		}
	})

	return nil
}

func (l *lease) Addr() net.Addr {
	return l.socket.raw.Addr()
}
