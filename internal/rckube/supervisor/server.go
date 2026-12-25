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

package supervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

const protocolCodeBadRequest = "bad_request"

// Actions and errors that both the Supervisor server and the Module table
// endpoint of rc-kube run answer.
const (
	protocolActionPing    = "ping"
	protocolActionModules = "modules"
	protocolErrorUnknown  = "unknown action"
)

// Server exposes one Supervisor over an OS-local endpoint.
type Server struct {
	supervisor *Supervisor
	modules    func() podmanifest.ModuleReport
	ready      atomic.Bool
}

// ServerOption configures NewServer.
type ServerOption func(*Server)

// WithModuleReport makes the server answer the modules action with report.
// Without it the action answers "unknown action", like an older rc-kube.
func WithModuleReport(report func() podmanifest.ModuleReport) ServerOption {
	return func(server *Server) { server.modules = report }
}

// NewServer creates a local protocol server.
func NewServer(supervisor *Supervisor, options ...ServerOption) *Server {
	server := &Server{supervisor: supervisor}
	for _, option := range options {
		option(server)
	}

	return server
}

// Ready reports whether the local supervisor endpoint is bound and accepting
// connections.
func (server *Server) Ready() bool {
	return server.ready.Load()
}

// Serve accepts local protocol requests until ctx is cancelled.
func (server *Server) Serve(ctx context.Context, socketPath string) error {
	listener, err := Listen(socketPath)
	if err != nil {
		defer server.supervisor.Shutdown()

		return err
	}

	return server.ServeListener(ctx, listener, socketPath)
}

// Listen binds the local endpoint at socketPath: a Unix socket, or a named
// pipe on Windows.
func Listen(socketPath string) (net.Listener, error) {
	listener, err := listenLocal(socketPath)
	if err != nil {
		return nil, fmt.Errorf("listen on rc-kube local endpoint: %w", err)
	}

	return listener, nil
}

// ServeListener accepts local protocol requests on listener, bound at
// socketPath, until ctx is cancelled. It then stops the Supervisor's
// processes.
func (server *Server) ServeListener(ctx context.Context, listener net.Listener, socketPath string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer server.supervisor.Shutdown()

	server.ready.Store(true)
	defer server.ready.Store(false)
	// Services start once the endpoint accepts their activity reports. Their
	// wait runs after ctx is cancelled below and before Shutdown, so a stopped
	// service is never restarted.
	waitForServices := server.supervisor.runServices(ctx, socketPath)
	defer waitForServices()

	waitForOOM := server.supervisor.runOOMWatcher(ctx)
	defer waitForOOM()

	var handlers sync.WaitGroup

	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })

	defer func() {
		cancel()
		stop()

		_ = listener.Close()

		handlers.Wait()
	}()

	for {
		connection, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}

			return fmt.Errorf("accept rc-kube connection: %w", err)
		}

		handlers.Go(func() { server.handle(ctx, connection) })
	}
}

func (server *Server) handle(serverContext context.Context, connection net.Conn) {
	connection = bindConnectionContext(serverContext, connection)
	defer func() { _ = connection.Close() }()

	reader := bufio.NewReader(connection)

	line, err := reader.ReadBytes('\n')
	if err != nil {
		_ = writeProtocolResponse(connection, protocolResponse{Error: err.Error(), Code: protocolCodeBadRequest})
		return
	}

	request := new(protocolRequest)

	err = json.Unmarshal(line, request)
	if err != nil {
		_ = writeProtocolResponse(connection, protocolResponse{Error: err.Error(), Code: protocolCodeBadRequest})
		return
	}

	if request.Version != protocolVersion {
		_ = writeProtocolResponse(connection, protocolResponse{Error: "unsupported protocol version", Code: "version"})
		return
	}

	switch request.Action {
	case protocolActionPing:
		server.writeState(connection, processwire.State{}, nil)
	case "start":
		if request.Start == nil {
			_ = writeProtocolResponse(connection, protocolResponse{Error: "start request is required", Code: protocolCodeBadRequest})
			return
		}

		state, err := server.supervisor.Start(serverContext, *request.Start)
		server.writeState(connection, state, err)
	case "inspect":
		state, err := server.supervisor.Inspect(request.ID)
		server.writeState(connection, state, err)
	case "stop":
		state, err := server.supervisor.Stop(request.ID)
		server.writeState(connection, state, err)
	case "prune-history":
		if request.History == nil {
			_ = writeProtocolResponse(connection, protocolResponse{Error: "history policy is required", Code: protocolCodeBadRequest})
			return
		}

		_, err := server.supervisor.PruneHistory(*request.History, time.Now())
		server.writeState(connection, processwire.State{}, err)
	case "touch":
		server.supervisor.Touch(time.Now())
		server.writeState(connection, processwire.State{}, nil)
	case "activity":
		response := protocolResponse{}
		if last := server.supervisor.LastActivity(); !last.IsZero() {
			response.LastActivity = &last
		}

		_ = writeProtocolResponse(connection, response)
	case "diagnostics":
		diagnostics := server.supervisor.Diagnostics()
		_ = writeProtocolResponse(connection, protocolResponse{Diagnostics: &diagnostics})
	case protocolActionModules:
		if server.modules == nil {
			_ = writeProtocolResponse(connection, protocolResponse{Error: protocolErrorUnknown, Code: protocolCodeBadRequest})
			return
		}

		report := server.modules()
		_ = writeProtocolResponse(connection, protocolResponse{Modules: &report})
	case "list":
		entries, err := server.supervisor.List()
		if err != nil {
			server.writeState(connection, processwire.State{}, err)
			return
		}

		_ = writeProtocolResponse(connection, protocolResponse{Entries: entries})
	case "resize":
		err := server.supervisor.Resize(request.ID, request.ClientID, request.Rows, request.Columns)
		server.writeState(connection, processwire.State{}, err)
	case "logs":
		err := server.supervisor.TranscriptAvailable(request.ID)
		if err != nil {
			server.writeState(connection, processwire.State{}, err)
			return
		}
		// A missing state only means no live or recorded process; the
		// transcript itself was found above.
		state, _ := server.supervisor.Inspect(request.ID)

		err = writeProtocolResponse(connection, protocolResponse{State: state})
		if err != nil {
			return
		}

		_ = server.supervisor.Logs(request.ID, connection)
	case "attach":
		options := processwire.AttachOptions{
			Rows:            request.Rows,
			Columns:         request.Columns,
			Lossless:        request.Lossless,
			CloseInputOnEOF: request.CloseInputOnEOF,
		}

		session, state, err := server.supervisor.openAttach(request.ID, request.ClientID, options)
		if err != nil {
			server.writeState(connection, state, err)
			return
		}
		// The state comes from the same read as the replay, so the client knows
		// whether the replay it is about to receive is complete.
		err = writeProtocolResponse(connection, protocolResponse{State: state})
		if err != nil {
			return
		}

		attachContext, cancel := context.WithCancel(serverContext)
		defer cancel()
		// A closed connection ends the attach. With frames, only the end marker
		// is end of input; the connection closing first still ends the attach.
		var input io.Reader = &cancelOnEOFReader{reader: reader, cancel: cancel}
		if request.CloseInputOnEOF {
			input = &inputFrameReader{reader: input}
		}

		err = session.stream(attachContext, input, connection)
		if errors.Is(err, ErrSlowClient) {
			_, _ = fmt.Fprintf(connection, "\r\n[rc-kube: %s]\r\n", err)
		}
	default:
		_ = writeProtocolResponse(connection, protocolResponse{Error: protocolErrorUnknown, Code: protocolCodeBadRequest})
	}
}

func (server *Server) writeState(connection net.Conn, state processwire.State, err error) {
	if err == nil {
		_ = writeProtocolResponse(connection, protocolResponse{State: state})
		return
	}

	code := "internal"
	if errors.Is(err, processwire.ErrNotFound) {
		code = "not_found"
	} else if errors.Is(err, ErrProcessConflict) {
		code = "conflict"
	}

	_ = writeProtocolResponse(connection, protocolResponse{Error: err.Error(), Code: code})
}

func writeProtocolResponse(connection net.Conn, response protocolResponse) error {
	response.Version = protocolVersion

	data, err := json.Marshal(response)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	data = append(data, '\n')

	_, err = connection.Write(data)
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}

	return nil
}

type cancelOnEOFReader struct {
	reader *bufio.Reader
	cancel context.CancelFunc
}

func (reader *cancelOnEOFReader) Read(data []byte) (int, error) {
	count, err := reader.reader.Read(data)
	if err != nil {
		reader.cancel()
	}

	return count, err //nolint:wrapcheck // io.Reader contract requires returning bare io.EOF.
}
