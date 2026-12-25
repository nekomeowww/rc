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

// Package sandbox provides shared server hosting, middleware, and runtime
// environment helpers for in-Pod data-plane protocol servers.
package sandbox

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"

	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/spiffe/go-spiffe/v2/spiffeid"

	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

const (
	defaultReadHeaderTimeout = 30 * time.Second
	defaultShutdownTimeout   = 5 * time.Second
)

// TLSConfig configures SPIFFE mTLS or insecure serving for a sandbox listener.
type TLSConfig struct {
	SPIFFESource          providerspiffe.X509Source
	AllowedClientSPIFFEID spiffeid.ID
	// Insecure disables mTLS and serves plaintext (HTTP/1.1 + h2c for HTTP
	// listeners). Intended only for local testing or an already-authenticated
	// transport such as an exec bridge.
	Insecure bool
	// NextProtos optionally overrides the TLS ALPN protocols advertised by the listener.
	NextProtos []string
}

// WrapListener wraps listener with SPIFFE mTLS unless cfg.Insecure is true.
func WrapListener(listener net.Listener, cfg TLSConfig) (net.Listener, error) {
	if cfg.Insecure {
		return listener, nil
	}

	if cfg.SPIFFESource == nil || cfg.AllowedClientSPIFFEID.IsZero() {
		return nil, errors.New("data plane mTLS requires SPIFFESource and AllowedClientSPIFFEID")
	}

	tlsCfg := providerspiffe.MTLSServerConfig(cfg.SPIFFESource, cfg.AllowedClientSPIFFEID, cfg.NextProtos)

	return tls.NewListener(listener, tlsCfg), nil
}

// Option configures a Host.
type Option func(*Host)

// WithReadHeaderTimeout overrides the HTTP server ReadHeaderTimeout.
func WithReadHeaderTimeout(d time.Duration) Option {
	return func(h *Host) {
		if d > 0 {
			h.readHeaderTimeout = d
		}
	}
}

// WithShutdownTimeout overrides the graceful shutdown deadline after ctx cancellation.
func WithShutdownTimeout(d time.Duration) Option {
	return func(h *Host) {
		if d > 0 {
			h.shutdownTimeout = d
		}
	}
}

// Host owns shared HTTP/mTLS listener lifecycle and Echo middleware helpers
// for in-Pod sandbox protocol servers.
type Host struct {
	supervisor        *rcsupervisor.Supervisor
	readHeaderTimeout time.Duration
	shutdownTimeout   time.Duration
}

// NewHost creates a Host bound to supervisor with optional timeout overrides.
func NewHost(supervisor *rcsupervisor.Supervisor, opts ...Option) *Host {
	h := &Host{
		supervisor:        supervisor,
		readHeaderTimeout: defaultReadHeaderTimeout,
		shutdownTimeout:   defaultShutdownTimeout,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}

	return h
}

// ServeHTTPListener serves handler on listener using HTTP/1.1 + HTTP/2 (over
// SPIFFE mTLS, or h2c when cfg.Insecure is true) until ctx is cancelled,
// waiting for graceful shutdown and invoking onShutdown before returning.
func (h *Host) ServeHTTPListener(
	ctx context.Context,
	listener net.Listener,
	handler http.Handler,
	cfg TLSConfig,
	onShutdown func(),
) error {
	wrappedListener, err := WrapListener(listener, cfg)
	if err != nil {
		return err
	}

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)

	if !cfg.Insecure {
		protocols.SetHTTP2(true)
	} else {
		protocols.SetUnencryptedHTTP2(true)
	}

	httpServer := &http.Server{
		Handler:           handler,
		Protocols:         protocols,
		ReadHeaderTimeout: h.readHeaderTimeout,
	}

	shutdownDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shutdownDone)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), h.shutdownTimeout)
		defer cancel()

		_ = httpServer.Shutdown(shutdownCtx)

		if onShutdown != nil {
			onShutdown()
		}
	})

	err = httpServer.Serve(wrappedListener)

	if !stop() {
		<-shutdownDone
	}

	if errors.Is(err, http.ErrServerClosed) || ctx.Err() != nil {
		return nil //nolint:nilerr // Graceful shutdown on context cancellation returns nil.
	}

	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	return nil
}

// ServeHTTPListener serves handler on listener using default Host timeouts.
func ServeHTTPListener(
	ctx context.Context,
	listener net.Listener,
	handler http.Handler,
	cfg TLSConfig,
	onShutdown func(),
) error {
	return NewHost(nil).ServeHTTPListener(ctx, listener, handler, cfg, onShutdown)
}

// ActivityMiddleware returns an Echo middleware that stamps versionHeader and
// keeps the supervisor marked active for the full duration of non-skipped requests.
func (h *Host) ActivityMiddleware(versionHeader, versionValue string, skipPaths ...string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if versionHeader != "" {
				c.Response().Header().Set(versionHeader, versionValue)
			}

			path := c.Request().URL.Path
			isSkipped := path != "" && c.Request().Method == http.MethodGet && slices.Contains(skipPaths, path)

			if !isSkipped && h.supervisor != nil {
				end := h.supervisor.BeginActivity()
				defer end()
			}

			return next(c)
		}
	}
}

// ActivityMiddleware returns an Echo middleware that stamps versionHeader and
// touches supervisor before and after requests whose GET path is not in skipPaths.
func ActivityMiddleware(supervisor *rcsupervisor.Supervisor, versionHeader, versionValue string, skipPaths ...string) echo.MiddlewareFunc {
	return NewHost(supervisor).ActivityMiddleware(versionHeader, versionValue, skipPaths...)
}

// OTelMiddleware returns an Echo OpenTelemetry middleware configured with the
// shared propagator, skipping requests whose path is in skipPaths.
func OTelMiddleware(skipPaths ...string) echo.MiddlewareFunc {
	return echootel.NewMiddlewareWithConfig(echootel.Config{
		Propagators: telemetry.Propagator(),
		Skipper: func(c *echo.Context) bool {
			path := c.Request().URL.Path
			return path != "" && slices.Contains(skipPaths, path)
		},
	})
}
