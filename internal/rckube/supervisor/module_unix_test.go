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
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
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

		m, err := NewModule()(NewModuleParams{
			Supervisor:     newTestSupervisor(t, t.TempDir(), 100*time.Millisecond),
			SocketPath:     socketPath,
			StateDirectory: t.TempDir(),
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
}
