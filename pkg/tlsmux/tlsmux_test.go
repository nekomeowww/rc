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

package tlsmux_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/tlsmux"
)

func generateSelfSignedCert(t *testing.T, dnsName string) (tls.Certificate, *x509.CertPool) {
	t.Helper()

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)

	keyDER, err := x509.MarshalECPrivateKey(priv)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(certPEM))

	return cert, pool
}

func TestPeekedConnReplaysPeekedBytes(t *testing.T) {
	t.Parallel()

	c1, c2 := net.Pipe()

	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})

	go func() {
		_, _ = c1.Write([]byte("SSH-2.0-OpenSSH_9.8\r\n"))
		_ = c1.Close()
	}()

	peeked := tlsmux.NewPeekedConn(c2, 16)
	prefix, err := peeked.Peek(4)
	require.NoError(t, err)
	assert.Equal(t, "SSH-", string(prefix))

	all, err := io.ReadAll(peeked)
	require.NoError(t, err)
	assert.Equal(t, "SSH-2.0-OpenSSH_9.8\r\n", string(all))
}

func TestChanListenerEnqueueAcceptAndClose(t *testing.T) {
	t.Parallel()

	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 443}
	ln := tlsmux.NewChanListener(addr, 4)
	assert.Equal(t, addr, ln.Addr())

	c1, c2 := net.Pipe()

	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})

	assert.True(t, ln.Enqueue(c2))
	accepted, err := ln.Accept()
	require.NoError(t, err)
	assert.Equal(t, c2, accepted)

	require.NoError(t, ln.Close())
	assert.False(t, ln.Enqueue(c1))
	_, err = ln.Accept()
	require.ErrorIs(t, err, net.ErrClosed)
}

func TestMuxRoutesByALPNPeekAndHTTPFallback(t *testing.T) {
	t.Parallel()

	const (
		host     = "sandbox-1.example.com"
		sshProto = "ssh"
	)

	cert, pool := generateSelfSignedCert(t, host)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	httpLn := tlsmux.NewChanListener(ln.Addr(), 32)
	httpSrv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("http:" + r.Host + r.URL.Path))
		}),
	}
	httpErrCh := make(chan error, 1)

	go func() {
		srvErr := httpSrv.Serve(httpLn)
		if srvErr == http.ErrServerClosed || errors.Is(srvErr, net.ErrClosed) {
			srvErr = nil
		}

		httpErrCh <- srvErr
	}()

	mux, err := tlsmux.New(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2", "http/1.1", sshProto},
	},
		tlsmux.WithHandshakeTimeout(2*time.Second),
		tlsmux.WithDefaultHandler(func(_ context.Context, conn net.Conn, _ tlsmux.ConnMeta) {
			if !httpLn.Enqueue(conn) {
				_ = conn.Close()
			}
		}),
	)
	require.NoError(t, err)

	echoWithTag := func(tag string) tlsmux.Handler {
		return func(_ context.Context, conn net.Conn, meta tlsmux.ConnMeta) {
			defer func() { _ = conn.Close() }()

			buf := make([]byte, 64)
			n, _ := conn.Read(buf)
			_, _ = conn.Write([]byte(tag + ":" + meta.ServerName + ":" + string(buf[:n])))
		}
	}

	mux.HandlePlaintext(tlsmux.MatchSSHPrefix(), echoWithTag("plain-ssh"))
	mux.HandleALPN(echoWithTag("alpn-ssh"), sshProto)
	mux.Handle(tlsmux.MatchSSHPrefix(), echoWithTag("peek-ssh"))

	ctx, cancel := context.WithCancel(context.Background())

	muxErrCh := make(chan error, 1)
	go func() {
		muxErrCh <- mux.ServeListener(ctx, ln)
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-muxErrCh)

		_ = httpLn.Close()
		_ = httpSrv.Close()

		require.NoError(t, <-httpErrCh)
	})

	t.Run("RoutesPlaintextSSHBeforeTLS", func(t *testing.T) {
		t.Parallel()

		conn, dialErr := net.Dial("tcp", ln.Addr().String())
		require.NoError(t, dialErr)

		defer func() { _ = conn.Close() }()

		_, writeErr := conn.Write([]byte("SSH-2.0-direct-443"))
		require.NoError(t, writeErr)

		resp, readErr := io.ReadAll(conn)
		require.NoError(t, readErr)
		assert.Equal(t, "plain-ssh::SSH-2.0-direct-443", string(resp))
	})

	t.Run("RoutesByALPNWithoutPeek", func(t *testing.T) {
		t.Parallel()

		conn, dialErr := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    pool,
			ServerName: host,
			NextProtos: []string{sshProto},
		})
		require.NoError(t, dialErr)

		defer func() { _ = conn.Close() }()

		_, writeErr := conn.Write([]byte("SSH-2.0-client"))
		require.NoError(t, writeErr)

		resp, readErr := io.ReadAll(conn)
		require.NoError(t, readErr)
		assert.Equal(t, "alpn-ssh:sandbox-1.example.com:SSH-2.0-client", string(resp))
	})

	t.Run("RoutesByPeekWhenALPNOmitted", func(t *testing.T) {
		t.Parallel()

		conn, dialErr := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    pool,
			ServerName: host,
		})
		require.NoError(t, dialErr)

		defer func() { _ = conn.Close() }()

		_, writeErr := conn.Write([]byte("SSH-2.0-no-alpn"))
		require.NoError(t, writeErr)

		resp, readErr := io.ReadAll(conn)
		require.NoError(t, readErr)
		assert.Equal(t, "peek-ssh:sandbox-1.example.com:SSH-2.0-no-alpn", string(resp))
	})

	t.Run("FallsBackToHTTPServer", func(t *testing.T) {
		t.Parallel()

		client := &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					MinVersion: tls.VersionTLS13,
					RootCAs:    pool,
					ServerName: host,
				},
				DialContext: func(dialCtx context.Context, network, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dialCtx, network, ln.Addr().String())
				},
			},
		}
		resp, getErr := client.Get("https://" + host + "/ping")
		require.NoError(t, getErr)

		defer func() { _ = resp.Body.Close() }()

		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "http:sandbox-1.example.com/ping", string(body))
	})

	t.Run("ClosesSilentSlowlorisConnectionAfterTimeout", func(t *testing.T) {
		t.Parallel()

		conn, dialErr := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    pool,
			ServerName: host,
		})
		require.NoError(t, dialErr)

		defer func() { _ = conn.Close() }()

		// Send nothing; server should close after the 2s handshake/peek deadline.
		_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
		buf := make([]byte, 8)
		_, readErr := conn.Read(buf)
		require.Error(t, readErr)
	})
}

func TestMuxWithHTTPFallbackSupportsHTTP2(t *testing.T) {
	t.Parallel()

	const host = "sandbox-h2.example.com"

	cert, pool := generateSelfSignedCert(t, host)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	mux, err := tlsmux.New(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2", "http/1.1"},
	},
		tlsmux.WithHandshakeTimeout(2*time.Second),
		tlsmux.WithHTTPFallback(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(r.Proto + ":" + r.URL.Path))
		})),
	)
	require.NoError(t, err)

	mux.HandlePlaintext(tlsmux.MatchSSHPrefix(), func(_ context.Context, conn net.Conn, _ tlsmux.ConnMeta) {
		_ = conn.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- mux.ServeListener(ctx, ln)
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-errCh)
	})

	client := &http.Client{
		Transport: &http.Transport{
			ForceAttemptHTTP2: true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS13,
				RootCAs:    pool,
				ServerName: host,
			},
			DialContext: func(dialCtx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dialCtx, network, ln.Addr().String())
			},
		},
	}

	resp, err := client.Get("https://" + host + "/healthz")
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, 2, resp.ProtoMajor)
	assert.Equal(t, "HTTP/2.0:/healthz", string(body))
}

// failingListener fails every Accept, as a listener does after the process
// runs out of file descriptors, until it is closed.
type failingListener struct {
	mu      sync.Mutex
	closed  bool
	accepts atomic.Int64
}

func (l *failingListener) Accept() (net.Conn, error) {
	l.accepts.Add(1)

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return nil, net.ErrClosed
	}

	return nil, errors.New("accept tcp: too many open files")
}

func (l *failingListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.closed = true

	return nil
}

func (l *failingListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

func TestMuxServeListener(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// Mux.ServeListener retried a failed Accept at once with no delay and no
	// report, so an Accept error that persists, such as EMFILE, spun one CPU
	// core and the caller never saw the error.
	//
	// The loop now reports the error through WithAcceptErrorHandler and waits
	// with a doubling delay, as net/http.Server does, before it calls Accept
	// again.
	t.Run("backs off and reports while Accept keeps failing", func(t *testing.T) {
		t.Parallel()

		var (
			reported  atomic.Int64
			lastErr   atomic.Value
			lastRetry atomic.Int64
		)

		mux, err := tlsmux.New(&tls.Config{}, tlsmux.WithAcceptErrorHandler(func(err error, retryIn time.Duration) {
			lastErr.Store(err)
			lastRetry.Store(int64(retryIn))
			reported.Add(1)
		}))
		require.NoError(t, err)

		ln := &failingListener{}

		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()

		require.NoError(t, mux.ServeListener(ctx, ln))
		assert.Less(t, ln.accepts.Load(), int64(50), "Accept must not be retried in a tight loop")
		assert.Positive(t, reported.Load())
		assert.NotNil(t, lastErr.Load())
		assert.Positive(t, lastRetry.Load())
	})
}
