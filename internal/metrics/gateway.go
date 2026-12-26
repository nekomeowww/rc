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

package metrics

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
)

// Metric names for Data Plane Gateway telemetry.
const (
	MetricDatadConnectionActive   = "rc.datad.connection.active"
	MetricDatadConnections        = "rc.datad.connections"
	MetricDatadConnectionDuration = "rc.datad.connection.duration"
	MetricDatadRequests           = "rc.datad.requests"
	MetricDatadRequestDuration    = "rc.datad.request.duration"
	MetricDatadErrors             = "rc.datad.errors"
	MetricDatadSSHChannelActive   = "rc.datad.ssh.channel.active"
	MetricDatadIO                 = "rc.datad.io"
)

// Attribute keys for Data Plane Gateway telemetry.
const (
	AttrNetworkProtocolName = attribute.Key("network.protocol.name")
	AttrNetworkIODirection  = attribute.Key("network.io.direction")
	AttrDatadOutcome        = attribute.Key("rc.datad.outcome")
	AttrDatadAuthMethod     = attribute.Key("rc.datad.auth.method")
	AttrDatadPhase          = attribute.Key("rc.datad.phase")
	AttrDatadStatus         = attribute.Key("rc.datad.status")
	AttrDatadErrorReason    = attribute.Key("rc.datad.error.reason")
	AttrDatadRequestType    = attribute.Key("rc.datad.request.type")
	AttrDatadSSHChannelType = attribute.Key("rc.datad.ssh.channel.type")
)

// Low-cardinality attribute values for Data Plane Gateway telemetry.
const (
	ProtocolSSH   = "ssh"
	ProtocolEnvd  = "envd"
	ProtocolExecd = "execd"

	IODirectionReceive  = "receive"
	IODirectionTransmit = "transmit"

	PhaseHandshake       = "handshake"
	PhaseUpstreamConnect = "upstream_connect"
	PhaseSession         = "session"

	OutcomeSuccess          = "success"
	OutcomeAuthFailed       = "auth_failed"
	OutcomeRateLimited      = "rate_limited"
	OutcomeCapacityExceeded = "capacity_exceeded"
	OutcomeNotReady         = "not_ready"
	OutcomeUpstreamError    = "upstream_error"
	OutcomeInvalidTarget    = "invalid_target"

	AuthMethodPublicKey = "publickey"
	AuthMethodPassword  = "password"
	AuthMethodNone      = "none"
	AuthMethodUnknown   = "unknown"

	RequestStatusOK          = "ok"
	RequestStatusRejected    = "rejected"
	RequestStatusError       = "error"
	RequestStatusAuthFailed  = "auth_failed"
	RequestStatusRateLimited = "rate_limited"

	DatadErrorAuthFailed      = "auth_failed"
	DatadErrorNotFound        = "not_found"
	DatadErrorRateLimited     = "rate_limited"
	DatadErrorNotReady        = "not_ready"
	DatadErrorUpstreamConnect = "upstream_connect"
	DatadErrorUpstreamError   = "upstream_error"
	DatadErrorTimeout         = "timeout"
	DatadErrorInternal        = "internal"
)

var (
	gatewayConnectionDurationBuckets = []float64{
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
		60,
		300,
		900,
		3600,
	}
	gatewayRequestDurationBuckets = []float64{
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
		60,
	}
)

// GatewayMetrics holds OpenTelemetry instruments for Data Plane Gateway HTTP
// (envd/execd) and SSH traffic. All recorder methods are nil-safe.
type GatewayMetrics struct {
	connectionActive   metric.Int64UpDownCounter
	connections        metric.Int64Counter
	connectionDuration metric.Float64Histogram
	requests           metric.Int64Counter
	requestDuration    metric.Float64Histogram
	errors             metric.Int64Counter
	sshChannelActive   metric.Int64UpDownCounter
	ioBytes            metric.Int64Counter
}

// NewGatewayMetrics creates all OpenTelemetry instruments for Data Plane
// Gateway telemetry using meter. When meter is nil, a no-op meter is used.
func NewGatewayMetrics(meter metric.Meter) (*GatewayMetrics, error) {
	if meter == nil {
		meter = noop.NewMeterProvider().Meter(InstrumentationName)
	}

	item := &GatewayMetrics{}

	var err error

	item.connectionActive, err = meter.Int64UpDownCounter(
		MetricDatadConnectionActive,
		metric.WithUnit("{connection}"),
		metric.WithDescription("Current number of active Data Plane Gateway connections by protocol."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadConnectionActive, err)
	}

	item.connections, err = meter.Int64Counter(
		MetricDatadConnections,
		metric.WithUnit("{connection}"),
		metric.WithDescription("Total number of Data Plane Gateway connections by protocol, outcome, and auth method."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadConnections, err)
	}

	item.connectionDuration, err = meter.Float64Histogram(
		MetricDatadConnectionDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Data Plane Gateway connection phases in seconds."),
		metric.WithExplicitBucketBoundaries(gatewayConnectionDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadConnectionDuration, err)
	}

	item.requests, err = meter.Int64Counter(
		MetricDatadRequests,
		metric.WithUnit("{request}"),
		metric.WithDescription("Total number of Data Plane Gateway requests by protocol, status, and request type."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadRequests, err)
	}

	item.requestDuration, err = meter.Float64Histogram(
		MetricDatadRequestDuration,
		metric.WithUnit("s"),
		metric.WithDescription("Duration of Data Plane Gateway requests in seconds."),
		metric.WithExplicitBucketBoundaries(gatewayRequestDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadRequestDuration, err)
	}

	item.errors, err = meter.Int64Counter(
		MetricDatadErrors,
		metric.WithUnit("{error}"),
		metric.WithDescription("Total number of Data Plane Gateway errors by protocol and normalized error reason."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadErrors, err)
	}

	item.sshChannelActive, err = meter.Int64UpDownCounter(
		MetricDatadSSHChannelActive,
		metric.WithUnit("{channel}"),
		metric.WithDescription("Current number of active SSH channels proxied through the Data Plane Gateway."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadSSHChannelActive, err)
	}

	item.ioBytes, err = meter.Int64Counter(
		MetricDatadIO,
		metric.WithUnit("By"),
		metric.WithDescription("Total bytes transferred through the Data Plane Gateway by protocol and direction."),
	)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", MetricDatadIO, err)
	}

	return item, nil
}

// StatusClass maps an HTTP status code to a low-cardinality status class
// ("2xx", "3xx", "4xx", "5xx", or "other").
func StatusClass(code int) string {
	switch {
	case code >= http.StatusOK && code < http.StatusMultipleChoices:
		return "2xx"
	case code >= http.StatusMultipleChoices && code < http.StatusBadRequest:
		return "3xx"
	case code >= http.StatusBadRequest && code < http.StatusInternalServerError:
		return "4xx"
	case code >= http.StatusInternalServerError && code < http.StatusInternalServerError+100:
		return "5xx"
	default:
		return "other"
	}
}

// HTTPRequestStatus maps an HTTP response status code to a low-cardinality
// rc.datad.status value, separating authentication failures (401) and rate
// limits (429) from generic 4xx client errors so internet scan noise does not
// distort application error rates.
func HTTPRequestStatus(code int) string {
	switch code {
	case http.StatusUnauthorized:
		return RequestStatusAuthFailed
	case http.StatusTooManyRequests:
		return RequestStatusRateLimited
	default:
		return StatusClass(code)
	}
}

// AddActiveConnection adjusts the active connection gauge for protocol.
func (m *GatewayMetrics) AddActiveConnection(ctx context.Context, protocol string, delta int64) {
	if m == nil {
		return
	}

	m.connectionActive.Add(
		ctx,
		delta,
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
		)),
	)
}

// RecordConnection increments the connection counter for protocol, outcome,
// and authMethod.
func (m *GatewayMetrics) RecordConnection(ctx context.Context, protocol, outcome, authMethod string) {
	if m == nil {
		return
	}

	if authMethod == "" {
		authMethod = AuthMethodUnknown
	}

	m.connections.Add(
		ctx,
		1,
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrDatadOutcome.String(outcome),
			AttrDatadAuthMethod.String(authMethod),
		)),
	)
}

// RecordConnectionDuration records the duration of a connection phase
// ("handshake", "upstream_connect", or "session") for protocol.
func (m *GatewayMetrics) RecordConnectionDuration(ctx context.Context, protocol, phase string, duration time.Duration) {
	if m == nil {
		return
	}

	if duration < 0 {
		duration = 0
	}

	m.connectionDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrDatadPhase.String(phase),
		)),
	)
}

// RecordRequest increments the request counter and records request duration.
func (m *GatewayMetrics) RecordRequest(
	ctx context.Context,
	protocol string,
	status string,
	requestType string,
	duration time.Duration,
) {
	if m == nil {
		return
	}

	if duration < 0 {
		duration = 0
	}

	m.requests.Add(
		ctx,
		1,
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrDatadStatus.String(status),
			AttrDatadRequestType.String(requestType),
		)),
	)
	m.requestDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrDatadStatus.String(status),
		)),
	)
}

// HTTPDatadErrorReason maps an HTTP response status code to a low-cardinality
// rc.datad.error.reason value. Returns an empty string for non-error responses.
func HTTPDatadErrorReason(code int) string {
	switch {
	case code == http.StatusUnauthorized:
		return DatadErrorAuthFailed
	case code == http.StatusNotFound:
		return DatadErrorNotFound
	case code == http.StatusTooManyRequests:
		return DatadErrorRateLimited
	case code == http.StatusServiceUnavailable:
		return DatadErrorNotReady
	case code == http.StatusGatewayTimeout:
		return DatadErrorTimeout
	case code == http.StatusBadGateway:
		return DatadErrorUpstreamError
	case code >= http.StatusInternalServerError && code < http.StatusInternalServerError+100:
		return DatadErrorInternal
	default:
		return ""
	}
}

// RecordError increments the Data Plane Gateway error counter for protocol and
// normalized reason without inflating duration histogram cardinality.
func (m *GatewayMetrics) RecordError(ctx context.Context, protocol, reason string) {
	if m == nil {
		return
	}

	if reason == "" {
		reason = DatadErrorInternal
	}

	m.errors.Add(
		ctx,
		1,
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrDatadErrorReason.String(reason),
		)),
	)
}

// AddActiveSSHChannel adjusts the active SSH channel counter for channelType.
func (m *GatewayMetrics) AddActiveSSHChannel(ctx context.Context, channelType string, delta int64) {
	if m == nil {
		return
	}

	m.sshChannelActive.Add(
		ctx,
		delta,
		metric.WithAttributeSet(attribute.NewSet(
			AttrDatadSSHChannelType.String(channelType),
		)),
	)
}

// RecordIO adds n bytes (when positive) to the Data Plane I/O byte counter.
func (m *GatewayMetrics) RecordIO(ctx context.Context, protocol, direction string, n int64) {
	if m == nil || n <= 0 {
		return
	}

	m.ioBytes.Add(
		ctx,
		n,
		metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrNetworkIODirection.String(direction),
		)),
	)
}

// CountingReader wraps r so every non-zero Read records bytes into rc.datad.io
// for the given protocol and direction ("receive" or "transmit"). When m or r
// is nil, r is returned unchanged.
func (m *GatewayMetrics) CountingReader(
	ctx context.Context,
	r io.Reader,
	protocol string,
	direction string,
) io.Reader {
	if m == nil || r == nil {
		return r
	}

	return &countingReader{
		ctx:     ctx,
		r:       r,
		counter: m.ioBytes,
		opt: metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrNetworkIODirection.String(direction),
		)),
	}
}

// CountingWriter wraps w so every non-zero Write records bytes into rc.datad.io
// for the given protocol and direction ("receive" or "transmit"). When m or w
// is nil, w is returned unchanged.
func (m *GatewayMetrics) CountingWriter(
	ctx context.Context,
	w io.Writer,
	protocol string,
	direction string,
) io.Writer {
	if m == nil || w == nil {
		return w
	}

	return &countingWriter{
		ctx:     ctx,
		w:       w,
		counter: m.ioBytes,
		opt: metric.WithAttributeSet(attribute.NewSet(
			AttrNetworkProtocolName.String(protocol),
			AttrNetworkIODirection.String(direction),
		)),
	}
}

type countingReader struct {
	ctx     context.Context
	r       io.Reader
	counter metric.Int64Counter
	opt     metric.AddOption
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.counter.Add(c.ctx, int64(n), c.opt)
	}

	return n, err //nolint:wrapcheck // preserve io.EOF and underlying io.Reader errors
}

type countingWriter struct {
	ctx     context.Context
	w       io.Writer
	counter metric.Int64Counter
	opt     metric.AddOption
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		c.counter.Add(c.ctx, int64(n), c.opt)
	}

	return n, err //nolint:wrapcheck // preserve underlying io.Writer errors
}
