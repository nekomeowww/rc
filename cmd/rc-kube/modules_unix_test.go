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

package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

func TestModulesCommandListing(t *testing.T) {
	t.Parallel()

	socketFile, err := os.CreateTemp("/tmp", "rc-modules-*.sock")
	require.NoError(t, err)

	socketPath := socketFile.Name()
	require.NoError(t, socketFile.Close())
	require.NoError(t, os.Remove(socketPath))
	t.Cleanup(func() { _ = os.Remove(socketPath) })

	report := podmanifest.ModuleReport{Modules: []podmanifest.ModuleStatus{
		{Name: supervisorName, Container: podmanifest.RuntimeContainerName, Required: true, State: podmanifest.ModuleRunning, Since: time.Now().Add(-41 * time.Second)},
		{Name: execdName, Container: podmanifest.RuntimeContainerName, Required: true, State: podmanifest.ModuleDisabled, Reason: podmanifest.ReasonNotInManifest, Since: time.Now()},
	}}

	server := rcsupervisor.NewServer(
		rcsupervisor.New(t.TempDir(), time.Second),
		rcsupervisor.WithModuleReport(func() podmanifest.ModuleReport { return report }),
	)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- server.Serve(ctx, socketPath) }()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	require.Eventually(t, server.Ready, time.Second, time.Millisecond)

	t.Run("prints the Module table", func(t *testing.T) {
		t.Parallel()

		out, err := runModulesCommand(t, "--socket", socketPath)
		require.NoError(t, err)
		assert.Contains(t, out, "NAME")
		assert.Contains(t, out, "REQUIRED")
		assert.Regexp(t, `supervisor\s+rc-kube\s+yes\s+Running\s+4[12]s`, out)
		assert.Regexp(t, `execd\s+rc-kube\s+yes\s+Disabled\s+NotInManifest`, out)
	})

	t.Run("prints the Module table as JSON", func(t *testing.T) {
		t.Parallel()

		out, err := runModulesCommand(t, "--socket", socketPath, "-o", "json")
		require.NoError(t, err)

		var got podmanifest.ModuleReport
		require.NoError(t, json.Unmarshal([]byte(out), &got), out)
		require.Len(t, got.Modules, 2)
		assert.Equal(t, podmanifest.ModuleRunning, got.Modules[0].State)
	})
}
