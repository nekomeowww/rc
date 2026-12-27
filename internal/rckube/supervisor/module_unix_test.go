//go:build !windows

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
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

// shortSocketPath returns a Unix socket path short enough for macOS.
func shortSocketPath(t *testing.T) string {
	t.Helper()

	socketFile, err := os.CreateTemp("/tmp", "rc-module-*.sock")
	require.NoError(t, err)

	path := socketFile.Name()
	require.NoError(t, socketFile.Close())
	require.NoError(t, os.Remove(path))
	t.Cleanup(func() { _ = os.Remove(path) })

	return path
}

func TestModule(t *testing.T) {
	t.Parallel()

	t.Run("serves the Module table on the local endpoint", func(t *testing.T) {
		t.Parallel()

		report := podmanifest.ModuleReport{Modules: []podmanifest.ModuleStatus{{Name: "supervisor", State: podmanifest.ModuleRunning}}}
		socketPath := shortSocketPath(t)
		stateDir := t.TempDir()

		m, err := NewModule()(NewModuleParams{
			Supervisor:     newTestSupervisor(t, stateDir, 100*time.Millisecond),
			SocketPath:     socketPath,
			StateDirectory: stateDir,
			Modules:        func() podmanifest.ModuleReport { return report },
		})
		require.NoError(t, err)
		require.NoError(t, m.Start(t.Context()), "Start binds the endpoint")

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- m.Serve(ctx) }()

		got, err := NewClient(socketPath).Modules(t.Context())
		require.NoError(t, err)
		assert.Equal(t, report, got)

		cancel()
		require.NoError(t, <-done)
		require.NoError(t, m.Stop(t.Context()))
	})

	t.Run("answers unknown action without a Module table", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		socketPath := shortSocketPath(t)
		server := NewServer(newTestSupervisor(t, t.TempDir(), 100*time.Millisecond))
		done := make(chan error, 1)

		go func() { done <- server.Serve(ctx, socketPath) }()

		require.Eventually(t, server.Ready, time.Second, time.Millisecond)

		_, err := NewClient(socketPath).Modules(t.Context())
		require.ErrorContains(t, err, "unknown action")

		cancel()
		require.NoError(t, <-done)
	})

	t.Run("recovers corrupt history database on Start and serves requests", func(t *testing.T) {
		t.Parallel()

		stateDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(stateDir, historyDBFileName), []byte("corrupt-history-bytes"), 0o600))

		var logBuf bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logBuf, nil))

		sup := newTestSupervisor(t, stateDir, 100*time.Millisecond, WithLogger(logger))
		socketPath := shortSocketPath(t)

		m, err := NewModule()(NewModuleParams{
			Supervisor:     sup,
			SocketPath:     socketPath,
			StateDirectory: stateDir,
		})
		require.NoError(t, err)
		require.NoError(t, m.Start(t.Context()), "Start must rebuild corrupt history.db instead of failing")
		assert.Contains(t, logBuf.String(), testCorruptDBLog)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- m.Serve(ctx) }()

		client := NewClient(socketPath)
		_, err = client.Start(t.Context(), processwire.StartRequest{
			ID:      "after-corrupt-start",
			UID:     testProcessUID,
			Command: []string{testTrueCommand},
		})
		require.NoError(t, err)
		waitForExit(t, sup, "after-corrupt-start")

		entries, err := client.List(t.Context())
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "after-corrupt-start", entries[0].ID)

		cancel()
		require.NoError(t, <-done)
		require.NoError(t, m.Stop(t.Context()))
	})

	t.Run("fails open when RecoverHistory hits an unrecoverable path error", func(t *testing.T) {
		t.Parallel()

		stateDir := t.TempDir()
		// A directory at history.db causes open to fail with EISDIR even when
		// tests run as root, exercising the non-corrupt fail-open path in Start.
		require.NoError(t, os.MkdirAll(filepath.Join(stateDir, historyDBFileName), 0o700))

		var logBuf bytes.Buffer

		logger := slog.New(slog.NewTextHandler(&logBuf, nil))

		sup := newTestSupervisor(t, stateDir, 100*time.Millisecond, WithLogger(logger))
		socketPath := shortSocketPath(t)

		m, err := NewModule()(NewModuleParams{
			Supervisor:     sup,
			SocketPath:     socketPath,
			StateDirectory: stateDir,
		})
		require.NoError(t, err)
		require.NoError(t, m.Start(t.Context()), "Start must fail open on unrecoverable RecoverHistory errors")
		assert.Contains(t, logBuf.String(), "recover process history failed")

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- m.Serve(ctx) }()

		require.NoError(t, NewClient(socketPath).Ping(t.Context()))

		cancel()
		require.NoError(t, <-done)
		require.NoError(t, m.Stop(t.Context()))
	})
}
