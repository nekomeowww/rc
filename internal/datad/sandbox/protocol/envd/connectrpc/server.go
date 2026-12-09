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

// Package envdconnectrpc implements the E2B envd 0.11.0 ConnectRPC and REST
// wire contract inside rc-kube.
package envdconnectrpc

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/nekomeowww/rc/apis/sdk/go/envd/filesystem/filesystemconnect"
	"github.com/nekomeowww/rc/apis/sdk/go/envd/process/processconnect"
	"github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

const (
	// KeepAliveInterval is the interval for keepalive frames on streaming RPCs.
	KeepAliveInterval = 15 * time.Second
)

// Config configures the in-Pod envd Data Plane server.
type Config struct {
	ListenAddr            string
	SPIFFESource          providerspiffe.X509Source
	AllowedClientSPIFFEID spiffeid.ID
	// Insecure disables mTLS and serves HTTP/1.1 + h2c. Intended only for
	// local testing or an already-authenticated transport such as a Darwin exec bridge.
	Insecure    bool
	HomeDir     string
	RuntimeUser string
}

// Server serves the E2B envd REST and ConnectRPC endpoints backed by a Supervisor.
type Server struct {
	supervisor  *rckube.Supervisor
	homeDir     string
	runtimeUser string
	handler     http.Handler

	watcherMu sync.Mutex
	watchers  map[string]*managedWatcher
	nextWatch uint64

	metaMu   sync.RWMutex
	metadata map[string]map[string]string
}

// NewServer constructs an envd server bound to supervisor.
func NewServer(supervisor *rckube.Supervisor, homeDir, runtimeUser string) *Server {
	if homeDir == "" && supervisor != nil {
		homeDir = supervisor.HomeDir()
	}

	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}

	if runtimeUser == "" {
		current, err := user.Current()
		if err == nil {
			runtimeUser = current.Username
		}
	}

	srv := &Server{
		supervisor:  supervisor,
		homeDir:     homeDir,
		runtimeUser: runtimeUser,
		watchers:    make(map[string]*managedWatcher),
		metadata:    make(map[string]map[string]string),
	}

	elem := echo.New()
	elem.Use(echootel.NewMiddlewareWithConfig(echootel.Config{
		Propagators: telemetry.Propagator(),
		Skipper: func(c *echo.Context) bool {
			return c.Request().URL.Path == "/health"
		},
	}))
	elem.Use(srv.activityMiddleware)

	connectServer := connect.NewServer(srv.otelInterceptor(), srv.authInterceptor())
	filesystemconnect.RegisterFilesystemHandler(connectServer, &filesystemHandler{server: srv})
	processconnect.RegisterProcessHandler(connectServer, &processHandler{server: srv})

	connectMux := http.NewServeMux()
	connecthttp.Mount(connectMux, connectServer)

	reg := echox.NewRegister().WithErrorMapper(func(err error) error {
		return envd.NewErrorFromAPIError(err)
	})
	reg.Handle(http.MethodGet, "/health", func(_ *echo.Context) (echox.Response, error) {
		return echox.NoContent(), nil
	})
	reg.Handle(http.MethodPost, "/init", func(_ *echo.Context) (echox.Response, error) {
		return nil, apierrors.NotFound("endpoint not implemented")
	})
	reg.Handle(http.MethodGet, "/files", srv.handleDownloadFile)
	reg.Handle(http.MethodPost, "/files", srv.handleUploadFiles)
	reg.Mount("/"+filesystemconnect.FilesystemName, connectMux)
	reg.Mount("/"+processconnect.ProcessName, connectMux)
	reg.ApplyTo(elem)

	srv.handler = elem

	return srv
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Serve runs the Data Plane listener until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, cfg Config) error {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = (&net.TCPAddr{Port: envd.DefaultPort}).String()
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on data plane address %s: %w", cfg.ListenAddr, err)
	}

	return s.ServeListener(ctx, listener, cfg)
}

// ServeListener serves on an already-bound listener (useful for tests binding :0).
func (s *Server) ServeListener(ctx context.Context, listener net.Listener, cfg Config) error {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)

	if !cfg.Insecure {
		if cfg.SPIFFESource == nil || cfg.AllowedClientSPIFFEID.IsZero() {
			return errors.New("data plane mTLS requires SPIFFESource and AllowedClientSPIFFEID")
		}

		tlsConfig := providerspiffe.MTLSServerConfig(cfg.SPIFFESource, cfg.AllowedClientSPIFFEID, nil)
		listener = tls.NewListener(listener, tlsConfig)

		protocols.SetHTTP2(true)
	} else {
		protocols.SetUnencryptedHTTP2(true)
	}

	httpServer := &http.Server{
		Handler:           s.handler,
		Protocols:         protocols,
		ReadHeaderTimeout: 30 * time.Second,
	}

	shutdownDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shutdownDone)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_ = httpServer.Shutdown(shutdownCtx)

		s.closeAllWatchers()
	})

	err := httpServer.Serve(listener)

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

func (s *Server) activityMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set(envd.VersionHeader, envd.Version)

		isHealth := c.Request().Method == http.MethodGet && c.Request().URL.Path == "/health"
		if !isHealth && s.supervisor != nil {
			s.supervisor.Touch(time.Now())

			defer func() {
				s.supervisor.Touch(time.Now())
			}()
		}

		return next(c)
	}
}

// validateUser enforces the spec's user rule: empty, "user" (E2B default), or
// the runtime user are allowed; "root" and any other user are rejected.
func (s *Server) validateUser(requested string) error {
	requested = strings.TrimSpace(requested)
	if requested == "" || requested == envd.DefaultUser {
		return nil
	}

	if requested == "root" {
		return fmt.Errorf("user %q is not allowed", requested)
	}

	if s.runtimeUser != "" && requested == s.runtimeUser {
		return nil
	}

	return fmt.Errorf("user %q is not allowed", requested)
}

func (s *Server) authInterceptor() connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			err := s.validateRPCUser(ctx)
			if err != nil {
				return err
			}

			return next(ctx, spec, stream)
		}
	}
}

// NOTICE: connectrpc.com/otelconnect targets Connect v1 while rc uses Connect v2.
// Replace with upstream otelconnect once a Connect v2 release is available.
func (s *Server) otelInterceptor() connect.ServerInterceptor {
	tracer := otel.Tracer("rc/datad/envd")

	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			ctx, span := tracer.Start(
				ctx,
				spec.Procedure,
				trace.WithSpanKind(trace.SpanKindServer),
				trace.WithAttributes(
					attribute.String("rpc.system", "connect_rpc"),
					attribute.String("rpc.method", spec.Procedure),
				),
			)
			defer span.End()

			err := next(ctx, spec, stream)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}

			return err
		}
	}
}

// validateRPCUser extracts and validates the Basic auth user from ConnectRPC headers.
func (s *Server) validateRPCUser(ctx context.Context) error {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return nil
	}

	auth := info.RequestHeader().Get("Authorization")
	if auth == "" {
		return nil
	}

	if !strings.HasPrefix(auth, "Basic ") {
		return nil
	}

	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
	if err != nil {
		return connect.NewError(connect.CodePermissionDenied, "invalid Authorization header")
	}

	username, _, _ := strings.Cut(string(decoded), ":")

	err = s.validateUser(username)
	if err != nil {
		return connect.NewError(connect.CodePermissionDenied, err.Error())
	}

	return nil
}

// resolvePath implements upstream envd path resolution:
// - "" -> homeDir
// - "~" or "~/..." -> homeDir
// - relative -> joined to homeDir
// - absolute -> cleaned as-is
func (s *Server) resolvePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "~" {
		return s.homeDir
	}

	if after, ok := strings.CutPrefix(raw, "~/"); ok {
		return filepath.Clean(filepath.Join(s.homeDir, after))
	}

	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}

	return filepath.Clean(filepath.Join(s.homeDir, raw))
}

func (s *Server) setFileMetadata(path string, meta map[string]string) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()

	if len(meta) == 0 {
		delete(s.metadata, path)
		return
	}

	copied := make(map[string]string, len(meta))
	maps.Copy(copied, meta)
	s.metadata[path] = copied
}

func (s *Server) getFileMetadata(path string) map[string]string {
	s.metaMu.RLock()
	defer s.metaMu.RUnlock()

	meta := s.metadata[path]
	if len(meta) == 0 {
		return nil
	}

	copied := make(map[string]string, len(meta))
	maps.Copy(copied, meta)

	return copied
}

func (s *Server) deleteFileMetadata(path string) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()

	delete(s.metadata, path)
}

func (s *Server) moveFileMetadata(src, dst string) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()

	if meta, ok := s.metadata[src]; ok {
		s.metadata[dst] = meta
		delete(s.metadata, src)
	}
}
