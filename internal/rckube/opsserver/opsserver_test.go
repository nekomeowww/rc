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

package opsserver

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModule(t *testing.T) {
	t.Parallel()

	t.Run("gates /healthz on the readiness check", func(t *testing.T) {
		t.Parallel()

		var ready atomic.Bool

		m, err := NewModule()(NewModuleParams{Address: "127.0.0.1:0", Ready: ready.Load})
		require.NoError(t, err)
		require.NoError(t, m.Start(t.Context()))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- m.Serve(ctx) }()

		url := "http://" + m.listener.Addr().String() + "/healthz"
		get := func() int {
			request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
			require.NoError(t, err)

			response, err := http.DefaultClient.Do(request)
			require.NoError(t, err)

			_ = response.Body.Close()

			return response.StatusCode
		}

		assert.Equal(t, http.StatusServiceUnavailable, get())

		ready.Store(true)
		assert.Equal(t, http.StatusOK, get())

		cancel()
		require.NoError(t, <-done)
		require.NoError(t, m.Stop(t.Context()))
	})

	t.Run("fails Start when the address is taken", func(t *testing.T) {
		t.Parallel()

		first, err := NewModule()(NewModuleParams{Address: "127.0.0.1:0", Ready: func() bool { return true }})
		require.NoError(t, err)
		require.NoError(t, first.Start(t.Context()))
		t.Cleanup(func() { _ = first.Stop(context.Background()) })

		second, err := NewModule()(NewModuleParams{Address: first.listener.Addr().String(), Ready: func() bool { return true }})
		require.NoError(t, err)
		require.Error(t, second.Start(t.Context()))
	})
}
