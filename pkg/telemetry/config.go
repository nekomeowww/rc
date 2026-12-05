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
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	// ProtocolGRPC selects the OTLP/gRPC exporter protocol.
	ProtocolGRPC = "grpc"
	// ProtocolHTTPProtobuf selects the OTLP/HTTP protobuf exporter protocol.
	ProtocolHTTPProtobuf = "http/protobuf"

	exporterNone = "none"
)

// Config configures OpenTelemetry SDK initialization.
type Config struct {
	// ServiceName is the default OpenTelemetry service.name resource attribute
	// used when OTEL_SERVICE_NAME is not set.
	ServiceName string
	// ServiceVersion is an optional service.version resource attribute.
	ServiceVersion string
	// EnvLookup optionally overrides os.LookupEnv for testing.
	EnvLookup func(string) (string, bool)
}

// EnvConfig holds parsed standard OTEL_* environment variables.
type EnvConfig struct {
	Disabled           bool
	ServiceName        string
	Endpoint           string
	TracesEndpoint     string
	MetricsEndpoint    string
	Protocol           string
	TracesProtocol     string
	MetricsProtocol    string
	Insecure           bool
	TracesInsecure     *bool
	MetricsInsecure    *bool
	TracesExporter     string
	MetricsExporter    string
	ResourceAttributes string
}

// LoadEnvConfig parses standard OTEL_* environment variables using lookup.
// When lookup is nil, os.LookupEnv is used.
func LoadEnvConfig(lookup func(string) (string, bool)) EnvConfig {
	if lookup == nil {
		lookup = os.LookupEnv
	}

	get := func(key string) string {
		v, ok := lookup(key)
		if !ok {
			return ""
		}
		return strings.TrimSpace(v)
	}

	parseBoolPtr := func(key string) *bool {
		raw := get(key)
		if raw == "" {
			return nil
		}
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			return nil
		}
		return &parsed
	}

	var disabled bool
	if raw := get("OTEL_SDK_DISABLED"); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			disabled = parsed
		}
	}

	var insecure bool
	if raw := get("OTEL_EXPORTER_OTLP_INSECURE"); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			insecure = parsed
		}
	}

	return EnvConfig{
		Disabled:           disabled,
		ServiceName:        get("OTEL_SERVICE_NAME"),
		Endpoint:           get("OTEL_EXPORTER_OTLP_ENDPOINT"),
		TracesEndpoint:     get("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"),
		MetricsEndpoint:    get("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"),
		Protocol:           get("OTEL_EXPORTER_OTLP_PROTOCOL"),
		TracesProtocol:     get("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"),
		MetricsProtocol:    get("OTEL_EXPORTER_OTLP_METRICS_PROTOCOL"),
		Insecure:           insecure,
		TracesInsecure:     parseBoolPtr("OTEL_EXPORTER_OTLP_TRACES_INSECURE"),
		MetricsInsecure:    parseBoolPtr("OTEL_EXPORTER_OTLP_METRICS_INSECURE"),
		TracesExporter:     get("OTEL_TRACES_EXPORTER"),
		MetricsExporter:    get("OTEL_METRICS_EXPORTER"),
		ResourceAttributes: get("OTEL_RESOURCE_ATTRIBUTES"),
	}
}

// EffectiveServiceName returns OTEL_SERVICE_NAME when set, otherwise fallback.
func (c EnvConfig) EffectiveServiceName(fallback string) string {
	if c.ServiceName != "" {
		return c.ServiceName
	}
	return strings.TrimSpace(fallback)
}

// EffectiveTracesEndpoint returns the resolved traces endpoint and whether it
// came from the signal-specific OTEL_EXPORTER_OTLP_TRACES_ENDPOINT variable.
func (c EnvConfig) EffectiveTracesEndpoint() (endpoint string, signalSpecific bool) {
	if c.TracesEndpoint != "" {
		return c.TracesEndpoint, true
	}
	return c.Endpoint, false
}

// EffectiveMetricsEndpoint returns the resolved metrics endpoint and whether it
// came from the signal-specific OTEL_EXPORTER_OTLP_METRICS_ENDPOINT variable.
func (c EnvConfig) EffectiveMetricsEndpoint() (endpoint string, signalSpecific bool) {
	if c.MetricsEndpoint != "" {
		return c.MetricsEndpoint, true
	}
	return c.Endpoint, false
}

// EffectiveTracesProtocol returns the normalized OTLP protocol for traces.
func (c EnvConfig) EffectiveTracesProtocol() (string, error) {
	raw := c.TracesProtocol
	if raw == "" {
		raw = c.Protocol
	}
	return normalizeProtocol(raw)
}

// EffectiveMetricsProtocol returns the normalized OTLP protocol for metrics.
func (c EnvConfig) EffectiveMetricsProtocol() (string, error) {
	raw := c.MetricsProtocol
	if raw == "" {
		raw = c.Protocol
	}
	return normalizeProtocol(raw)
}

// EffectiveTracesInsecure reports whether trace export should disable TLS.
func (c EnvConfig) EffectiveTracesInsecure() bool {
	if c.TracesInsecure != nil {
		return *c.TracesInsecure
	}
	return c.Insecure
}

// EffectiveMetricsInsecure reports whether metric export should disable TLS.
func (c EnvConfig) EffectiveMetricsInsecure() bool {
	if c.MetricsInsecure != nil {
		return *c.MetricsInsecure
	}
	return c.Insecure
}

// TracesEnabled reports whether trace export should be initialized.
func (c EnvConfig) TracesEnabled() bool {
	if c.Disabled || strings.EqualFold(c.TracesExporter, exporterNone) {
		return false
	}
	ep, _ := c.EffectiveTracesEndpoint()
	return ep != ""
}

// MetricsEnabled reports whether metric export should be initialized.
func (c EnvConfig) MetricsEnabled() bool {
	if c.Disabled || strings.EqualFold(c.MetricsExporter, exporterNone) {
		return false
	}
	ep, _ := c.EffectiveMetricsEndpoint()
	return ep != ""
}

func normalizeProtocol(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ProtocolHTTPProtobuf:
		return ProtocolHTTPProtobuf, nil
	case ProtocolGRPC:
		return ProtocolGRPC, nil
	default:
		return "", fmt.Errorf("unsupported OTLP protocol %q (supported: %q, %q)", raw, ProtocolGRPC, ProtocolHTTPProtobuf)
	}
}
