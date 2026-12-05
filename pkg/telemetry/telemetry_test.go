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

package telemetry_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/nekomeowww/rc/pkg/telemetry"
)

const (
	envOTLPEndpoint  = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envOTLPProtocol  = "OTEL_EXPORTER_OTLP_PROTOCOL"
	envBoolTrue      = "true"
	testCollectorURL = "http://collector.example.com:4318"
)

func mapLookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func saveAndRestoreGlobals(t *testing.T) {
	t.Helper()
	prevTP := otel.GetTracerProvider()
	prevMP := otel.GetMeterProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetMeterProvider(prevMP)
		otel.SetTextMapPropagator(prevProp)
	})
}

func TestLoadEnvConfig(t *testing.T) {
	t.Run("defaults when empty", func(t *testing.T) {
		cfg := telemetry.LoadEnvConfig(mapLookup(nil))
		assert.False(t, cfg.Disabled)
		assert.False(t, cfg.TracesEnabled())
		assert.False(t, cfg.MetricsEnabled())
		assert.Equal(t, "rc-default", cfg.EffectiveServiceName("rc-default"))

		traceProto, err := cfg.EffectiveTracesProtocol()
		require.NoError(t, err)
		assert.Equal(t, telemetry.ProtocolHTTPProtobuf, traceProto)

		metricProto, err := cfg.EffectiveMetricsProtocol()
		require.NoError(t, err)
		assert.Equal(t, telemetry.ProtocolHTTPProtobuf, metricProto)
	})

	t.Run("parses shared and signal-specific overrides", func(t *testing.T) {
		cfg := telemetry.LoadEnvConfig(mapLookup(map[string]string{
			"OTEL_SERVICE_NAME":                   "custom-svc",
			envOTLPEndpoint:                       testCollectorURL,
			"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT":  "http://traces.example.com:4318/v1/traces",
			"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT": "metrics.example.com:4317",
			envOTLPProtocol:                       "http/protobuf",
			"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL": "grpc",
			"OTEL_EXPORTER_OTLP_INSECURE":         "false",
			"OTEL_EXPORTER_OTLP_METRICS_INSECURE": envBoolTrue,
			"OTEL_RESOURCE_ATTRIBUTES":            "deployment.environment=test,team=platform",
		}))

		assert.Equal(t, "custom-svc", cfg.EffectiveServiceName("fallback"))
		assert.True(t, cfg.TracesEnabled())
		assert.True(t, cfg.MetricsEnabled())

		traceEP, traceSpecific := cfg.EffectiveTracesEndpoint()
		assert.Equal(t, "http://traces.example.com:4318/v1/traces", traceEP)
		assert.True(t, traceSpecific)

		metricEP, metricSpecific := cfg.EffectiveMetricsEndpoint()
		assert.Equal(t, "metrics.example.com:4317", metricEP)
		assert.True(t, metricSpecific)

		traceProto, err := cfg.EffectiveTracesProtocol()
		require.NoError(t, err)
		assert.Equal(t, telemetry.ProtocolHTTPProtobuf, traceProto)

		metricProto, err := cfg.EffectiveMetricsProtocol()
		require.NoError(t, err)
		assert.Equal(t, telemetry.ProtocolGRPC, metricProto)

		assert.False(t, cfg.EffectiveTracesInsecure())
		assert.True(t, cfg.EffectiveMetricsInsecure())
	})

	t.Run("respects OTEL_SDK_DISABLED and none exporters", func(t *testing.T) {
		disabled := telemetry.LoadEnvConfig(mapLookup(map[string]string{
			"OTEL_SDK_DISABLED": envBoolTrue,
			envOTLPEndpoint:     testCollectorURL,
		}))
		assert.True(t, disabled.Disabled)
		assert.False(t, disabled.TracesEnabled())
		assert.False(t, disabled.MetricsEnabled())

		tracesOnly := telemetry.LoadEnvConfig(mapLookup(map[string]string{
			envOTLPEndpoint:         testCollectorURL,
			"OTEL_METRICS_EXPORTER": "none",
		}))
		assert.True(t, tracesOnly.TracesEnabled())
		assert.False(t, tracesOnly.MetricsEnabled())

		metricsOnly := telemetry.LoadEnvConfig(mapLookup(map[string]string{
			envOTLPEndpoint:        testCollectorURL,
			"OTEL_TRACES_EXPORTER": "none",
		}))
		assert.False(t, metricsOnly.TracesEnabled())
		assert.True(t, metricsOnly.MetricsEnabled())
	})

	t.Run("rejects unsupported protocol", func(t *testing.T) {
		cfg := telemetry.LoadEnvConfig(mapLookup(map[string]string{
			envOTLPProtocol: "thrift",
		}))
		_, err := cfg.EffectiveTracesProtocol()
		require.Error(t, err)
	})
}

func TestInitDisabledAndNoEndpoint(t *testing.T) {
	saveAndRestoreGlobals(t)

	// Start with an empty propagator so we can verify Init installs W3C.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

	shutdown, err := telemetry.Init(context.Background(), telemetry.Config{
		ServiceName: "rc-test",
		EnvLookup:   mapLookup(nil),
	})
	require.NoError(t, err)
	require.NotNil(t, shutdown)

	fields := otel.GetTextMapPropagator().Fields()
	assert.Contains(t, fields, "traceparent")
	assert.Contains(t, fields, "baggage")

	require.NoError(t, shutdown(context.Background()))

	// Explicitly disabled even with endpoint set.
	shutdown2, err := telemetry.Init(context.Background(), telemetry.Config{
		ServiceName: "rc-test",
		EnvLookup: mapLookup(map[string]string{
			"OTEL_SDK_DISABLED": envBoolTrue,
			envOTLPEndpoint:     "http://127.0.0.1:4318",
		}),
	})
	require.NoError(t, err)
	require.NoError(t, shutdown2(context.Background()))
}

func TestInitHTTPAndShutdown(t *testing.T) {
	saveAndRestoreGlobals(t)

	var traceRequests atomic.Int32
	var metricRequests atomic.Int32
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/traces":
			traceRequests.Add(1)
		case "/v1/metrics":
			metricRequests.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	ctx := context.Background()
	shutdown, err := telemetry.Init(ctx, telemetry.Config{
		ServiceName:    "rc-test-http",
		ServiceVersion: "0.0.1-test",
		EnvLookup: mapLookup(map[string]string{
			envOTLPEndpoint:            collector.URL,
			envOTLPProtocol:            telemetry.ProtocolHTTPProtobuf,
			"OTEL_RESOURCE_ATTRIBUTES": "deployment.environment=unit",
		}),
	})
	require.NoError(t, err)
	require.NotNil(t, shutdown)

	_, span := otel.Tracer("telemetry-test").Start(ctx, "test-span")
	span.End()

	shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, shutdown(shutdownCtx))
	// Shutdown must be idempotent.
	require.NoError(t, shutdown(shutdownCtx))

	assert.GreaterOrEqual(t, traceRequests.Load(), int32(1))
	assert.GreaterOrEqual(t, metricRequests.Load(), int32(1))
}

func TestInitGRPCAndShutdown(t *testing.T) {
	saveAndRestoreGlobals(t)

	ctx := context.Background()
	shutdown, err := telemetry.Init(ctx, telemetry.Config{
		ServiceName: "rc-test-grpc",
		EnvLookup: mapLookup(map[string]string{
			envOTLPEndpoint:               "127.0.0.1:4317",
			envOTLPProtocol:               telemetry.ProtocolGRPC,
			"OTEL_EXPORTER_OTLP_INSECURE": envBoolTrue,
		}),
	})
	require.NoError(t, err)
	require.NotNil(t, shutdown)

	shutdownCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	// No collector is listening on :4317, so shutdown may return a flush/connect
	// error on deadline, but must not panic or hang past shutdownCtx.
	_ = shutdown(shutdownCtx)
}

func TestInjectAndExtractHTTPHeaders(t *testing.T) {
	saveAndRestoreGlobals(t)
	otel.SetTextMapPropagator(telemetry.NewPropagator())

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	require.NoError(t, err)

	origSC := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), origSC)

	hdr := make(http.Header)
	telemetry.InjectHTTPHeaders(ctx, hdr)
	assert.Equal(t, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", hdr.Get(telemetry.TraceparentHeader))

	extracted := telemetry.ExtractHTTPHeaders(context.Background(), hdr)
	gotSC := trace.SpanContextFromContext(extracted)
	assert.True(t, gotSC.IsValid())
	assert.Equal(t, traceID, gotSC.TraceID())
	assert.Equal(t, spanID, gotSC.SpanID())
	assert.True(t, gotSC.IsSampled())
}

func TestTraceparentResponseMiddlewareAndHandler(t *testing.T) {
	saveAndRestoreGlobals(t)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
	})
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(telemetry.NewPropagator())

	t.Run("Echo middleware writes active traceparent on traced request", func(t *testing.T) {
		e := echo.New()
		e.Use(echootel.NewMiddlewareWithConfig(echootel.Config{
			TracerProvider: tp,
			Propagators:    telemetry.NewPropagator(),
		}))
		e.Use(telemetry.TraceparentResponseMiddleware())
		e.GET("/ping", func(c *echo.Context) error {
			return c.NoContent(http.StatusOK)
		})

		const incomingTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.Header.Set("traceparent", "00-"+incomingTraceID+"-00f067aa0ba902b7-01")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		respTP := rec.Header().Get(telemetry.TraceparentHeader)
		require.NotEmpty(t, respTP)
		assert.Contains(t, respTP, "00-"+incomingTraceID+"-")
	})

	t.Run("Echo middleware omits traceparent when no active span", func(t *testing.T) {
		e := echo.New()
		e.Use(telemetry.TraceparentResponseMiddleware())
		e.GET("/healthz", func(c *echo.Context) error {
			return c.NoContent(http.StatusOK)
		})

		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get(telemetry.TraceparentHeader))
	})

	t.Run("net/http handler wrapper writes traceparent when span context is valid", func(t *testing.T) {
		h := telemetry.TraceparentResponseHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		ctx, span := tp.Tracer("test").Start(context.Background(), "http-op")
		defer span.End()

		req := httptest.NewRequest(http.MethodGet, "/test", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, telemetry.TraceparentFromContext(ctx), rec.Header().Get(telemetry.TraceparentHeader))
	})
}
