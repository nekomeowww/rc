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
	"fmt"
	"net"
	"net/http"
	"os/user"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/spiffe/go-spiffe/v2/spiffeid"

	"github.com/nekomeowww/rc/internal/datad/sandbox"
	execdws "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/execd/ws"
	"github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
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

const defaultMaxRetainedCommands = 1024

// Server serves the OpenSandbox execd REST + SSE endpoints backed by a Supervisor.
type Server struct {
	supervisor  *rckube.Supervisor
	env         sandbox.RuntimeEnv
	runtimeUser string
	echo        *echo.Echo

	cmdMu               sync.RWMutex
	commands            map[string]*commandRecord
	finishedOrder       []string
	maxRetainedCommands int
}

// NewServer constructs an execd server bound to supervisor.
func NewServer(supervisor *rckube.Supervisor, homeDir, workspaceDir, runtimeUser string) *Server {
	env := sandbox.NewRuntimeEnv(supervisor, homeDir, workspaceDir)

	if runtimeUser == "" {
		current, err := user.Current()
		if err == nil {
			runtimeUser = current.Username
		}
	}

	srv := &Server{
		supervisor:          supervisor,
		env:                 env,
		runtimeUser:         runtimeUser,
		commands:            make(map[string]*commandRecord),
		maxRetainedCommands: defaultMaxRetainedCommands,
	}

	elem := echo.New()
	elem.Use(sandbox.OTelMiddleware("/ping"))
	elem.Use(sandbox.ActivityMiddleware(supervisor, execd.VersionHeader, execd.Version, "/ping"))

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
	reg.Add(http.MethodGet, "/pty", echo.WrapHandler(execdws.NewHandler(supervisor, srv.env.WorkspaceDir)))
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
	return sandbox.ServeHTTPListener(
		ctx,
		listener,
		s.echo,
		sandbox.TLSConfig{
			SPIFFESource:          cfg.SPIFFESource,
			AllowedClientSPIFFEID: cfg.AllowedClientSPIFFEID,
			Insecure:              cfg.Insecure,
		},
		nil,
	)
}

func (s *Server) handlePing(_ *echo.Context) (echox.Response, error) {
	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) resolvePath(raw string) string {
	return s.env.ResolvePath(raw)
}
