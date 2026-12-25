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
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

func TestServeModules(t *testing.T) {
	t.Parallel()

	report := podmanifest.ModuleReport{Modules: []podmanifest.ModuleStatus{{Name: "docker", State: podmanifest.ModuleRunning}}}

	serve := func(t *testing.T) (string, context.CancelFunc, <-chan error) {
		t.Helper()

		socketPath := shortSocketPath(t)

		listener, err := Listen(socketPath)
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- ServeModules(ctx, listener, func() podmanifest.ModuleReport { return report }) }()

		return socketPath, cancel, done
	}

	t.Run("serves only the Module table", func(t *testing.T) {
		t.Parallel()

		socketPath, cancel, done := serve(t)

		got, err := NewClient(socketPath).Modules(t.Context())
		require.NoError(t, err)
		assert.Equal(t, report, got)

		_, err = NewClient(socketPath).List(t.Context())
		require.ErrorContains(t, err, "unknown action", "only the Module table is served")

		cancel()
		require.NoError(t, <-done)
	})

	// ROOT CAUSE:
	//
	// Ending ctx closed only the listener. A handler blocked in ReadBytes on
	// a client that never sent a full request line, so ServeModules waited
	// for it forever and `rc-kube run` never returned after its Runner
	// stopped, not even with a required Module failure.
	//
	// Ending ctx now closes every open connection too.
	t.Run("returns on shutdown while a client sends nothing", func(t *testing.T) {
		t.Parallel()

		socketPath, cancel, done := serve(t)

		var dialer net.Dialer

		idle, err := dialer.DialContext(t.Context(), "unix", socketPath)
		require.NoError(t, err)

		t.Cleanup(func() { _ = idle.Close() })

		// The listener accepts in order, so the idle connection has a
		// handler once a later request is answered.
		_, err = NewClient(socketPath).Modules(t.Context())
		require.NoError(t, err)

		cancel()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("ServeModules did not return while a client sent nothing")
		}
	})
}
