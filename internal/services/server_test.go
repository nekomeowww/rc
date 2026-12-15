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

package services

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServer(t *testing.T) {
	t.Parallel()

	t.Run("healthz transitions with readiness and rejects non-read methods", func(t *testing.T) {
		t.Parallel()

		var (
			lc    net.ListenConfig
			ready atomic.Bool
		)

		listener, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)

		srv := New("", WithReadinessCheck(ready.Load))

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		errCh := make(chan error, 1)

		go func() {
			errCh <- srv.Serve(ctx, listener)
		}()

		baseURL := "http://" + listener.Addr().String()
		client := &http.Client{Timeout: 2 * time.Second}

		{
			req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/healthz", nil)
			require.NoError(t, reqErr)

			resp, doErr := client.Do(req)
			require.NoError(t, doErr)

			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			require.NoError(t, readErr)

			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "must return 503 before readiness check passes")
			assert.Equal(t, "starting\n", string(body))
		}

		ready.Store(true)

		{
			req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/healthz", nil)
			require.NoError(t, reqErr)

			resp, doErr := client.Do(req)
			require.NoError(t, doErr)

			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			require.NoError(t, readErr)

			assert.Equal(t, http.StatusOK, resp.StatusCode, "must return 200 once readiness check passes")
			assert.Equal(t, "ok\n", string(body))
		}

		{
			headReq, reqErr := http.NewRequestWithContext(context.Background(), http.MethodHead, baseURL+"/healthz", nil)
			require.NoError(t, reqErr)

			headResp, doErr := client.Do(headReq)
			require.NoError(t, doErr)

			_ = headResp.Body.Close()

			assert.Equal(t, http.StatusOK, headResp.StatusCode)

			postReq, reqErr := http.NewRequestWithContext(context.Background(), http.MethodPost, baseURL+"/healthz", nil)
			require.NoError(t, reqErr)

			postResp, doErr := client.Do(postReq)
			require.NoError(t, doErr)

			_ = postResp.Body.Close()

			assert.Equal(t, http.StatusMethodNotAllowed, postResp.StatusCode)
		}

		{
			// Optional pprof and metrics endpoints are disabled by default.
			pprofReq, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/debug/pprof/", nil)
			require.NoError(t, reqErr)

			pprofResp, doErr := client.Do(pprofReq)
			require.NoError(t, doErr)

			_ = pprofResp.Body.Close()
			assert.Equal(t, http.StatusNotFound, pprofResp.StatusCode)

			metricsReq, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/metrics", nil)
			require.NoError(t, reqErr)

			metricsResp, doErr := client.Do(metricsReq)
			require.NoError(t, doErr)

			_ = metricsResp.Body.Close()
			assert.Equal(t, http.StatusNotFound, metricsResp.StatusCode)
		}

		cancel()

		select {
		case serveErr := <-errCh:
			require.NoError(t, serveErr)
		case <-time.After(3 * time.Second):
			t.Fatal("operational services server did not shut down after context cancellation")
		}
	})

	t.Run("serves pprof and metrics endpoints when configured", func(t *testing.T) {
		t.Parallel()

		var lc net.ListenConfig

		listener, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)

		metricsHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("rc_test_metric 1\n"))
		})

		srv := New(
			"",
			WithReadinessCheck(func() bool { return true }),
			WithPprof(true),
			WithMetricsHandler(metricsHandler),
		)

		errCh := make(chan error, 1)

		go func() {
			errCh <- srv.Serve(t.Context(), listener)
		}()

		baseURL := "http://" + listener.Addr().String()
		client := &http.Client{Timeout: 2 * time.Second}

		{
			pprofReq, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/debug/pprof/", nil)
			require.NoError(t, reqErr)

			pprofResp, doErr := client.Do(pprofReq)
			require.NoError(t, doErr)

			_ = pprofResp.Body.Close()
			assert.Equal(t, http.StatusOK, pprofResp.StatusCode)
		}

		{
			metricsReq, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/metrics", nil)
			require.NoError(t, reqErr)

			metricsResp, doErr := client.Do(metricsReq)
			require.NoError(t, doErr)

			body, readErr := io.ReadAll(metricsResp.Body)
			_ = metricsResp.Body.Close()

			require.NoError(t, readErr)
			assert.Equal(t, http.StatusOK, metricsResp.StatusCode)
			assert.Equal(t, "rc_test_metric 1\n", string(body))
		}

		require.NoError(t, srv.Shutdown(context.Background()))

		select {
		case serveErr := <-errCh:
			require.NoError(t, serveErr)
		case <-time.After(3 * time.Second):
			t.Fatal("operational services server did not stop after Shutdown")
		}
	})
}
