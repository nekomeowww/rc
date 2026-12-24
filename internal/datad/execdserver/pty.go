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

// This file implements the OpenSandbox execd WebSocket PTY protocol backed by
// rcsupervisor.Supervisor.

package execdserver

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/coder/websocket"

	"github.com/nekomeowww/rc/internal/datad/sandbox"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

type controlMessage struct {
	Type string `json:"type"`
	Cols uint16 `json:"cols,omitempty"`
	Rows uint16 `json:"rows,omitempty"`
}

// Handler upgrades GET /pty requests to an interactive PTY WebSocket session.
type Handler struct {
	supervisor *rcsupervisor.Supervisor
	env        sandbox.RuntimeEnv
}

// NewHandler creates a WebSocket PTY handler backed by supervisor.
func NewHandler(supervisor *rcsupervisor.Supervisor, workspaceDir string) *Handler {
	return &Handler{
		supervisor: supervisor,
		env:        sandbox.NewRuntimeEnv(supervisor, "", workspaceDir),
	}
}

// ServeHTTP upgrades the connection, starts a PTY process under supervisor,
// and bridges WebSocket frames to/from the PTY until either side closes.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cols := parseUint16(q.Get("cols"), 80)
	rows := parseUint16(q.Get("rows"), 24)

	cwd := strings.TrimSpace(q.Get("cwd"))
	if cwd == "" {
		cwd = h.env.WorkspaceDir
	}

	cmd := strings.TrimSpace(q.Get("cmd"))

	var args []string

	if cmd == "" {
		cmd = h.env.DefaultShell()
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}

	defer func() { _ = conn.CloseNow() }()

	ctx := r.Context()

	info, sub, err := h.supervisor.StartDataPlaneProcess(ctx, rcsupervisor.DataPlaneProcessConfig{
		Cmd:   cmd,
		Args:  args,
		Cwd:   cwd,
		PTY:   true,
		Cols:  cols,
		Rows:  rows,
		Stdin: true,
	})
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, err.Error())
		return
	}
	defer sub.Close()

	readDone := make(chan struct{})
	go func() {
		defer close(readDone)

		for {
			msgType, payload, readErr := conn.Read(ctx)
			if readErr != nil {
				_, _ = h.supervisor.Stop(info.ID)
				return
			}

			if msgType == websocket.MessageText && len(payload) > 0 && payload[0] == '{' {
				var ctrl controlMessage
				if json.Unmarshal(payload, &ctrl) == nil && ctrl.Type == "resize" && ctrl.Cols > 0 && ctrl.Rows > 0 {
					_ = h.supervisor.ResizeDataPlanePTY(info.PID, "", ctrl.Cols, ctrl.Rows)
					continue
				}
			}

			if len(payload) > 0 {
				_ = h.supervisor.SendDataPlaneInput(info.PID, "", payload)
			}
		}
	}()

	for _, chunk := range sub.Replay() {
		err := conn.Write(ctx, websocket.MessageBinary, chunk.Data)
		if err != nil {
			return
		}
	}

	for {
		select {
		case <-readDone:
			return
		case chunk := <-sub.Chunks():
			if chunk == nil {
				continue
			}

			err := conn.Write(ctx, websocket.MessageBinary, chunk.Data)
			if err != nil {
				return
			}
		case <-sub.Exit():
			for {
				select {
				case chunk := <-sub.Chunks():
					if chunk != nil {
						_ = conn.Write(ctx, websocket.MessageBinary, chunk.Data)
					}
				default:
					_ = conn.Close(websocket.StatusNormalClosure, "process exited")
					return
				}
			}
		}
	}
}

func parseUint16(raw string, fallback uint16) uint16 {
	if raw == "" {
		return fallback
	}

	v, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || v == 0 {
		return fallback
	}

	return uint16(v)
}
