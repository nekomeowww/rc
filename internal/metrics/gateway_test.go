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

package metrics_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/nekomeowww/rc/internal/metrics"
)

const (
	statusClass2xx = "2xx"
	statusClass3xx = "3xx"
	statusClass4xx = "4xx"
	statusClass5xx = "5xx"
)

func TestStatusClass(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code int
		want string
	}{
		{code: http.StatusSwitchingProtocols, want: "other"},
		{code: http.StatusOK, want: statusClass2xx},
		{code: http.StatusNoContent, want: statusClass2xx},
		{code: http.StatusFound, want: statusClass3xx},
		{code: http.StatusUnauthorized, want: statusClass4xx},
		{code: http.StatusNotFound, want: statusClass4xx},
		{code: http.StatusBadGateway, want: statusClass5xx},
		{code: http.StatusServiceUnavailable, want: statusClass5xx},
		{code: http.StatusInternalServerError + 100, want: "other"},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, metrics.StatusClass(tc.code), "status code %d", tc.code)
	}
}

func TestHTTPRequestStatus(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code int
		want string
	}{
		{code: http.StatusOK, want: statusClass2xx},
		{code: http.StatusBadRequest, want: statusClass4xx},
		{code: http.StatusUnauthorized, want: metrics.RequestStatusAuthFailed},
		{code: http.StatusNotFound, want: statusClass4xx},
		{code: http.StatusTooManyRequests, want: metrics.RequestStatusRateLimited},
		{code: http.StatusBadGateway, want: statusClass5xx},
		{code: http.StatusServiceUnavailable, want: statusClass5xx},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, metrics.HTTPRequestStatus(tc.code), "status code %d", tc.code)
	}
}

func TestHTTPDatadErrorReason(t *testing.T) {
	t.Parallel()

	cases := []struct {
		code int
		want string
	}{
		{code: http.StatusOK, want: ""},
		{code: http.StatusBadRequest, want: ""},
		{code: http.StatusUnauthorized, want: metrics.DatadErrorAuthFailed},
		{code: http.StatusNotFound, want: metrics.DatadErrorNotFound},
		{code: http.StatusTooManyRequests, want: metrics.DatadErrorRateLimited},
		{code: http.StatusInternalServerError, want: metrics.DatadErrorInternal},
		{code: http.StatusBadGateway, want: metrics.DatadErrorUpstreamError},
		{code: http.StatusServiceUnavailable, want: metrics.DatadErrorNotReady},
		{code: http.StatusGatewayTimeout, want: metrics.DatadErrorTimeout},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, metrics.HTTPDatadErrorReason(tc.code), "status code %d", tc.code)
	}
}

func TestGatewayMetrics_RecordingAndCountingIO(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	gm, err := metrics.NewGatewayMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	ctx := context.Background()

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			gm.AddActiveConnection(ctx, metrics.ProtocolSSH, 1)
			gm.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeSuccess, metrics.AuthMethodPublicKey)
			gm.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseHandshake, 50*time.Millisecond)
			gm.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseUpstreamConnect, 120*time.Millisecond)
			gm.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseSession, 2*time.Second)
			gm.AddActiveSSHChannel(ctx, "session", 1)
			gm.RecordRequest(ctx, metrics.ProtocolSSH, "ok", "exec", 10*time.Millisecond)
			gm.AddActiveSSHChannel(ctx, "session", -1)
			gm.AddActiveConnection(ctx, metrics.ProtocolSSH, -1)

			gm.AddActiveConnection(ctx, metrics.ProtocolEnvd, 1)
			gm.RecordRequest(ctx, metrics.ProtocolEnvd, metrics.StatusClass(http.StatusOK), "files", 25*time.Millisecond)
			gm.RecordError(ctx, metrics.ProtocolEnvd, metrics.DatadErrorNotReady)
			gm.AddActiveConnection(ctx, metrics.ProtocolEnvd, -1)
		})
	}

	wg.Wait()

	// Exercise CountingReader and CountingWriter
	payload := "hello-gateway-metrics"
	cr := gm.CountingReader(ctx, strings.NewReader(payload), metrics.ProtocolSSH, metrics.IODirectionReceive)

	var dst bytes.Buffer

	cw := gm.CountingWriter(ctx, &dst, metrics.ProtocolSSH, metrics.IODirectionTransmit)
	n, err := io.Copy(cw, cr)
	require.NoError(t, err)
	assert.Equal(t, int64(len(payload)), n)
	assert.Equal(t, payload, dst.String())

	collected := collectMetrics(t, reader)

	// rc.datad.connection.active
	activeM := collected[metrics.MetricDatadConnectionActive]
	assert.Equal(t, "{connection}", activeM.Unit)
	sshActiveDP, found := findInt64DataPoint(
		t,
		activeM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
	)
	require.True(t, found)
	assert.Equal(t, int64(0), sshActiveDP.Value)

	// rc.datad.connections
	connsM := collected[metrics.MetricDatadConnections]
	assert.Equal(t, "{connection}", connsM.Unit)
	sshConnDP, found := findInt64DataPoint(
		t,
		connsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadOutcome.String(metrics.OutcomeSuccess),
		metrics.AttrDatadAuthMethod.String(metrics.AuthMethodPublicKey),
	)
	require.True(t, found)
	assert.Equal(t, int64(4), sshConnDP.Value)

	// rc.datad.connection.duration
	connDurM := collected[metrics.MetricDatadConnectionDuration]
	assert.Equal(t, "s", connDurM.Unit)
	hsDP, found := findHistogramDataPoint(
		t,
		connDurM.Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadPhase.String(metrics.PhaseHandshake),
	)
	require.True(t, found)
	assert.Equal(t, uint64(4), hsDP.Count)
	assert.InDelta(t, 0.2, hsDP.Sum, 1e-6)

	// rc.datad.requests
	reqsM := collected[metrics.MetricDatadRequests]
	assert.Equal(t, "{request}", reqsM.Unit)
	envdReqDP, found := findInt64DataPoint(
		t,
		reqsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadStatus.String("2xx"),
		metrics.AttrDatadRequestType.String("files"),
	)
	require.True(t, found)
	assert.Equal(t, int64(4), envdReqDP.Value)

	// rc.datad.request.duration
	reqDurM := collected[metrics.MetricDatadRequestDuration]
	assert.Equal(t, "s", reqDurM.Unit)
	envdDurDP, found := findHistogramDataPoint(
		t,
		reqDurM.Data.(metricdata.Histogram[float64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadStatus.String("2xx"),
	)
	require.True(t, found)
	assert.Equal(t, uint64(4), envdDurDP.Count)
	assert.InDelta(t, 0.1, envdDurDP.Sum, 1e-6)

	// rc.datad.errors
	errsM := collected[metrics.MetricDatadErrors]
	assert.Equal(t, "{error}", errsM.Unit)
	envdErrDP, found := findInt64DataPoint(
		t,
		errsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolEnvd),
		metrics.AttrDatadErrorReason.String(metrics.DatadErrorNotReady),
	)
	require.True(t, found)
	assert.Equal(t, int64(4), envdErrDP.Value)

	// rc.datad.ssh.channel.active
	chanM := collected[metrics.MetricDatadSSHChannelActive]
	assert.Equal(t, "{channel}", chanM.Unit)
	chanDP, found := findInt64DataPoint(
		t,
		chanM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrDatadSSHChannelType.String("session"),
	)
	require.True(t, found)
	assert.Equal(t, int64(0), chanDP.Value)

	// rc.datad.io
	ioM := collected[metrics.MetricDatadIO]
	assert.Equal(t, "By", ioM.Unit)
	rxDP, found := findInt64DataPoint(
		t,
		ioM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrNetworkIODirection.String(metrics.IODirectionReceive),
	)
	require.True(t, found)
	assert.Equal(t, int64(len(payload)), rxDP.Value)

	txDP, found := findInt64DataPoint(
		t,
		ioM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrNetworkIODirection.String(metrics.IODirectionTransmit),
	)
	require.True(t, found)
	assert.Equal(t, int64(len(payload)), txDP.Value)
}

func TestGatewayMetrics_NilSafe(t *testing.T) {
	t.Parallel()

	var gm *metrics.GatewayMetrics

	ctx := context.Background()
	gm.AddActiveConnection(ctx, metrics.ProtocolSSH, 1)
	gm.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeSuccess, "")
	gm.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseSession, -time.Second)
	gm.RecordRequest(ctx, metrics.ProtocolEnvd, "2xx", "files", -time.Second)
	gm.RecordError(ctx, metrics.ProtocolEnvd, "")
	gm.AddActiveSSHChannel(ctx, "session", 1)
	gm.RecordIO(ctx, metrics.ProtocolSSH, metrics.IODirectionReceive, 10)

	r := strings.NewReader("abc")
	assert.Equal(t, r, gm.CountingReader(ctx, r, metrics.ProtocolSSH, metrics.IODirectionReceive))

	var b bytes.Buffer

	assert.Equal(t, &b, gm.CountingWriter(ctx, &b, metrics.ProtocolSSH, metrics.IODirectionTransmit))

	noopGM, err := metrics.NewGatewayMetrics(nil)
	require.NoError(t, err)
	noopGM.RecordIO(ctx, metrics.ProtocolSSH, metrics.IODirectionReceive, 0)
}
