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

package execdserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	processwire "github.com/nekomeowww/rc/internal/common/process"
	"github.com/nekomeowww/rc/internal/datad/sandbox"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/execd"
)

const (
	maxLogChunkBytes = 16 << 20

	codeCommandNotFound    apierrors.Code = "COMMAND_NOT_FOUND"
	codeInvalidRequestBody apierrors.Code = "INVALID_REQUEST_BODY"
	codeMissingQueryParam  apierrors.Code = "MISSING_QUERY_PARAMETER"
	codeInvalidQueryParam  apierrors.Code = "INVALID_QUERY_PARAMETER"
	codeInvalidPathParam   apierrors.Code = "INVALID_PATH_PARAMETER"
)

func (s *Server) handleRunCommand(c *echo.Context) (echox.Response, error) {
	w := c.Response()
	r := c.Request()

	var req execd.RunCommandRequest

	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		return nil, apierrors.BadRequest("decode request").WithCause(err).WithCode(codeInvalidRequestBody)
	}

	if req.GID != nil && req.UID == nil {
		return nil, apierrors.BadRequest("gid requires uid").WithCode(codeInvalidRequestBody)
	}

	cmd, args, content, err := resolveCommand(req)
	if err != nil {
		return nil, apierrors.BadRequest(err.Error()).WithCode(codeInvalidRequestBody)
	}

	cwd := s.env.WorkspaceDir
	if strings.TrimSpace(req.Cwd) != "" {
		cwd = s.resolvePath(req.Cwd)
	}

	startedAt := time.Now().UTC()

	info, sub, err := s.supervisor.StartDataPlaneProcess(r.Context(), rcsupervisor.DataPlaneProcessConfig{
		Cmd:   cmd,
		Args:  args,
		Envs:  req.Envs,
		Cwd:   cwd,
		Stdin: false,
	})
	if err != nil {
		return nil, apierrors.Internal(err.Error()).WithCode("COMMAND_START_FAILED")
	}

	rec := &commandRecord{
		id:        info.ID,
		content:   content,
		startedAt: startedAt,
		running:   true,
	}

	s.cmdMu.Lock()
	s.commands[info.ID] = rec
	s.cmdMu.Unlock()

	var timeoutTimer *time.Timer

	timedOut := make(chan struct{}, 1)

	if req.Timeout > 0 {
		timeoutTimer = time.AfterFunc(time.Duration(req.Timeout)*time.Millisecond, func() {
			select {
			case timedOut <- struct{}{}:
			default:
			}

			_, _ = s.supervisor.Stop(info.ID)
		})
	}

	go func() {
		<-sub.Exit()

		if timeoutTimer != nil {
			timeoutTimer.Stop()
		}

		outcome := sub.Outcome()
		finished := time.Now().UTC()
		code := outcome.ExitCode

		s.cmdMu.Lock()
		rec.running = false
		rec.finishedAt = &finished
		rec.exitCode = &code
		rec.errMessage = outcome.Error

		s.evictFinishedCommandsLocked(info.ID)
		s.cmdMu.Unlock()
	}()

	flusher, ok := w.(http.Flusher)
	if !ok {
		sub.Close()
		return nil, apierrors.Internal("response writer does not support streaming").WithCode("STREAMING_UNSUPPORTED")
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	execd.WriteSSE(w, flusher, execd.ServerStreamEvent{
		Type:      "init",
		Text:      info.ID,
		Timestamp: time.Now().UnixMilli(),
	})

	if req.Background {
		sub.Close()
		return nil, nil
	}

	defer sub.Close()

	for _, chunk := range sub.Replay() {
		writeChunkSSE(w, flusher, chunk)
	}

	pingTicker := time.NewTicker(15 * time.Second)
	defer pingTicker.Stop()

	ctx := r.Context()

	for {
		select {
		case <-ctx.Done():
			return nil, nil
		case <-pingTicker.C:
			execd.WriteSSE(w, flusher, execd.ServerStreamEvent{
				Type:      "ping",
				Timestamp: time.Now().UnixMilli(),
			})
		case chunk := <-sub.Chunks():
			writeChunkSSE(w, flusher, chunk)
		case <-sub.Exit():
			for {
				select {
				case chunk := <-sub.Chunks():
					writeChunkSSE(w, flusher, chunk)
				default:
					outcome := sub.Outcome()
					elapsed := time.Since(startedAt).Milliseconds()
					isTimeout := false

					select {
					case <-timedOut:
						isTimeout = true
					default:
					}

					if isTimeout {
						code := outcome.ExitCode
						execd.WriteSSE(w, flusher, execd.ServerStreamEvent{
							Type:          "error",
							ExecutionTime: &elapsed,
							Timestamp:     time.Now().UnixMilli(),
							Error: &execd.StreamError{
								EName:    "CommandTimeout",
								EValue:   fmt.Sprintf("command exceeded timeout of %dms", req.Timeout),
								ExitCode: &code,
							},
						})

						return nil, nil
					}

					if outcome.ExitCode == 0 {
						zero := int32(0)
						execd.WriteSSE(w, flusher, execd.ServerStreamEvent{
							Type:          "execution_complete",
							ExitCode:      &zero,
							ExecutionTime: &elapsed,
							Timestamp:     time.Now().UnixMilli(),
						})

						return nil, nil
					}

					code := outcome.ExitCode

					evalue := strconv.Itoa(int(code))
					if outcome.Error != "" {
						evalue = outcome.Error
					}

					execd.WriteSSE(w, flusher, execd.ServerStreamEvent{
						Type:          "error",
						ExecutionTime: &elapsed,
						Timestamp:     time.Now().UnixMilli(),
						Error: &execd.StreamError{
							EName:    "CommandExecError",
							EValue:   evalue,
							ExitCode: &code,
						},
					})

					return nil, nil
				}
			}
		}
	}
}

func (s *Server) handleInterruptCommand(c *echo.Context) (echox.Response, error) {
	id := strings.TrimSpace(c.QueryParam("id"))
	if id == "" {
		return nil, apierrors.BadRequest("id query parameter is required").WithCode(codeMissingQueryParam)
	}

	_, err := s.supervisor.Stop(id)
	if err != nil {
		if errors.Is(err, processwire.ErrNotFound) {
			return nil, apierrors.NotFound(fmt.Sprintf("command %q not found", id)).WithCode(codeCommandNotFound)
		}

		return nil, apierrors.Internal(err.Error()).WithCode("COMMAND_STOP_FAILED")
	}

	return echox.NoContentResponse{Status: http.StatusOK}, nil
}

func (s *Server) handleCommandStatus(c *echo.Context) (echox.Response, error) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		return nil, apierrors.BadRequest("command id is required").WithCode(codeInvalidPathParam)
	}

	s.cmdMu.RLock()
	rec := s.commands[id]

	var resp execd.CommandStatusResponse

	if rec != nil {
		resp = execd.CommandStatusResponse{
			ID:         rec.id,
			Content:    rec.content,
			Running:    rec.running,
			ExitCode:   rec.exitCode,
			Error:      rec.errMessage,
			StartedAt:  rec.startedAt,
			FinishedAt: rec.finishedAt,
		}
	}

	s.cmdMu.RUnlock()

	if rec == nil {
		state, err := s.supervisor.Inspect(id)
		if err != nil {
			if errors.Is(err, processwire.ErrNotFound) {
				return nil, apierrors.NotFound(fmt.Sprintf("command %q not found", id)).WithCode(codeCommandNotFound)
			}

			return nil, apierrors.Internal(err.Error()).WithCode("COMMAND_STATUS_FAILED")
		}

		resp = execd.CommandStatusResponse{
			ID:       state.ID,
			Running:  state.Phase == "Running" || state.Phase == "Starting",
			ExitCode: state.ExitCode,
			Error:    state.Reason,
		}
	}

	return echox.OK(resp), nil
}

func (s *Server) handleCommandLogs(c *echo.Context) (echox.Response, error) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" {
		return nil, apierrors.BadRequest("command id is required").WithCode(codeInvalidPathParam)
	}

	var cursor int64

	if rawCursor := strings.TrimSpace(c.QueryParam("cursor")); rawCursor != "" {
		parsed, err := strconv.ParseInt(rawCursor, 10, 64)
		if err != nil || parsed < 0 {
			return nil, apierrors.BadRequest("cursor must be a non-negative integer").WithCode(codeInvalidQueryParam)
		}

		cursor = parsed
	}

	var buf bytes.Buffer

	err := s.supervisor.Logs(id, &buf)
	if err != nil {
		if errors.Is(err, processwire.ErrNotFound) {
			return nil, apierrors.NotFound(fmt.Sprintf("command %q not found", id)).WithCode(codeCommandNotFound)
		}

		return nil, apierrors.Internal(err.Error()).WithCode("COMMAND_LOGS_FAILED")
	}

	all := buf.Bytes()

	var slice []byte

	if cursor < int64(len(all)) {
		slice = all[cursor:]
		if len(slice) > maxLogChunkBytes {
			slice = slice[:maxLogChunkBytes]
		}
	}

	nextCursor := cursor + int64(len(slice))

	resp := echox.Bytes(http.StatusOK, "text/plain; charset=utf-8", slice)
	resp.Headers = http.Header{
		execd.TailCursorHeader: []string{strconv.FormatInt(nextCursor, 10)},
	}

	return resp, nil
}

func resolveCommand(req execd.RunCommandRequest) (string, []string, string, error) {
	hasCommand := strings.TrimSpace(req.Command) != ""

	hasArgv := len(req.Argv) > 0

	if hasCommand == hasArgv {
		return "", nil, "", errors.New("supply exactly one of command or argv")
	}

	if hasArgv {
		if req.Argv[0] == "" {
			return "", nil, "", errors.New("argv[0] must be non-empty")
		}

		return req.Argv[0], req.Argv[1:], strings.Join(req.Argv, " "), nil
	}

	cmd, args := (sandbox.RuntimeEnv{}).ExecShellCommand(req.Command)

	return cmd, args, req.Command, nil
}

func (s *Server) evictFinishedCommandsLocked(finishedID string) {
	limit := s.maxRetainedCommands
	if limit <= 0 {
		limit = defaultMaxRetainedCommands
	}

	s.finishedOrder = append(s.finishedOrder, finishedID)

	for len(s.finishedOrder) > limit {
		oldest := s.finishedOrder[0]
		s.finishedOrder[0] = ""
		s.finishedOrder = s.finishedOrder[1:]
		delete(s.commands, oldest)
	}
}

func writeChunkSSE(w http.ResponseWriter, flusher http.Flusher, chunk *rcsupervisor.DataPlaneChunk) {
	if chunk == nil || len(chunk.Data) == 0 {
		return
	}

	evType := "stdout"
	if chunk.Kind == rcsupervisor.DataPlaneStreamStderr {
		evType = "stderr"
	}

	execd.WriteSSE(w, flusher, execd.ServerStreamEvent{
		Type:      evType,
		Text:      string(chunk.Data),
		Timestamp: time.Now().UnixMilli(),
	})
}
