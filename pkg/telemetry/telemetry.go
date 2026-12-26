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

// Package telemetry provides standard OpenTelemetry SDK bootstrap,
// environment-variable configuration, and W3C traceparent helpers.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/exporters/autoexport"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

// Config configures OpenTelemetry SDK initialization.
type Config struct {
	// ServiceName is the default OpenTelemetry service.name resource attribute
	// used when OTEL_SERVICE_NAME is not set.
	ServiceName string
	// ServiceVersion is an optional default service.version resource attribute.
	ServiceVersion string
}

// ShutdownFunc flushes and shuts down initialized OpenTelemetry providers.
type ShutdownFunc func(context.Context) error

// NewPropagator returns the standard W3C TraceContext + Baggage propagator.
func NewPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

// Init initializes OpenTelemetry tracing, metrics, Go runtime metrics, and W3C
// context propagation according to standard OTEL_* environment variables via
// autoexport and the Go OpenTelemetry SDK.
//
// When OTEL_SDK_DISABLED=true or neither an OTLP endpoint nor a signal exporter
// is configured, Init still registers the global W3C propagator and returns a
// no-op ShutdownFunc.
func Init(ctx context.Context, cfg Config) (ShutdownFunc, error) {
	otel.SetTextMapPropagator(NewPropagator())

	if isSDKDisabled() {
		return noopShutdown, nil
	}

	tracesEnabled := tracesConfigured()

	metricsEnabled := metricsConfigured()
	if !tracesEnabled && !metricsEnabled {
		return noopShutdown, nil
	}

	res, err := buildResource(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("build OpenTelemetry resource: %w", err)
	}

	var (
		shutdowns  []func(context.Context) error
		tracerProv *sdktrace.TracerProvider
		meterProv  *sdkmetric.MeterProvider
	)

	if tracesEnabled {
		tracerProv, err = initTracerProvider(ctx, res)
		if err != nil {
			return nil, fmt.Errorf("initialize OpenTelemetry tracer provider: %w", err)
		}

		if tracerProv != nil {
			shutdowns = append(shutdowns, tracerProv.Shutdown)
		}
	}

	if metricsEnabled {
		meterProv, err = initMeterProvider(ctx, res)
		if err != nil {
			_ = runShutdowns(ctx, shutdowns)
			return nil, fmt.Errorf("initialize OpenTelemetry meter provider: %w", err)
		}

		if meterProv != nil {
			err := runtime.Start(runtime.WithMeterProvider(meterProv))
			if err != nil {
				shutdowns = append(shutdowns, meterProv.Shutdown)
				_ = runShutdowns(ctx, shutdowns)

				return nil, fmt.Errorf("start OpenTelemetry Go runtime metrics: %w", err)
			}

			shutdowns = append(shutdowns, meterProv.Shutdown)
		}
	}

	if tracerProv != nil {
		otel.SetTracerProvider(tracerProv)
	}

	if meterProv != nil {
		otel.SetMeterProvider(meterProv)
	}

	if len(shutdowns) == 0 {
		return noopShutdown, nil
	}

	var (
		once        sync.Once
		shutdownErr error
	)

	return func(shutdownCtx context.Context) error {
		once.Do(func() {
			shutdownErr = runShutdowns(shutdownCtx, shutdowns)
		})

		return shutdownErr
	}, nil
}

func noopShutdown(context.Context) error {
	return nil
}

func runShutdowns(ctx context.Context, fns []func(context.Context) error) error {
	var errs []error

	for _, fn := range slices.Backward(fns) {
		err := fn(ctx)
		if err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func isSDKDisabled() bool {
	raw := strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED"))
	if raw == "" {
		return false
	}

	disabled, err := strconv.ParseBool(raw)

	return err == nil && disabled
}

func tracesConfigured() bool {
	return anyEnvSet(
		"OTEL_TRACES_EXPORTER",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
	)
}

func metricsConfigured() bool {
	return anyEnvSet(
		"OTEL_METRICS_EXPORTER",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_ENDPOINT",
	)
}

func anyEnvSet(keys ...string) bool {
	for _, key := range keys {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}

	return false
}

func buildResource(ctx context.Context, cfg Config) (*resource.Resource, error) {
	defaults := []attribute.KeyValue{
		semconv.ServiceInstanceID(uuid.NewString()),
	}
	if name := strings.TrimSpace(cfg.ServiceName); name != "" {
		defaults = append(defaults, semconv.ServiceName(name))
	}

	if version := strings.TrimSpace(cfg.ServiceVersion); version != "" {
		defaults = append(defaults, semconv.ServiceVersion(version))
	}

	// Apply WithFromEnv after defaults so OTEL_SERVICE_NAME and
	// OTEL_RESOURCE_ATTRIBUTES override cfg and generated instance ID fallbacks.
	opts := []resource.Option{
		resource.WithTelemetrySDK(),
		resource.WithProcessRuntimeName(),
		resource.WithProcessRuntimeVersion(),
		resource.WithHost(),
		resource.WithAttributes(defaults...),
		resource.WithFromEnv(),
	}

	res, err := resource.New(ctx, opts...)
	if err != nil && !errors.Is(err, resource.ErrPartialResource) {
		return nil, fmt.Errorf("new: %w", err)
	}

	return res, nil
}

func initTracerProvider(
	ctx context.Context,
	res *resource.Resource,
) (*sdktrace.TracerProvider, error) {
	exp, err := autoexport.NewSpanExporter(ctx)
	if err != nil {
		return nil, fmt.Errorf("new span exporter: %w", err)
	}

	if autoexport.IsNoneSpanExporter(exp) {
		return nil, nil
	}

	return sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithBatcher(exp),
	), nil
}

var (
	rpcDurationBuckets = []float64{
		0.005,
		0.01,
		0.025,
		0.05,
		0.1,
		0.25,
		0.5,
		1,
		2.5,
		5,
		10,
		30,
	}

	droppedHTTPBodySizeMetrics = []string{
		"http.server.request.body.size",
		"http.server.response.body.size",
		"http.client.request.body.size",
		"http.client.response.body.size",
	}

	httpServerDurationAllowedAttrs = attribute.NewAllowKeysFilter(
		semconv.HTTPRequestMethodKey,
		semconv.HTTPRouteKey,
		semconv.HTTPResponseStatusCodeKey,
		semconv.ErrorTypeKey,
	)
)

// DefaultMetricViews returns OpenTelemetry MeterProvider views that bound
// auto-instrumented HTTP and RPC metric cardinality:
//   - drops unconsumed HTTP request/response body-size histograms;
//   - bounds RPC client/server duration histograms to 12 explicit buckets;
//   - strips protocol-version and URL-scheme labels from HTTP server duration
//     histograms so scanner traffic does not fragment series by transport variant.
func DefaultMetricViews() []sdkmetric.View {
	views := make([]sdkmetric.View, 0, len(droppedHTTPBodySizeMetrics)+3)

	for _, name := range droppedHTTPBodySizeMetrics {
		views = append(views, sdkmetric.NewView(
			sdkmetric.Instrument{Name: name},
			sdkmetric.Stream{Aggregation: sdkmetric.AggregationDrop{}},
		))
	}

	views = append(views,
		sdkmetric.NewView(
			sdkmetric.Instrument{
				Name: "rpc.client.call.duration",
				Kind: sdkmetric.InstrumentKindHistogram,
			},
			sdkmetric.Stream{
				Aggregation: sdkmetric.AggregationExplicitBucketHistogram{
					Boundaries: rpcDurationBuckets,
				},
			},
		),
		sdkmetric.NewView(
			sdkmetric.Instrument{
				Name: "rpc.server.call.duration",
				Kind: sdkmetric.InstrumentKindHistogram,
			},
			sdkmetric.Stream{
				Aggregation: sdkmetric.AggregationExplicitBucketHistogram{
					Boundaries: rpcDurationBuckets,
				},
			},
		),
		sdkmetric.NewView(
			sdkmetric.Instrument{
				Name: "http.server.request.duration",
				Kind: sdkmetric.InstrumentKindHistogram,
			},
			sdkmetric.Stream{
				AttributeFilter: httpServerDurationAllowedAttrs,
			},
		),
	)

	return views
}

func initMeterProvider(
	ctx context.Context,
	res *resource.Resource,
) (*sdkmetric.MeterProvider, error) {
	reader, err := autoexport.NewMetricReader(ctx)
	if err != nil {
		return nil, fmt.Errorf("new metric reader: %w", err)
	}

	if autoexport.IsNoneMetricReader(reader) {
		return nil, nil
	}

	return sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
		sdkmetric.WithView(DefaultMetricViews()...),
	), nil
}
