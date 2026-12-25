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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

func TestServeModules(t *testing.T) {
	t.Parallel()

	report := podmanifest.ModuleReport{Modules: []podmanifest.ModuleStatus{{Name: "docker", State: podmanifest.ModuleRunning}}}
	socketPath := shortSocketPath(t)

	listener, err := Listen(socketPath)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- ServeModules(ctx, listener, func() podmanifest.ModuleReport { return report }) }()

	got, err := NewClient(socketPath).Modules(t.Context())
	require.NoError(t, err)
	assert.Equal(t, report, got)

	_, err = NewClient(socketPath).List(t.Context())
	require.ErrorContains(t, err, "unknown action", "only the Module table is served")

	cancel()
	require.NoError(t, <-done)
}
