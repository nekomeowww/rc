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

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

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
// context propagation according to standard OTEL_* environment variables.
//
// When OTEL_SDK_DISABLED=true or no OTLP endpoint is configured, Init still
// registers the global W3C propagator and returns a no-op ShutdownFunc.
func Init(ctx context.Context, cfg Config) (ShutdownFunc, error) {
	otel.SetTextMapPropagator(NewPropagator())

	envCfg := LoadEnvConfig(cfg.EnvLookup)
	tracesEnabled := envCfg.TracesEnabled()
	metricsEnabled := envCfg.MetricsEnabled()
	if !tracesEnabled && !metricsEnabled {
		return noopShutdown, nil
	}

	res, err := buildResource(ctx, cfg, envCfg)
	if err != nil {
		return nil, fmt.Errorf("build OpenTelemetry resource: %w", err)
	}

	var shutdowns []func(context.Context) error

	if tracesEnabled {
		tp, err := initTracerProvider(ctx, res, envCfg)
		if err != nil {
			return nil, fmt.Errorf("initialize OpenTelemetry tracer provider: %w", err)
		}
		otel.SetTracerProvider(tp)
		shutdowns = append(shutdowns, tp.Shutdown)
	}

	if metricsEnabled {
		mp, err := initMeterProvider(ctx, res, envCfg)
		if err != nil {
			_ = runShutdowns(ctx, shutdowns)
			return nil, fmt.Errorf("initialize OpenTelemetry meter provider: %w", err)
		}
		if err := runtime.Start(runtime.WithMeterProvider(mp)); err != nil {
			shutdowns = append(shutdowns, mp.Shutdown)
			_ = runShutdowns(ctx, shutdowns)
			return nil, fmt.Errorf("start OpenTelemetry Go runtime metrics: %w", err)
		}
		otel.SetMeterProvider(mp)
		shutdowns = append(shutdowns, mp.Shutdown)
	}

	var once sync.Once
	var shutdownErr error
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
		if err := fn(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func buildResource(ctx context.Context, cfg Config, envCfg EnvConfig) (*resource.Resource, error) {
	var attrs []attribute.KeyValue
	if name := envCfg.EffectiveServiceName(cfg.ServiceName); name != "" {
		attrs = append(attrs, semconv.ServiceName(name))
	}
	if version := strings.TrimSpace(cfg.ServiceVersion); version != "" {
		attrs = append(attrs, semconv.ServiceVersion(version))
	}

	opts := []resource.Option{
		resource.WithTelemetrySDK(),
		resource.WithProcessRuntimeName(),
		resource.WithProcessRuntimeVersion(),
		resource.WithHost(),
	}
	if cfg.EnvLookup == nil {
		opts = append(opts, resource.WithFromEnv())
	} else if envCfg.ResourceAttributes != "" {
		attrs = append(attrs, parseResourceAttributes(envCfg.ResourceAttributes)...)
	}
	if len(attrs) > 0 {
		opts = append(opts, resource.WithAttributes(attrs...))
	}

	res, err := resource.New(ctx, opts...)
	if err != nil && !errors.Is(err, resource.ErrPartialResource) {
		return nil, err
	}
	return res, nil
}

func parseResourceAttributes(raw string) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	for pair := range strings.SplitSeq(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			continue
		}
		attrs = append(attrs, attribute.String(k, v))
	}
	return attrs
}

func initTracerProvider(
	ctx context.Context,
	res *resource.Resource,
	envCfg EnvConfig,
) (*sdktrace.TracerProvider, error) {
	protocol, err := envCfg.EffectiveTracesProtocol()
	if err != nil {
		return nil, err
	}
	endpoint, signalSpecific := envCfg.EffectiveTracesEndpoint()
	insecure := envCfg.EffectiveTracesInsecure()

	var exp sdktrace.SpanExporter
	switch protocol {
	case ProtocolGRPC:
		opts, optErr := grpcTraceOptions(endpoint, insecure)
		if optErr != nil {
			return nil, optErr
		}
		exp, err = otlptracegrpc.New(ctx, opts...)
	case ProtocolHTTPProtobuf:
		opts, optErr := httpTraceOptions(endpoint, signalSpecific, insecure)
		if optErr != nil {
			return nil, optErr
		}
		exp, err = otlptracehttp.New(ctx, opts...)
	default:
		return nil, fmt.Errorf("unsupported trace protocol %q", protocol)
	}
	if err != nil {
		return nil, err
	}

	return sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithBatcher(exp),
	), nil
}

func initMeterProvider(
	ctx context.Context,
	res *resource.Resource,
	envCfg EnvConfig,
) (*sdkmetric.MeterProvider, error) {
	protocol, err := envCfg.EffectiveMetricsProtocol()
	if err != nil {
		return nil, err
	}
	endpoint, signalSpecific := envCfg.EffectiveMetricsEndpoint()
	insecure := envCfg.EffectiveMetricsInsecure()

	var exp sdkmetric.Exporter
	switch protocol {
	case ProtocolGRPC:
		opts, optErr := grpcMetricOptions(endpoint, insecure)
		if optErr != nil {
			return nil, optErr
		}
		exp, err = otlpmetricgrpc.New(ctx, opts...)
	case ProtocolHTTPProtobuf:
		opts, optErr := httpMetricOptions(endpoint, signalSpecific, insecure)
		if optErr != nil {
			return nil, optErr
		}
		exp, err = otlpmetrichttp.New(ctx, opts...)
	default:
		return nil, fmt.Errorf("unsupported metric protocol %q", protocol)
	}
	if err != nil {
		return nil, err
	}

	return sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)),
	), nil
}

func grpcTraceOptions(endpoint string, insecure bool) ([]otlptracegrpc.Option, error) {
	var opts []otlptracegrpc.Option
	if hasURLScheme(endpoint) {
		u, err := url.Parse(endpoint)
		if err != nil {
			return nil, fmt.Errorf("parse OTLP traces endpoint %q: %w", endpoint, err)
		}
		opts = append(opts, otlptracegrpc.WithEndpointURL(endpoint))
		if strings.EqualFold(u.Scheme, "http") {
			insecure = true
		}
	} else {
		opts = append(opts, otlptracegrpc.WithEndpoint(endpoint))
	}
	if insecure {
		opts = append(opts, otlptracegrpc.WithInsecure())
	}
	return opts, nil
}

func grpcMetricOptions(endpoint string, insecure bool) ([]otlpmetricgrpc.Option, error) {
	var opts []otlpmetricgrpc.Option
	if hasURLScheme(endpoint) {
		u, err := url.Parse(endpoint)
		if err != nil {
			return nil, fmt.Errorf("parse OTLP metrics endpoint %q: %w", endpoint, err)
		}
		opts = append(opts, otlpmetricgrpc.WithEndpointURL(endpoint))
		if strings.EqualFold(u.Scheme, "http") {
			insecure = true
		}
	} else {
		opts = append(opts, otlpmetricgrpc.WithEndpoint(endpoint))
	}
	if insecure {
		opts = append(opts, otlpmetricgrpc.WithInsecure())
	}
	return opts, nil
}

func httpTraceOptions(endpoint string, signalSpecific, insecure bool) ([]otlptracehttp.Option, error) {
	var opts []otlptracehttp.Option
	if hasURLScheme(endpoint) {
		u, err := url.Parse(endpoint)
		if err != nil {
			return nil, fmt.Errorf("parse OTLP traces endpoint %q: %w", endpoint, err)
		}
		if strings.EqualFold(u.Scheme, "http") {
			insecure = true
		}
		if signalSpecific {
			opts = append(opts, otlptracehttp.WithEndpointURL(endpoint))
		} else {
			opts = append(opts, otlptracehttp.WithEndpoint(u.Host))
			if trimmed := strings.TrimSuffix(u.Path, "/"); trimmed != "" {
				opts = append(opts, otlptracehttp.WithURLPath(trimmed+"/v1/traces"))
			}
		}
	} else {
		opts = append(opts, otlptracehttp.WithEndpoint(endpoint))
	}
	if insecure {
		opts = append(opts, otlptracehttp.WithInsecure())
	}
	return opts, nil
}

func httpMetricOptions(endpoint string, signalSpecific, insecure bool) ([]otlpmetrichttp.Option, error) {
	var opts []otlpmetrichttp.Option
	if hasURLScheme(endpoint) {
		u, err := url.Parse(endpoint)
		if err != nil {
			return nil, fmt.Errorf("parse OTLP metrics endpoint %q: %w", endpoint, err)
		}
		if strings.EqualFold(u.Scheme, "http") {
			insecure = true
		}
		if signalSpecific {
			opts = append(opts, otlpmetrichttp.WithEndpointURL(endpoint))
		} else {
			opts = append(opts, otlpmetrichttp.WithEndpoint(u.Host))
			if trimmed := strings.TrimSuffix(u.Path, "/"); trimmed != "" {
				opts = append(opts, otlpmetrichttp.WithURLPath(trimmed+"/v1/metrics"))
			}
		}
	} else {
		opts = append(opts, otlpmetrichttp.WithEndpoint(endpoint))
	}
	if insecure {
		opts = append(opts, otlpmetrichttp.WithInsecure())
	}
	return opts, nil
}

func hasURLScheme(raw string) bool {
	return strings.Contains(raw, "://")
}
