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

package execdserver_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/datad/execdserver"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

func TestWebSocketPTYInteractiveAndResize(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	require.NoError(t, os.MkdirAll(homeDir, 0o755))

	supervisor := rcsupervisor.New(filepath.Join(tmp, "state"), 2*time.Second, rcsupervisor.WithRoots(homeDir, homeDir, filepath.Join(tmp, "run")))
	t.Cleanup(supervisor.Shutdown)

	ts := httptest.NewServer(execdserver.NewHandler(supervisor, homeDir))
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "?cols=80&rows=24"

	// NOTICE: coder/websocket documents that callers never need to close the
	// handshake response body Dial returns.
	// Source: https://github.com/coder/websocket/blob/v1.8.17/dial.go#L111
	conn, _, err := websocket.Dial(ctx, wsURL, nil) //nolint:bodyclose // see NOTICE above
	require.NoError(t, err)

	defer func() { _ = conn.CloseNow() }()

	// Resize frame.
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"resize","cols":120,"rows":40}`)))
	// Execute command and exit.
	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, []byte("echo WS_PTY_OK && exit\n")))

	var out strings.Builder

	for {
		_, msg, readErr := conn.Read(ctx)
		if readErr != nil {
			break
		}

		out.Write(msg)

		if strings.Contains(out.String(), "WS_PTY_OK") {
			break
		}
	}

	assert.Contains(t, out.String(), "WS_PTY_OK")
}
