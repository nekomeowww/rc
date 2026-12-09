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

// Package execdhttp implements the OpenSandbox execd v1.0.0 HTTP/SSE data-plane
// protocol inside rc-kube, backed by rckube.Supervisor.
package execdhttp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"

	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/spiffe/go-spiffe/v2/spiffeid"

	execdws "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/execd/ws"
	"github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

// Config configures the in-Pod execd Data Plane server.
type Config struct {
	ListenAddr            string
	SPIFFESource          providerspiffe.X509Source
	AllowedClientSPIFFEID spiffeid.ID
	// Insecure disables mTLS and serves HTTP/1.1 + h2c. Intended only for
	// local testing or an already-authenticated transport such as an exec bridge.
	Insecure     bool
	HomeDir      string
	WorkspaceDir string
	RuntimeUser  string
}

type commandRecord struct {
	id         string
	content    string
	startedAt  time.Time
	finishedAt *time.Time
	running    bool
	exitCode   *int32
	errMessage string
}

// Server serves the OpenSandbox execd REST + SSE endpoints backed by a Supervisor.
type Server struct {
	supervisor   *rckube.Supervisor
	homeDir      string
	workspaceDir string
	runtimeUser  string
	echo         *echo.Echo

	cmdMu    sync.RWMutex
	commands map[string]*commandRecord
}

// NewServer constructs an execd server bound to supervisor.
func NewServer(supervisor *rckube.Supervisor, homeDir, workspaceDir, runtimeUser string) *Server {
	if homeDir == "" && supervisor != nil {
		homeDir = supervisor.HomeDir()
	}

	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}

	if workspaceDir == "" && supervisor != nil {
		workspaceDir = supervisor.WorkspaceDir()
	}

	if workspaceDir == "" {
		workspaceDir = homeDir
	}

	if runtimeUser == "" {
		current, err := user.Current()
		if err == nil {
			runtimeUser = current.Username
		}
	}

	srv := &Server{
		supervisor:   supervisor,
		homeDir:      homeDir,
		workspaceDir: workspaceDir,
		runtimeUser:  runtimeUser,
		commands:     make(map[string]*commandRecord),
	}

	elem := echo.New()
	elem.Use(echootel.NewMiddlewareWithConfig(echootel.Config{
		Propagators: telemetry.Propagator(),
		Skipper: func(c *echo.Context) bool {
			return c.Request().URL.Path == "/ping"
		},
	}))
	elem.Use(srv.activityMiddleware)

	reg := echox.NewRegister().WithErrorMapper(func(err error) error {
		return execd.NewErrorFromAPIError(err)
	})
	reg.Handle(http.MethodGet, "/ping", srv.handlePing)
	reg.Handle(http.MethodPost, "/command", srv.handleRunCommand)
	reg.Handle(http.MethodDelete, "/command", srv.handleInterruptCommand)
	reg.Handle(http.MethodGet, "/command/status/:id", srv.handleCommandStatus)
	reg.Handle(http.MethodGet, "/command/:id/logs", srv.handleCommandLogs)

	reg.Handle(http.MethodGet, "/files/info", srv.handleFilesInfo)
	reg.Handle(http.MethodDelete, "/files", srv.handleRemoveFiles)
	reg.Handle(http.MethodPost, "/files/permissions", srv.handleChmodFiles)
	reg.Handle(http.MethodPost, "/files/mv", srv.handleRenameFiles)
	reg.Handle(http.MethodGet, "/files/search", srv.handleSearchFiles)
	reg.Handle(http.MethodPost, "/files/replace", srv.handleReplaceContent)
	reg.Handle(http.MethodPost, "/files/upload", srv.handleUploadFiles)
	reg.Handle(http.MethodGet, "/files/download", srv.handleDownloadFile)
	reg.Handle(http.MethodGet, "/directories/list", srv.handleListDirectory)
	reg.Handle(http.MethodPost, "/directories", srv.handleMakeDirs)
	reg.Handle(http.MethodDelete, "/directories", srv.handleRemoveDirs)
	reg.Add(http.MethodGet, "/pty", echo.WrapHandler(execdws.NewHandler(supervisor, srv.workspaceDir)))
	reg.ApplyTo(elem)

	srv.echo = elem

	return srv
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.echo
}

// Serve runs the execd listener until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, cfg Config) error {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = (&net.TCPAddr{Port: execd.DefaultPort}).String()
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen on execd address %s: %w", cfg.ListenAddr, err)
	}

	return s.ServeListener(ctx, listener, cfg)
}

// ServeListener serves on an already-bound listener (useful for tests binding :0).
func (s *Server) ServeListener(ctx context.Context, listener net.Listener, cfg Config) error {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)

	if !cfg.Insecure {
		if cfg.SPIFFESource == nil || cfg.AllowedClientSPIFFEID.IsZero() {
			return errors.New("execd mTLS requires SPIFFESource and AllowedClientSPIFFEID")
		}

		tlsConfig := providerspiffe.MTLSServerConfig(cfg.SPIFFESource, cfg.AllowedClientSPIFFEID, nil)
		listener = tls.NewListener(listener, tlsConfig)

		protocols.SetHTTP2(true)
	} else {
		protocols.SetUnencryptedHTTP2(true)
	}

	httpServer := &http.Server{
		Handler:           s.echo,
		Protocols:         protocols,
		ReadHeaderTimeout: 30 * time.Second,
	}

	shutdownDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(shutdownDone)

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_ = httpServer.Shutdown(shutdownCtx)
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
		c.Response().Header().Set(execd.VersionHeader, execd.Version)

		isPing := c.Request().Method == http.MethodGet && c.Request().URL.Path == "/ping"
		if !isPing && s.supervisor != nil {
			s.supervisor.Touch(time.Now())

			defer func() {
				s.supervisor.Touch(time.Now())
			}()
		}

		return next(c)
	}
}

func (s *Server) handlePing(_ *echo.Context) (echox.Response, error) {
	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) resolvePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "~" {
		return s.homeDir
	}

	if rest, ok := strings.CutPrefix(raw, "~/"); ok {
		return filepath.Clean(filepath.Join(s.homeDir, rest))
	}

	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}

	return filepath.Clean(filepath.Join(s.workspaceDir, raw))
}
