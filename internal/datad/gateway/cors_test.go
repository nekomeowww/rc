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
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
)

func TestHTTPGatewayCORS(t *testing.T) {
	t.Parallel()

	const (
		allowedOrigin = "https://app.example.com"
		deniedOrigin  = "https://evil.example.com"
		accessToken   = "cors-test-token-0123456789abcdef"
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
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

	gw := gateway.NewServer(resolver, nil, gateway.WithCORSAllowedOrigins([]string{allowedOrigin}))
	ts := httptest.NewServer(gw.Handler())
	t.Cleanup(ts.Close)

	// 1. Preflight OPTIONS for execd succeeds without auth headers.
	preReq, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodOptions,
		ts.URL+"/namespaces/"+testSSHNamespace+"/workspaces/"+testSSHWorkspace+"/execd/command",
		nil,
	)
	require.NoError(t, err)
	preReq.Header.Set("Origin", allowedOrigin)
	preReq.Header.Set("Access-Control-Request-Method", http.MethodPost)
	preReq.Header.Set("Access-Control-Request-Headers", execd.AccessTokenHeader+", Content-Type")

	preResp, err := http.DefaultClient.Do(preReq)
	require.NoError(t, err)

	defer func() { _ = preResp.Body.Close() }()

	assert.Equal(t, http.StatusNoContent, preResp.StatusCode)
	assert.Equal(t, allowedOrigin, preResp.Header.Get("Access-Control-Allow-Origin"))
	assert.Contains(t, preResp.Header.Get("Access-Control-Allow-Headers"), execd.AccessTokenHeader)
	assert.Contains(t, preResp.Header.Get("Access-Control-Allow-Headers"), envd.AccessTokenHeader)
	assert.Contains(t, preResp.Header.Get("Access-Control-Allow-Headers"), "Connect-Protocol-Version")

	// 2. Actual proxied request carries Access-Control-Allow-Origin for allowed origin.
	req, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodPost,
		ts.URL+"/namespaces/"+testSSHNamespace+"/workspaces/"+testSSHWorkspace+"/execd/command",
		nil,
	)
	require.NoError(t, err)
	req.Header.Set("Origin", allowedOrigin)
	req.Header.Set(execd.AccessTokenHeader, accessToken)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, allowedOrigin, resp.Header.Get("Access-Control-Allow-Origin"))

	// 3. Disallowed origin does not receive Access-Control-Allow-Origin.
	badReq, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodOptions,
		ts.URL+"/namespaces/"+testSSHNamespace+"/workspaces/"+testSSHWorkspace+"/envd/files",
		nil,
	)
	require.NoError(t, err)
	badReq.Header.Set("Origin", deniedOrigin)
	badReq.Header.Set("Access-Control-Request-Method", http.MethodGet)

	badResp, err := http.DefaultClient.Do(badReq)
	require.NoError(t, err)

	defer func() { _ = badResp.Body.Close() }()

	assert.Empty(t, badResp.Header.Get("Access-Control-Allow-Origin"))

	// 4. Disabled by default when WithCORSAllowedOrigins is not set.
	noCORSGW := gateway.NewServer(resolver, nil)
	noCORSTS := httptest.NewServer(noCORSGW.Handler())
	t.Cleanup(noCORSTS.Close)

	defaultReq, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		noCORSTS.URL+"/healthz",
		nil,
	)
	require.NoError(t, err)
	defaultReq.Header.Set("Origin", allowedOrigin)

	defaultResp, err := http.DefaultClient.Do(defaultReq)
	require.NoError(t, err)

	defer func() { _ = defaultResp.Body.Close() }()

	assert.Equal(t, http.StatusOK, defaultResp.StatusCode)
	assert.Empty(t, defaultResp.Header.Get("Access-Control-Allow-Origin"))
}
