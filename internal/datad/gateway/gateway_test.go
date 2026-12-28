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
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coder/websocket"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	procpb "github.com/nekomeowww/rc/apis/sdk/go/envd/process"
	"github.com/nekomeowww/rc/apis/sdk/go/envd/process/processconnect"
	"github.com/nekomeowww/rc/internal/datad/envdserver"
	"github.com/nekomeowww/rc/internal/datad/execdserver"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/metrics"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

type mapResolver struct {
	mu      sync.RWMutex
	targets map[string]gateway.Target
}

func (r *mapResolver) Resolve(_ context.Context, namespace, name string) (gateway.Target, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	t, ok := r.targets[namespace+"/"+name]
	if !ok {
		return gateway.Target{}, gateway.ErrNotFound
	}

	return t, nil
}

func TestGatewayRoutingAuthRotationAndStreaming(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	require.NoError(t, os.MkdirAll(homeDir, 0o755))

	td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
	ca := providerspiffe.NewTestCA(t, td)
	gwID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, "team-a", "ws-1")
	require.NoError(t, err)
	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)

	supervisor := rcsupervisor.New(filepath.Join(tmp, "state"), 2*time.Second, rcsupervisor.WithRoots(homeDir, tmp, filepath.Join(tmp, "run")))
	t.Cleanup(supervisor.Shutdown)

	dpServer := envdserver.NewServer(supervisor, homeDir, "agent")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	execdServer := execdserver.NewServer(supervisor, homeDir, homeDir, "agent")
	execdLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)

	go func() {
		errCh <- dpServer.ServeListener(ctx, ln, envdserver.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
		})
	}()

	execdErrCh := make(chan error, 1)

	go func() {
		execdErrCh <- execdServer.ServeListener(ctx, execdLn, execdserver.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
			WorkspaceDir:          homeDir,
		})
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-errCh)
		require.NoError(t, <-execdErrCh)
	})

	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			"team-a/ws-1": {
				Namespace:    "team-a",
				Name:         "ws-1",
				Ready:        true,
				State:        "Running",
				ExecdAddress: execdLn.Addr().String(),
				Address:      ln.Addr().String(),
				SPIFFEID:     wsID,
				AccessToken:  "secret-token-123456789012345678901234567890",
			},
			"team-a/suspended": {
				Namespace:   "team-a",
				Name:        "suspended",
				Ready:       false,
				State:       "Suspended",
				AccessToken: "secret-token-123456789012345678901234567890",
			},
		},
	}

	gw := gateway.NewServer(resolver, gwSrc)
	ts := httptest.NewServer(gw.Handler())
	t.Cleanup(ts.Close)

	wsBase := ts.URL + "/namespaces/team-a/workspaces/ws-1"

	// 404 for unknown workspace.
	resp, err := http.Get(ts.URL + "/namespaces/team-a/workspaces/missing/health")
	require.NoError(t, err)

	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	// 503 for suspended workspace.
	suspReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/namespaces/team-a/workspaces/suspended/files?path=a.txt", nil)
	suspReq.Header.Set("X-Access-Token", "secret-token-123456789012345678901234567890")
	resp, err = http.DefaultClient.Do(suspReq)
	require.NoError(t, err)

	_ = resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)

	// 204 for /health without token.
	resp, err = http.Get(wsBase + "/health")
	require.NoError(t, err)

	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)

	// 401 without token on /files.
	resp, err = http.Get(wsBase + "/files?path=hello.txt")
	require.NoError(t, err)

	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Upload with valid token.
	upReq, _ := http.NewRequest(http.MethodPost, wsBase+"/files?path=hello.txt", strings.NewReader("from gateway"))
	upReq.Header.Set("Content-Type", "application/octet-stream")
	upReq.Header.Set("X-Access-Token", "secret-token-123456789012345678901234567890")
	resp, err = http.DefaultClient.Do(upReq)
	require.NoError(t, err)

	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Download with signed URL (no X-Access-Token header).
	exp := time.Now().Add(time.Minute).Unix()
	sig := gateway.SignFileURL("hello.txt", "read", "user", "secret-token-123456789012345678901234567890", exp)
	resp, err = http.Get(fmt.Sprintf("%s/files?path=hello.txt&signature=%s&signature_expiration=%d", wsBase, sig, exp))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "from gateway", string(body))

	// Token rotation takes effect immediately.
	resolver.mu.Lock()
	rotated := resolver.targets["team-a/ws-1"]
	rotated.AccessToken = "rotated-token-987654321098765432109876543210"
	resolver.targets["team-a/ws-1"] = rotated
	resolver.mu.Unlock()

	oldReq, _ := http.NewRequest(http.MethodGet, wsBase+"/files?path=hello.txt", nil)
	oldReq.Header.Set("X-Access-Token", "secret-token-123456789012345678901234567890")
	resp, err = http.DefaultClient.Do(oldReq)
	require.NoError(t, err)

	_ = resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Streaming ConnectRPC Process.Start through the gateway with rotated token.
	procClient := processconnect.NewProcessClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, wsBase)))

	shellCmd, shellArgs := "/bin/sh", []string{"-c", "echo streamed-through-gateway"}
	if runtime.GOOS == "windows" {
		shellCmd, shellArgs = "cmd.exe", []string{"/C", "echo streamed-through-gateway"}
	}

	startCtx, callInfo := connect.NewClientContext(context.Background())
	callInfo.RequestHeader().Set("X-Access-Token", "rotated-token-987654321098765432109876543210")

	stream, err := procClient.Start(startCtx, &procpb.StartRequest{
		Process: &procpb.ProcessConfig{
			Cmd:  shellCmd,
			Args: shellArgs,
		},
	})
	require.NoError(t, err)

	defer func() { _ = stream.Close() }()

	var out strings.Builder

	for {
		msg, recvErr := stream.Receive()
		if errors.Is(recvErr, io.EOF) {
			break
		}

		require.NoError(t, recvErr)

		if d := msg.GetEvent().GetData(); d != nil {
			out.Write(d.GetStdout())
		}
	}

	assert.Contains(t, out.String(), "streamed-through-gateway")

	// Primary execd route through the same gateway with X-EXECD-ACCESS-TOKEN over mTLS.
	pingResp, err := http.Get(wsBase + "/execd/ping")
	require.NoError(t, err)

	_ = pingResp.Body.Close()
	assert.Equal(t, http.StatusOK, pingResp.StatusCode)

	execdReq, _ := http.NewRequest(http.MethodPost, wsBase+"/execd/command", strings.NewReader(`{"command":"echo via-execd-gateway"}`))
	execdReq.Header.Set("Content-Type", "application/json")
	execdReq.Header.Set("X-Execd-Access-Token", "rotated-token-987654321098765432109876543210")
	execdResp, err := http.DefaultClient.Do(execdReq)
	require.NoError(t, err)

	execdBody, _ := io.ReadAll(execdResp.Body)
	_ = execdResp.Body.Close()
	require.Equal(t, http.StatusOK, execdResp.StatusCode)
	assert.Contains(t, string(execdBody), "via-execd-gateway")
}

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

func TestGatewayTraceparentPropagationAndSkipper(t *testing.T) { //nolint:paralleltest // serial test (env/cwd/global state)
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()

	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))

	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
	})
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(telemetry.NewPropagator())

	var (
		mu                sync.Mutex
		upstreamTraceID   string
		upstreamSpanID    string
		upstreamRawHeader string
	)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extracted := telemetry.ExtractHTTPHeaders(r.Context(), r.Header)
		sc := trace.SpanContextFromContext(extracted)

		mu.Lock()
		upstreamRawHeader = r.Header.Get(telemetry.TraceparentHeader)

		if sc.IsValid() {
			upstreamTraceID = sc.TraceID().String()
			upstreamSpanID = sc.SpanID().String()
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	require.NoError(t, err)

	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			"team-otel/ws-1": {
				Namespace:    "team-otel",
				Name:         "ws-1",
				Ready:        true,
				ExecdAddress: upstreamURL.Host,
				AccessToken:  "secret-token",
				Insecure:     true,
			},
		},
	}

	gw := gateway.NewServer(resolver, nil)

	gwSrv := httptest.NewServer(gw.Handler())
	defer gwSrv.Close()

	const (
		incomingTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		incomingSpanID  = "00f067aa0ba902b7"
	)

	// 1. Proxied request propagates incoming traceparent through Echo v5 -> otelhttp -> upstream.
	req, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		gwSrv.URL+"/namespaces/team-otel/workspaces/ws-1/execd/files/info",
		nil,
	)
	require.NoError(t, err)
	req.Header.Set(execd.AccessTokenHeader, "secret-token")
	req.Header.Set(telemetry.TraceparentHeader, "00-"+incomingTraceID+"-"+incomingSpanID+"-01")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Gateway response header contains the active traceparent with the same trace ID.
	respTP := resp.Header.Get(telemetry.TraceparentHeader)
	require.NotEmpty(t, respTP)
	assert.Contains(t, respTP, "00-"+incomingTraceID+"-")

	// Upstream received a propagated traceparent with the same trace ID and a child span ID.
	mu.Lock()
	gotRaw := upstreamRawHeader
	gotTraceID := upstreamTraceID
	gotSpanID := upstreamSpanID
	mu.Unlock()

	require.NotEmpty(t, gotRaw)
	assert.Equal(t, incomingTraceID, gotTraceID)
	assert.NotEmpty(t, gotSpanID)
	assert.NotEqual(t, incomingSpanID, gotSpanID)

	// Verify both Echo server span and otelhttp client span were recorded under incomingTraceID.
	// ROOT CAUSE:
	// http.DefaultClient.Do returns once response headers are received, before the
	// test server handler goroutine finishes echo-otel's deferred span.End().
	// Wait briefly for the server goroutine to flush both spans to the in-memory exporter.
	var spans tracetest.SpanStubs

	require.Eventually(t, func() bool {
		spans = exporter.GetSpans()
		return len(spans) >= 2
	}, 2*time.Second, 10*time.Millisecond)

	var sawServer, sawClient bool

	for _, s := range spans {
		assert.Equal(t, incomingTraceID, s.SpanContext.TraceID().String())

		switch s.SpanKind {
		case trace.SpanKindServer:
			sawServer = true
		case trace.SpanKindClient:
			sawClient = true
		default:
		}
	}

	assert.True(t, sawServer, "expected Echo server span")
	assert.True(t, sawClient, "expected otelhttp client span")

	// 2. /healthz and /readyz are skipped by echo-otel.
	exporter.Reset()

	for _, probePath := range []string{"/healthz", "/readyz"} {
		probeReq, probeErr := http.NewRequestWithContext(context.Background(), http.MethodGet, gwSrv.URL+probePath, nil)
		require.NoError(t, probeErr)
		probeReq.Header.Set(telemetry.TraceparentHeader, "00-"+incomingTraceID+"-"+incomingSpanID+"-01")

		probeResp, probeErr := http.DefaultClient.Do(probeReq)
		require.NoError(t, probeErr)

		_ = probeResp.Body.Close()
		require.Equal(t, http.StatusOK, probeResp.StatusCode)
		assert.Empty(t, probeResp.Header.Get(telemetry.TraceparentHeader), "probe %s should not emit traceparent", probePath)
	}

	assert.Empty(t, exporter.GetSpans(), "health probes should not record spans")
}

func TestHTTPGatewayMetrics(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	gm, err := metrics.NewGatewayMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok-payload")
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	require.NoError(t, err)

	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			"team-metrics/ws-metrics": {
				Namespace:    "team-metrics",
				Name:         "ws-metrics",
				Ready:        true,
				Address:      upstreamURL.Host,
				ExecdAddress: upstreamURL.Host,
				AccessToken:  "valid-token-value",
				Insecure:     true,
			},
			"team-metrics/ws-suspended": {
				Namespace:   "team-metrics",
				Name:        "ws-suspended",
				Ready:       false,
				State:       "Starting",
				AccessToken: "valid-token-value",
				Insecure:    true,
			},
		},
	}

	gw := gateway.NewServer(resolver, nil, gateway.WithMetrics(gm))

	srv := httptest.NewServer(gw.Handler())
	defer srv.Close()

	// 1. Authorized execd request -> 2xx
	req1, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		srv.URL+"/namespaces/team-metrics/workspaces/ws-metrics/execd/files/info",
		nil,
	)
	require.NoError(t, err)
	req1.Header.Set(execd.AccessTokenHeader, "valid-token-value")
	resp1, err := http.DefaultClient.Do(req1)
	require.NoError(t, err)

	_, _ = io.Copy(io.Discard, resp1.Body)
	require.NoError(t, resp1.Body.Close())
	assert.Equal(t, http.StatusOK, resp1.StatusCode)

	// 2. Unauthorized envd request -> auth_failed + auth_failed error counter
	req2, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		srv.URL+"/namespaces/team-metrics/workspaces/ws-metrics/envd/files",
		nil,
	)
	require.NoError(t, err)
	req2.Header.Set(envd.AccessTokenHeader, "wrong-token")
	resp2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)

	_, _ = io.Copy(io.Discard, resp2.Body)
	require.NoError(t, resp2.Body.Close())
	assert.Equal(t, http.StatusUnauthorized, resp2.StatusCode)

	// 3. Unknown workspace request -> 4xx + not_found error counter
	req3, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		srv.URL+"/namespaces/team-metrics/workspaces/missing/envd/health",
		nil,
	)
	require.NoError(t, err)
	resp3, err := http.DefaultClient.Do(req3)
	require.NoError(t, err)

	_, _ = io.Copy(io.Discard, resp3.Body)
	require.NoError(t, resp3.Body.Close())
	assert.Equal(t, http.StatusNotFound, resp3.StatusCode)

	// 4. Not-ready workspace request -> 503 + not_ready error counter
	req4, err := http.NewRequestWithContext(
		context.Background(),
		http.MethodGet,
		srv.URL+"/namespaces/team-metrics/workspaces/ws-suspended/envd/files",
		nil,
	)
	require.NoError(t, err)
	req4.Header.Set(envd.AccessTokenHeader, "valid-token-value")
	resp4, err := http.DefaultClient.Do(req4)
	require.NoError(t, err)

	_, _ = io.Copy(io.Discard, resp4.Body)
	require.NoError(t, resp4.Body.Close())
	assert.Equal(t, http.StatusServiceUnavailable, resp4.StatusCode)

	collected := collectGatewayMetrics(t, reader)

	// Active connections returned to 0 for both protocols
	activeM := collected[metrics.MetricDatadConnectionActive]
	execdActive, found := findGWInt64DP(
		t,
		activeM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolExecd),
	)
	require.True(t, found)
	assert.Equal(t, int64(0), execdActive.Value)

	// Requests recorded with status class and request type
	reqsM := collected[metrics.MetricDatadRequests]
	execdReq, found := findGWInt64DP(
		t,
		reqsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolExecd),
		metrics.AttrDatadStatus.String("2xx"),
		metrics.AttrDatadRequestType.String("files"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), execdReq.Value)

	envdUnauth, found := findGWInt64DP(
		t,
		reqsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadStatus.String(metrics.RequestStatusAuthFailed),
		metrics.AttrDatadRequestType.String("files"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), envdUnauth.Value)

	envdNotFound, found := findGWInt64DP(
		t,
		reqsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadStatus.String("4xx"),
		metrics.AttrDatadRequestType.String("health"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), envdNotFound.Value)

	// Dedicated error counter breaks down auth_failed, not_found, and not_ready
	// without multiplying duration histogram buckets.
	errsM := collected[metrics.MetricDatadErrors]
	authErrDP, found := findGWInt64DP(
		t,
		errsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadErrorReason.String(metrics.DatadErrorAuthFailed),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), authErrDP.Value)

	notFoundErrDP, found := findGWInt64DP(
		t,
		errsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadErrorReason.String(metrics.DatadErrorNotFound),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), notFoundErrDP.Value)

	notReadyErrDP, found := findGWInt64DP(
		t,
		errsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadErrorReason.String(metrics.DatadErrorNotReady),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), notReadyErrDP.Value)

	// Upstream connect duration recorded for execd
	connDurM := collected[metrics.MetricDatadConnectionDuration]
	upDur, found := findGWHistDP(
		t,
		connDurM.Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolExecd),
		metrics.AttrDatadPhase.String(metrics.PhaseUpstreamConnect),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), upDur.Count)

	// Transmit bytes recorded for execd response payload
	ioM := collected[metrics.MetricDatadIO]
	txDP, found := findGWInt64DP(
		t,
		ioM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolExecd),
		metrics.AttrNetworkIODirection.String(metrics.IODirectionTransmit),
	)
	require.True(t, found)
	assert.Equal(t, int64(len("ok-payload")), txDP.Value)
}

func TestGatewaySPIFFEMTLSProxyAndPeerVerification(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	ca := providerspiffe.NewTestCA(t, td)

	gwID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, testNamespace, testWorkspaceName)
	require.NoError(t, err)
	wrongWsID, err := providerspiffe.WorkspaceID(td, testNamespace, "dev-impostor")
	require.NoError(t, err)

	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)
	wrongWsSrc := ca.CreateX509Source(t, wrongWsID)

	startUpstream := func(src providerspiffe.X509Source) string {
		ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, listenErr)

		tlsLn := tls.NewListener(ln, providerspiffe.MTLSServerConfig(src, gwID, nil))
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)

		srv := &http.Server{
			Protocols: protocols,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("ok:" + r.URL.Path))
			}),
		}

		go func() { _ = srv.Serve(tlsLn) }()

		t.Cleanup(func() { _ = srv.Close() })

		return ln.Addr().String()
	}

	validAddr := startUpstream(wsSrc)
	impostorAddr := startUpstream(wrongWsSrc)

	const accessToken = "0123456789abcdef0123456789abcdef"

	resolver := staticResolver(map[string]gateway.Target{
		testWorkspaceKey: {
			Namespace:   testNamespace,
			Name:        testWorkspaceName,
			Ready:       true,
			Address:     validAddr,
			SPIFFEID:    wsID,
			AccessToken: accessToken,
		},
		"team-a/dev-spoofed": {
			Namespace:   testNamespace,
			Name:        "dev-spoofed",
			Ready:       true,
			Address:     impostorAddr,
			SPIFFEID:    wsID, // Gateway expects dev-1, but upstream presents dev-impostor!
			AccessToken: accessToken,
		},
	})

	gw := gateway.NewServer(resolver, gwSrc)

	// ROOT CAUSE:
	//
	// net/http ignores Transport.TLSHandshakeTimeout when a custom DialTLSContext
	// is configured and detaches dial cancellation via context.WithoutCancel.
	// A silent peer held the handshake goroutine and TCP socket open indefinitely
	// until the gateway applied its own deadline to tlsConn.HandshakeContext.
	t.Run("times out a stalled SPIFFE handshake", func(t *testing.T) {
		t.Parallel()

		ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, listenErr)

		t.Cleanup(func() { _ = ln.Close() })

		type peerResult struct {
			bytesRead int64
			err       error
		}

		peerDone := make(chan peerResult, 1)

		go func() {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				peerDone <- peerResult{err: acceptErr}
				return
			}

			defer func() { _ = conn.Close() }()

			// Bound the read so a regression cannot leak the test goroutine.
			_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))

			// Read ClientHello bytes without sending ServerHello so TLS stalls
			// until the gateway enforces its 10s handshake timeout and closes.
			n, copyErr := io.Copy(io.Discard, conn)
			peerDone <- peerResult{bytesRead: n, err: copyErr}
		}()

		target := resolver[testWorkspaceKey]
		target.Address = ln.Addr().String()
		server := gateway.NewServer(staticResolver{testWorkspaceKey: target}, gwSrc)

		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()

		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/namespaces/team-a/workspaces/dev-1/health", nil)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		require.NoError(t, ctx.Err(), "the handshake must time out before the caller")
		assert.Equal(t, http.StatusBadGateway, rec.Code)

		select {
		case res := <-peerDone:
			require.NoError(t, res.err, "gateway should close the stalled connection")
			assert.Positive(t, res.bytesRead, "gateway should send a TLS ClientHello")
		case <-time.After(2 * time.Second):
			require.Fail(t, "timed out waiting for gateway to close stalled upstream connection")
		}
	})

	t.Run("valid SPIFFE mTLS request succeeds", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/namespaces/team-a/workspaces/dev-1/health", nil)
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		body, readErr := io.ReadAll(rec.Body)
		require.NoError(t, readErr)
		require.Equal(t, "ok:/health", string(body))
	})

	t.Run("mismatched server SPIFFE ID is rejected with 502", func(t *testing.T) {
		t.Parallel()

		req := httptest.NewRequest(http.MethodGet, "/namespaces/team-a/workspaces/dev-spoofed/health", nil)
		rec := httptest.NewRecorder()
		gw.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadGateway, rec.Code)
	})
}

func TestGatewaySPIFFEMTLSWebSocketUpgrade(t *testing.T) {
	t.Parallel()

	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	ca := providerspiffe.NewTestCA(t, td)

	gwID := spiffeid.RequireFromString("spiffe://cluster.example.com/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, testNamespace, testWorkspaceName)
	require.NoError(t, err)
	wrongWsID, err := providerspiffe.WorkspaceID(td, testNamespace, "dev-impostor")
	require.NoError(t, err)

	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)
	wrongWsSrc := ca.CreateX509Source(t, wrongWsID)

	startUpstream := func(src providerspiffe.X509Source) string {
		ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, listenErr)

		srvCtx, srvCancel := context.WithCancel(context.Background())

		var wg sync.WaitGroup

		tlsLn := tls.NewListener(ln, providerspiffe.MTLSServerConfig(src, gwID, nil))
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetHTTP2(true)

		mux := http.NewServeMux()
		mux.HandleFunc("/pty", func(w http.ResponseWriter, r *http.Request) {
			assert.Empty(t, r.Header.Get(execd.AccessTokenHeader))
			assert.Empty(t, r.Header.Get(envd.AccessTokenHeader))
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.Equal(t, "HTTP/1.1", r.Proto)

			conn, acceptErr := websocket.Accept(w, r, &websocket.AcceptOptions{
				InsecureSkipVerify: true,
			})
			if acceptErr != nil {
				return
			}

			wg.Add(1)
			defer wg.Done()
			defer func() { _ = conn.CloseNow() }()

			for {
				msgType, payload, readErr := conn.Read(srvCtx)
				if readErr != nil {
					return
				}

				writeErr := conn.Write(srvCtx, msgType, append([]byte("echo:"), payload...))
				if writeErr != nil {
					return
				}
			}
		})
		mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, r.Proto)
		})

		srv := &http.Server{
			Protocols: protocols,
			Handler:   mux,
			BaseContext: func(net.Listener) context.Context {
				return srvCtx
			},
		}

		go func() { _ = srv.Serve(tlsLn) }()

		t.Cleanup(func() {
			srvCancel()

			_ = srv.Close()

			wg.Wait()
		})

		return ln.Addr().String()
	}

	validAddr := startUpstream(wsSrc)
	impostorAddr := startUpstream(wrongWsSrc)

	const accessToken = "0123456789abcdef0123456789abcdef"

	resolver := staticResolver(map[string]gateway.Target{
		testWorkspaceKey: {
			Namespace:    testNamespace,
			Name:         testWorkspaceName,
			Ready:        true,
			ExecdAddress: validAddr,
			SPIFFEID:     wsID,
			AccessToken:  accessToken,
		},
		"team-a/dev-spoofed": {
			Namespace:    testNamespace,
			Name:         "dev-spoofed",
			Ready:        true,
			ExecdAddress: impostorAddr,
			SPIFFEID:     wsID,
			AccessToken:  accessToken,
		},
	})

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	gm, err := metrics.NewGatewayMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	gw := gateway.NewServer(
		resolver,
		gwSrc,
		gateway.WithMetrics(gm),
		gateway.WithBandwidthLimitBytesPerSec(1024*1024),
	)
	ts := httptest.NewServer(gw.Handler())
	t.Cleanup(ts.Close)

	wsBaseURL := "ws" + strings.TrimPrefix(ts.URL, "http")

	t.Run("websocket upgrade succeeds over SPIFFE mTLS", func(t *testing.T) {
		t.Parallel()

		wsTransport := &http.Transport{}
		t.Cleanup(wsTransport.CloseIdleConnections)

		wsClient := &http.Client{Transport: wsTransport}

		// NOTICE: coder/websocket documents that callers never need to close the
		// handshake response body Dial returns.
		// Source: https://github.com/coder/websocket/blob/v1.8.17/dial.go#L111
		conn, resp, dialErr := websocket.Dial( //nolint:bodyclose // see NOTICE above
			t.Context(),
			wsBaseURL+"/namespaces/team-a/workspaces/dev-1/execd/pty",
			&websocket.DialOptions{
				HTTPClient: wsClient,
				HTTPHeader: http.Header{
					execd.AccessTokenHeader: []string{accessToken},
				},
			},
		)
		require.NoError(t, dialErr)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)

		err = conn.Write(t.Context(), websocket.MessageText, []byte("hello-mtls-ws"))
		require.NoError(t, err)

		msgType, payload, err := conn.Read(t.Context())
		require.NoError(t, err)
		assert.Equal(t, websocket.MessageText, msgType)
		assert.Equal(t, "echo:hello-mtls-ws", string(payload))

		require.NoError(t, conn.Close(websocket.StatusNormalClosure, "done"))
	})

	t.Run("multi-token Connection header upgrades over HTTP/1.1", func(t *testing.T) {
		t.Parallel()

		gwAddr := strings.TrimPrefix(ts.URL, "http://")
		conn, dialErr := net.Dial("tcp", gwAddr)
		require.NoError(t, dialErr)
		t.Cleanup(func() { _ = conn.Close() })

		rawReq := strings.Join([]string{
			"GET /namespaces/team-a/workspaces/dev-1/execd/pty HTTP/1.1",
			"Host: " + gwAddr,
			"Connection: keep-alive, Upgrade",
			"Upgrade: websocket",
			"Sec-WebSocket-Version: 13",
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==",
			execd.AccessTokenHeader + ": " + accessToken,
			"",
			"",
		}, "\r\n")

		_, writeErr := io.WriteString(conn, rawReq)
		require.NoError(t, writeErr)

		statusLine, readErr := bufio.NewReader(conn).ReadString('\n')
		require.NoError(t, readErr)
		assert.Contains(t, statusLine, "HTTP/1.1 101 Switching Protocols")
	})

	t.Run("non-upgrade mTLS request still negotiates HTTP/2.0", func(t *testing.T) {
		t.Parallel()

		transport := &http.Transport{}
		t.Cleanup(transport.CloseIdleConnections)

		client := &http.Client{Transport: transport}
		req, reqErr := http.NewRequestWithContext(
			t.Context(),
			http.MethodGet,
			ts.URL+"/namespaces/team-a/workspaces/dev-1/execd/ping",
			nil,
		)
		require.NoError(t, reqErr)

		resp, doErr := client.Do(req)
		require.NoError(t, doErr)

		defer func() { _ = resp.Body.Close() }()

		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, "HTTP/2.0", string(body))
	})

	t.Run("unauthorized websocket upgrade is rejected", func(t *testing.T) {
		t.Parallel()

		wsTransport := &http.Transport{}
		t.Cleanup(wsTransport.CloseIdleConnections)

		wsClient := &http.Client{Transport: wsTransport}

		conn, resp, dialErr := websocket.Dial(
			t.Context(),
			wsBaseURL+"/namespaces/team-a/workspaces/dev-1/execd/pty",
			&websocket.DialOptions{
				HTTPClient: wsClient,
				HTTPHeader: http.Header{
					execd.AccessTokenHeader: []string{"wrong-token"},
				},
			},
		)
		if conn != nil {
			_ = conn.CloseNow()
		}

		require.Error(t, dialErr)
		require.NotNil(t, resp)

		defer func() { _ = resp.Body.Close() }()

		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	})

	t.Run("mismatched SPIFFE peer ID on websocket upgrade is rejected", func(t *testing.T) {
		t.Parallel()

		wsTransport := &http.Transport{}
		t.Cleanup(wsTransport.CloseIdleConnections)

		wsClient := &http.Client{Transport: wsTransport}

		conn, resp, dialErr := websocket.Dial(
			t.Context(),
			wsBaseURL+"/namespaces/team-a/workspaces/dev-spoofed/execd/pty",
			&websocket.DialOptions{
				HTTPClient: wsClient,
				HTTPHeader: http.Header{
					execd.AccessTokenHeader: []string{accessToken},
				},
			},
		)
		if conn != nil {
			_ = conn.CloseNow()
		}

		require.Error(t, dialErr)
		require.NotNil(t, resp)

		defer func() { _ = resp.Body.Close() }()

		assert.Equal(t, http.StatusBadGateway, resp.StatusCode)
	})
}

type staticResolver map[string]gateway.Target

func (r staticResolver) Resolve(_ context.Context, namespace, name string) (gateway.Target, error) {
	if t, ok := r[namespace+"/"+name]; ok {
		return t, nil
	}

	return gateway.Target{}, gateway.ErrNotFound
}
