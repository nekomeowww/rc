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

package gateway_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/pkg/execd"
)

func TestHTTPGatewayIPRateLimitAndBandwidthShaping(t *testing.T) {
	t.Parallel()

	const accessToken = "rate-limit-token-0123456789abcdef"

	payload := bytes.Repeat([]byte("a"), 512*1024) // 512 KiB
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/download" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)

			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	upstreamHost := strings.TrimPrefix(upstream.URL, "http://")
	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:    testSSHNamespace,
				Name:         testSSHWorkspace,
				Ready:        true,
				State:        testSSHStateRunning,
				ExecdAddress: upstreamHost,
				Address:      upstreamHost,
				AccessToken:  accessToken,
				Insecure:     true,
			},
		},
	}

	t.Run("PerIPRateLimitReturns429WhileExemptingHealthProbes", func(t *testing.T) {
		t.Parallel()

		gw := gateway.NewServer(resolver, nil, gateway.WithIPRateLimit(1, 2))
		ts := httptest.NewServer(gw.Handler())
		t.Cleanup(ts.Close)

		targetURL := ts.URL + "/namespaces/" + testSSHNamespace + "/workspaces/" + testSSHWorkspace + "/execd/ok"
		doGet := func(u string) int {
			t.Helper()

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
			require.NoError(t, err)
			req.Header.Set(execd.AccessTokenHeader, accessToken)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)

			defer func() { _ = resp.Body.Close() }()

			return resp.StatusCode
		}

		// Burst of 2 succeeds, 3rd immediate request is rate-limited with 429.
		assert.Equal(t, http.StatusOK, doGet(targetURL))
		assert.Equal(t, http.StatusOK, doGet(targetURL))
		assert.Equal(t, http.StatusTooManyRequests, doGet(targetURL))

		// Health probes remain exempt from per-IP rate limiting.
		assert.Equal(t, http.StatusOK, doGet(ts.URL+"/healthz"))
		assert.Equal(t, http.StatusOK, doGet(ts.URL+"/readyz"))
	})

	t.Run("BandwidthShapingSmoothlyThrottlesWithoutDropping", func(t *testing.T) {
		t.Parallel()

		// 1 MiB/s limit on 256 KiB payload with 64 KiB burst -> ~192 KiB paced (~180ms+).
		gw := gateway.NewServer(resolver, nil, gateway.WithBandwidthLimitBytesPerSec(1024*1024))
		ts := httptest.NewServer(gw.Handler())
		t.Cleanup(ts.Close)

		req, err := http.NewRequestWithContext(
			context.Background(),
			http.MethodGet,
			ts.URL+"/namespaces/"+testSSHNamespace+"/workspaces/"+testSSHWorkspace+"/execd/download",
			nil,
		)
		require.NoError(t, err)
		req.Header.Set(execd.AccessTokenHeader, accessToken)

		start := time.Now()
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)

		defer func() { _ = resp.Body.Close() }()

		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		elapsed := time.Since(start)

		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Len(t, body, len(payload), "throttled download must complete intact without dropping")
		assert.GreaterOrEqual(t, elapsed, 120*time.Millisecond, "download should be smoothly paced by bandwidth limiter")
	})
}
