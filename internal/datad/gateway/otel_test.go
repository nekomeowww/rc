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
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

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
