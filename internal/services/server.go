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

// Package services hosts operational HTTP endpoints (such as /healthz,
// /debug/pprof/, and /metrics) behind a single lightweight HTTP server.
package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/pprof"
	"time"
)

const (
	defaultReadHeaderTimeout = 2 * time.Second
	defaultWriteTimeout      = 2 * time.Second
	defaultIdleTimeout       = 5 * time.Second
	defaultShutdownTimeout   = 2 * time.Second
	defaultMaxHeaderBytes    = 4096
)

type options struct {
	readinessCheck func() bool
	enablePprof    bool
	metricsHandler http.Handler
}

// Option configures an operational HTTP Server.
type Option func(*options)

// WithReadinessCheck sets the predicate queried by /healthz. When nil or
// returning false, /healthz responds with 503 Service Unavailable.
func WithReadinessCheck(check func() bool) Option {
	return func(o *options) {
		o.readinessCheck = check
	}
}

// WithPprof registers net/http/pprof handlers under /debug/pprof/ on the
// server's own mux when enabled is true.
func WithPprof(enabled bool) Option {
	return func(o *options) {
		o.enablePprof = enabled
	}
}

// WithMetricsHandler mounts handler at /metrics when non-nil.
func WithMetricsHandler(handler http.Handler) Option {
	return func(o *options) {
		o.metricsHandler = handler
	}
}

// Server serves operational HTTP endpoints (/healthz, and optionally
// /debug/pprof/* and /metrics) on a dedicated listener.
//
// NOTICE: Kubelet Exec probes traverse CRI -> containerd-shim -> kata-agent and
// fork/exec the ~30MB rc-kube Go binary on every probe tick inside Kata
// microVMs, adding CPU jitter and multi-hundred-millisecond readiness latency.
// An in-process HTTP /healthz listener avoids process spawning completely while
// gating 200 OK on the configured readiness predicate.
//
// NOTICE: Kubelet runs in the host network namespace and dials the Pod IP for
// HTTPGet probes (Host omitted), so Pods bind :18080 rather than 127.0.0.1.
type Server struct {
	addr       string
	httpServer *http.Server
}

// New constructs a Server bound to addr with the given operational endpoints.
func New(addr string, opts ...Option) *Server {
	var cfg options

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", healthzHandler(cfg.readinessCheck))

	if cfg.enablePprof {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}

	if cfg.metricsHandler != nil {
		mux.Handle("/metrics", cfg.metricsHandler)
	}

	writeTimeout := defaultWriteTimeout
	if cfg.enablePprof {
		// CPU profile and trace captures stream for seconds to minutes, so
		// omit the short probe write timeout when pprof is enabled.
		writeTimeout = 0
	}

	return &Server{
		addr: addr,
		httpServer: &http.Server{
			Handler:           mux,
			ReadHeaderTimeout: defaultReadHeaderTimeout,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       defaultIdleTimeout,
			MaxHeaderBytes:    defaultMaxHeaderBytes,
		},
	}
}

// Start opens a TCP listener on the configured address and serves until ctx is
// canceled or Shutdown is called.
func (s *Server) Start(ctx context.Context) error {
	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen on operational services endpoint %s: %w", s.addr, err)
	}

	return s.Serve(ctx, listener)
}

// Serve accepts connections on listener until ctx is canceled or Shutdown is
// called.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	stop := context.AfterFunc(ctx, func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), defaultShutdownTimeout)
		defer cancel()

		_ = s.httpServer.Shutdown(shutdownCtx)
	})
	defer stop()

	err := s.httpServer.Serve(listener)
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve operational services endpoint: %w", err)
	}

	return nil
}

// Shutdown gracefully stops the underlying HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	err := s.httpServer.Shutdown(ctx)
	if err != nil {
		return fmt.Errorf("shutdown operational services endpoint: %w", err)
	}

	return nil
}

func healthzHandler(ready func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")

		if ready == nil || !ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("starting\n"))

			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	}
}
