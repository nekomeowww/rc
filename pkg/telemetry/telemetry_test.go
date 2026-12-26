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
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/nekomeowww/rc/pkg/telemetry"
)

const (
	envSDKDisabled       = "OTEL_SDK_DISABLED"
	envServiceName       = "OTEL_SERVICE_NAME"
	envResourceAttrs     = "OTEL_RESOURCE_ATTRIBUTES"
	envTracesExporter    = "OTEL_TRACES_EXPORTER"
	envMetricsExporter   = "OTEL_METRICS_EXPORTER"
	envOTLPEndpoint      = "OTEL_EXPORTER_OTLP_ENDPOINT"
	envOTLPTracesEP      = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
	envOTLPMetricsEP     = "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"
	envOTLPProtocol      = "OTEL_EXPORTER_OTLP_PROTOCOL"
	envOTLPTracesProto   = "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"
	envOTLPMetricsProto  = "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL"
	envOTLPInsecure      = "OTEL_EXPORTER_OTLP_INSECURE"
	envOTLPCompression   = "OTEL_EXPORTER_OTLP_COMPRESSION"
	exporterNone         = "none"
	exporterConsole      = "console"
	exporterOTLP         = "otlp"
	protocolHTTPProtobuf = "http/protobuf"
	protocolGRPC         = "grpc"
	pathV1Traces         = "/v1/traces"
	pathV1Metrics        = "/v1/metrics"
)

func clearOTELEnv(t *testing.T) {
	t.Helper()

	for _, key := range []string{
		envSDKDisabled,
		envServiceName,
		envResourceAttrs,
		envTracesExporter,
		envMetricsExporter,
		envOTLPEndpoint,
		envOTLPTracesEP,
		envOTLPMetricsEP,
		envOTLPProtocol,
		envOTLPTracesProto,
		envOTLPMetricsProto,
		envOTLPInsecure,
		envOTLPCompression,
	} {
		t.Setenv(key, "")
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

func readRequestBody(r *http.Request) ([]byte, error) {
	var reader io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, err
		}
		defer func() {
			_ = gz.Close()
		}()

		reader = gz
	}

	return io.ReadAll(reader)
}

func TestInitUnconfiguredAndDisabled(t *testing.T) {
	t.Run("unconfigured env returns no-op and installs W3C propagator", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

		shutdown, err := telemetry.Init(context.Background(), telemetry.Config{
			ServiceName: "rc-test",
		})
		require.NoError(t, err)
		require.NotNil(t, shutdown)

		fields := otel.GetTextMapPropagator().Fields()
		assert.Contains(t, fields, "traceparent")
		assert.Contains(t, fields, "baggage")
		assert.IsType(t, tracenoop.NewTracerProvider(), otel.GetTracerProvider())
		assert.IsType(t, metricnoop.NewMeterProvider(), otel.GetMeterProvider())

		require.NoError(t, shutdown(context.Background()))
	})

	t.Run("OTEL_SDK_DISABLED=true returns no-op even when endpoint is set", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

		t.Setenv(envSDKDisabled, "true")
		t.Setenv(envOTLPEndpoint, "http://127.0.0.1:4318")
		t.Setenv(envTracesExporter, exporterOTLP)
		t.Setenv(envMetricsExporter, exporterOTLP)

		shutdown, err := telemetry.Init(context.Background(), telemetry.Config{
			ServiceName: "rc-test",
		})
		require.NoError(t, err)
		require.NotNil(t, shutdown)

		fields := otel.GetTextMapPropagator().Fields()
		assert.Contains(t, fields, "traceparent")
		assert.Contains(t, fields, "baggage")
		assert.IsType(t, tracenoop.NewTracerProvider(), otel.GetTracerProvider())
		assert.IsType(t, metricnoop.NewMeterProvider(), otel.GetMeterProvider())

		require.NoError(t, shutdown(context.Background()))
	})
}

func TestInitAutoexportExporters(t *testing.T) {
	t.Run("none exporters keep no-op providers", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())

		t.Setenv(envTracesExporter, exporterNone)
		t.Setenv(envMetricsExporter, exporterNone)

		shutdown, err := telemetry.Init(context.Background(), telemetry.Config{
			ServiceName: "rc-test-none",
		})
		require.NoError(t, err)
		require.NotNil(t, shutdown)

		assert.IsType(t, tracenoop.NewTracerProvider(), otel.GetTracerProvider())
		assert.IsType(t, metricnoop.NewMeterProvider(), otel.GetMeterProvider())

		require.NoError(t, shutdown(context.Background()))
	})

	t.Run("console exporters initialize SDK providers", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		t.Setenv(envTracesExporter, exporterConsole)
		t.Setenv(envMetricsExporter, exporterConsole)

		ctx := context.Background()
		shutdown, err := telemetry.Init(ctx, telemetry.Config{
			ServiceName:    "rc-test-console",
			ServiceVersion: "0.0.1-test",
		})
		require.NoError(t, err)
		require.NotNil(t, shutdown)

		assert.IsType(t, &sdktrace.TracerProvider{}, otel.GetTracerProvider())
		assert.IsType(t, &sdkmetric.MeterProvider{}, otel.GetMeterProvider())

		_, span := otel.Tracer("telemetry-test").Start(ctx, "console-span")
		span.End()

		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		require.NoError(t, shutdown(shutdownCtx))
		require.NoError(t, shutdown(shutdownCtx))
	})

	t.Run("otlp http/protobuf exports traces and metrics", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		var (
			traceRequests  atomic.Int32
			metricRequests atomic.Int32
		)

		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case pathV1Traces:
				traceRequests.Add(1)
			case pathV1Metrics:
				metricRequests.Add(1)
			}

			w.WriteHeader(http.StatusOK)
		}))
		defer collector.Close()

		t.Setenv(envTracesExporter, exporterOTLP)
		t.Setenv(envMetricsExporter, exporterOTLP)
		t.Setenv(envOTLPEndpoint, collector.URL)
		t.Setenv(envOTLPProtocol, protocolHTTPProtobuf)

		ctx := context.Background()
		shutdown, err := telemetry.Init(ctx, telemetry.Config{
			ServiceName:    "rc-test-http",
			ServiceVersion: "0.0.1-test",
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
	})

	t.Run("signal-specific none disables only that signal", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetMeterProvider(metricnoop.NewMeterProvider())

		var (
			traceRequests  atomic.Int32
			metricRequests atomic.Int32
		)

		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case pathV1Traces:
				traceRequests.Add(1)
			case pathV1Metrics:
				metricRequests.Add(1)
			}

			w.WriteHeader(http.StatusOK)
		}))
		defer collector.Close()

		t.Setenv(envOTLPEndpoint, collector.URL)
		t.Setenv(envOTLPProtocol, protocolHTTPProtobuf)
		t.Setenv(envMetricsExporter, exporterNone)

		ctx := context.Background()
		shutdown, err := telemetry.Init(ctx, telemetry.Config{
			ServiceName: "rc-traces-only",
		})
		require.NoError(t, err)
		require.NotNil(t, shutdown)

		assert.IsType(t, &sdktrace.TracerProvider{}, otel.GetTracerProvider())
		assert.IsType(t, metricnoop.NewMeterProvider(), otel.GetMeterProvider())

		_, span := otel.Tracer("telemetry-test").Start(ctx, "traces-only-span")
		span.End()

		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		require.NoError(t, shutdown(shutdownCtx))

		assert.GreaterOrEqual(t, traceRequests.Load(), int32(1))
		assert.Zero(t, metricRequests.Load())
	})

	t.Run("otlp grpc initializes and respects shutdown deadline", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		t.Setenv(envOTLPEndpoint, "http://127.0.0.1:4317")
		t.Setenv(envOTLPProtocol, protocolGRPC)
		t.Setenv(envOTLPInsecure, "true")

		ctx := context.Background()
		shutdown, err := telemetry.Init(ctx, telemetry.Config{
			ServiceName: "rc-test-grpc",
		})
		require.NoError(t, err)
		require.NotNil(t, shutdown)

		shutdownCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		defer cancel()
		// No collector is listening on :4317, so shutdown may return a flush/connect
		// error on deadline, but must not panic or hang past shutdownCtx.
		_ = shutdown(shutdownCtx)
	})

	t.Run("invalid exporter returns error", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		t.Setenv(envTracesExporter, "unsupported-exporter")

		shutdown, err := telemetry.Init(context.Background(), telemetry.Config{
			ServiceName: "rc-test-invalid",
		})
		require.Error(t, err)
		assert.Nil(t, shutdown)
	})
}

func TestInitServiceNameAndResourceAttributes(t *testing.T) {
	runTraceExport := func(t *testing.T, cfg telemetry.Config) []byte {
		t.Helper()

		var (
			mu       sync.Mutex
			captured bytes.Buffer
		)

		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == pathV1Traces {
				body, err := readRequestBody(r)
				if err == nil {
					mu.Lock()
					_, _ = captured.Write(body)
					mu.Unlock()
				}
			}

			w.WriteHeader(http.StatusOK)
		}))
		defer collector.Close()

		t.Setenv(envOTLPEndpoint, collector.URL)
		t.Setenv(envOTLPProtocol, protocolHTTPProtobuf)
		t.Setenv(envMetricsExporter, exporterNone)

		ctx := context.Background()
		shutdown, err := telemetry.Init(ctx, cfg)
		require.NoError(t, err)

		_, span := otel.Tracer("telemetry-test").Start(ctx, "resource-check")
		span.End()

		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		require.NoError(t, shutdown(shutdownCtx))

		mu.Lock()
		defer mu.Unlock()

		return captured.Bytes()
	}

	t.Run("uses cfg.ServiceName and cfg.ServiceVersion when OTEL_SERVICE_NAME is unset", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		payload := runTraceExport(t, telemetry.Config{
			ServiceName:    "rc-fallback-service",
			ServiceVersion: "1.2.3-test",
		})
		assert.Contains(t, string(payload), "rc-fallback-service")
		assert.Contains(t, string(payload), "1.2.3-test")
	})

	t.Run("OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES override cfg defaults", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		t.Setenv(envServiceName, "rc-env-override-service")
		t.Setenv(envResourceAttrs, "deployment.environment=unit-test,team=platform")

		payload := runTraceExport(t, telemetry.Config{
			ServiceName: "rc-fallback-service",
		})
		assert.Contains(t, string(payload), "rc-env-override-service")
		assert.NotContains(t, string(payload), "rc-fallback-service")
		assert.Contains(t, string(payload), "unit-test")
		assert.Contains(t, string(payload), "platform")
	})
}

// ROOT CAUSE:
//
// buildResource previously only populated service.name and service.version as
// default resource attributes and did not set service.instance.id.
// Without an explicit OTEL_RESOURCE_ATTRIBUTES entry, multiple replicas of the
// same service exported metrics without distinct service.instance.id values,
// causing Prometheus counter collisions across Pods.
//
// The fix defaults service.instance.id to a freshly generated UUID
// (uuid.NewString()) per OpenTelemetry semantic conventions before applying
// resource.WithFromEnv(), avoiding collisions even across multiple processes on
// the same host while letting explicit OTEL_RESOURCE_ATTRIBUTES values override
// the fallback.
func TestInitServiceInstanceID(t *testing.T) {
	captureResourceAttrs := func(t *testing.T, cfg telemetry.Config) map[attribute.Key]string {
		t.Helper()

		collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer collector.Close()

		t.Setenv(envOTLPEndpoint, collector.URL)
		t.Setenv(envOTLPProtocol, protocolHTTPProtobuf)
		t.Setenv(envMetricsExporter, exporterNone)

		ctx := context.Background()
		shutdown, err := telemetry.Init(ctx, cfg)
		require.NoError(t, err)

		tp, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider)
		require.True(t, ok)

		exporter := tracetest.NewInMemoryExporter()
		tp.RegisterSpanProcessor(sdktrace.NewSimpleSpanProcessor(exporter))

		_, span := otel.Tracer("telemetry-test").Start(ctx, "instance-id-check")
		span.End()

		spans := exporter.GetSpans()
		require.Len(t, spans, 1)

		attrs := make(map[attribute.Key]string, len(spans[0].Resource.Attributes()))
		for _, kv := range spans[0].Resource.Attributes() {
			attrs[kv.Key] = kv.Value.AsString()
		}

		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()

		require.NoError(t, shutdown(shutdownCtx))

		return attrs
	}

	t.Run("defaults service.instance.id to a valid UUID when unset in env", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		attrs := captureResourceAttrs(t, telemetry.Config{
			ServiceName: "rc-instance-default",
		})
		instanceID := attrs[semconv.ServiceInstanceIDKey]
		require.NotEmpty(t, instanceID)
		_, err := uuid.Parse(instanceID)
		assert.NoError(t, err)
	})

	t.Run("generates distinct service.instance.id values across Init calls", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		first := captureResourceAttrs(t, telemetry.Config{
			ServiceName: "rc-instance-unique",
		})
		second := captureResourceAttrs(t, telemetry.Config{
			ServiceName: "rc-instance-unique",
		})

		firstID := first[semconv.ServiceInstanceIDKey]
		secondID := second[semconv.ServiceInstanceIDKey]

		require.NotEmpty(t, firstID)
		require.NotEmpty(t, secondID)
		assert.NotEqual(t, firstID, secondID)
	})

	t.Run("OTEL_RESOURCE_ATTRIBUTES overrides default service.instance.id", func(t *testing.T) {
		clearOTELEnv(t)
		saveAndRestoreGlobals(t)

		t.Setenv(envResourceAttrs, "service.instance.id=custom-pod")

		attrs := captureResourceAttrs(t, telemetry.Config{
			ServiceName: "rc-instance-override",
		})
		assert.Equal(t, "custom-pod", attrs[semconv.ServiceInstanceIDKey])
	})
}

func TestInjectAndExtractHTTPHeaders(t *testing.T) { //nolint:paralleltest // serial test (env/cwd/global state)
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

func TestTraceparentResponseMiddlewareAndHandler(t *testing.T) { //nolint:paralleltest // serial test (env/cwd/global state)
	saveAndRestoreGlobals(t)

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))

	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
	})
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(telemetry.NewPropagator())

	t.Run("Echo middleware writes active traceparent on traced request", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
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
		req.Header.Set("Traceparent", "00-"+incomingTraceID+"-00f067aa0ba902b7-01")

		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		respTP := rec.Header().Get(telemetry.TraceparentHeader)
		require.NotEmpty(t, respTP)
		assert.Contains(t, respTP, "00-"+incomingTraceID+"-")
	})

	t.Run("Echo middleware omits traceparent when no active span", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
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

	t.Run("net/http handler wrapper writes traceparent when span context is valid", func(t *testing.T) { //nolint:paralleltest // parent test mutates process state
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

func TestDefaultMetricViews(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(reader),
		sdkmetric.WithView(telemetry.DefaultMetricViews()...),
	)

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	ctx := context.Background()
	meter := mp.Meter("telemetry-views-test")

	for _, dropped := range []string{
		"http.server.request.body.size",
		"http.server.response.body.size",
		"http.client.request.body.size",
		"http.client.response.body.size",
	} {
		h, err := meter.Int64Histogram(dropped)
		require.NoError(t, err)
		h.Record(ctx, 128)
	}

	rpcClientDur, err := meter.Float64Histogram("rpc.client.call.duration")
	require.NoError(t, err)
	rpcClientDur.Record(ctx, 0.042)

	httpServerDur, err := meter.Float64Histogram("http.server.request.duration")
	require.NoError(t, err)
	httpServerDur.Record(ctx, 0.01,
		metric.WithAttributes(
			semconv.HTTPRequestMethodKey.String("GET"),
			semconv.HTTPRouteKey.String("/*"),
			semconv.HTTPResponseStatusCodeKey.Int(http.StatusUnauthorized),
			semconv.NetworkProtocolVersionKey.String("1.1"),
			semconv.URLSchemeKey.String("http"),
		),
	)
	httpServerDur.Record(ctx, 0.02,
		metric.WithAttributes(
			semconv.HTTPRequestMethodKey.String("GET"),
			semconv.HTTPRouteKey.String("/*"),
			semconv.HTTPResponseStatusCodeKey.Int(http.StatusUnauthorized),
			semconv.NetworkProtocolVersionKey.String("2"),
			semconv.URLSchemeKey.String("https"),
		),
	)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(ctx, &rm))

	byName := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			byName[m.Name] = m
		}
	}

	assert.NotContains(t, byName, "http.server.request.body.size")
	assert.NotContains(t, byName, "http.server.response.body.size")
	assert.NotContains(t, byName, "http.client.request.body.size")
	assert.NotContains(t, byName, "http.client.response.body.size")

	rpcMetric, ok := byName["rpc.client.call.duration"]
	require.True(t, ok)
	rpcHist, ok := rpcMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, rpcHist.DataPoints, 1)
	assert.Len(t, rpcHist.DataPoints[0].Bounds, 12)

	httpMetric, ok := byName["http.server.request.duration"]
	require.True(t, ok)
	httpHist, ok := httpMetric.Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	// Both HTTP/1.1 http and HTTP/2 https records collapse into a single series.
	require.Len(t, httpHist.DataPoints, 1)
	assert.Equal(t, uint64(2), httpHist.DataPoints[0].Count)

	attrs := httpHist.DataPoints[0].Attributes
	_, hasProtoVer := attrs.Value(semconv.NetworkProtocolVersionKey)
	_, hasScheme := attrs.Value(semconv.URLSchemeKey)
	methodVal, hasMethod := attrs.Value(semconv.HTTPRequestMethodKey)

	assert.False(t, hasProtoVer)
	assert.False(t, hasScheme)
	assert.True(t, hasMethod)
	assert.Equal(t, "GET", methodVal.AsString())
}
