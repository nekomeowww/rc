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
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"golang.org/x/crypto/ssh"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

func collectGatewayMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()

	var rm metricdata.ResourceMetrics

	require.NoError(t, reader.Collect(context.Background(), &rm))

	out := make(map[string]metricdata.Metrics)

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}

	return out
}

func findGWInt64DP(
	t *testing.T,
	dps []metricdata.DataPoint[int64],
	want ...attribute.KeyValue,
) (metricdata.DataPoint[int64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.DataPoint[int64]{}, false
}

func findGWHistDP(
	t *testing.T,
	dps []metricdata.HistogramDataPoint[float64],
	want ...attribute.KeyValue,
) (metricdata.HistogramDataPoint[float64], bool) {
	t.Helper()

	wantSet := attribute.NewSet(want...)
	for _, dp := range dps {
		if dp.Attributes.Equals(&wantSet) {
			return dp, true
		}
	}

	return metricdata.HistogramDataPoint[float64]{}, false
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

	// 2. Unauthorized envd request -> 4xx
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
		metrics.AttrDatadStatus.String("4xx"),
		metrics.AttrDatadRequestType.String("files"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), envdUnauth.Value)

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

func startFakeUpstreamSSH(t *testing.T) string {
	t.Helper()

	hostKey, err := sshproto.GenerateEd25519Signer()
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	srvCfg := &ssh.ServerConfig{
		NoClientAuth: true,
	}
	srvCfg.AddHostKey(hostKey)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go func(c net.Conn) {
				defer func() { _ = c.Close() }()

				sConn, chans, reqs, err := ssh.NewServerConn(c, srvCfg)
				if err != nil {
					return
				}

				defer func() { _ = sConn.Close() }()

				go ssh.DiscardRequests(reqs)

				for nc := range chans {
					ch, chReqs, err := nc.Accept()
					if err != nil {
						continue
					}

					go func(ch ssh.Channel, chReqs <-chan *ssh.Request) {
						defer func() { _ = ch.Close() }()

						for req := range chReqs {
							if req.Type == "exec" {
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								// Echo stdin to stdout with a prefix so both rx and tx bytes flow.
								data, _ := io.ReadAll(ch)
								_, _ = ch.Write(append([]byte("echo:"), data...))
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))

								return
							}

							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}(ch, chReqs)
				}
			}(conn)
		}
	}()

	return ln.Addr().String()
}

func TestSSHGatewayMetrics(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	gm, err := metrics.NewGatewayMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	upstreamAddr := startFakeUpstreamSSH(t)
	clientSigner, authKeyLine, _ := generateTestEd25519KeyPair(t)
	badSigner, _, _ := generateTestEd25519KeyPair(t)

	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:         testSSHNamespace,
				Name:              testSSHWorkspace,
				Ready:             true,
				State:             testSSHStateRunning,
				SSHAddress:        upstreamAddr,
				SSHEnabled:        true,
				SSHAuthorizedKeys: []string{authKeyLine},
				Insecure:          true,
			},
		},
	}

	sshGW, err := gateway.NewSSHServer(resolver, nil, gateway.SSHConfig{
		Metrics: gm,
	})
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	serveDone := make(chan struct{})

	go func() {
		defer close(serveDone)

		_ = sshGW.ServeListener(ctx, ln)
	}()

	t.Cleanup(func() {
		cancel()
		<-serveDone
	})

	// 1. Failed auth attempt -> outcome=auth_failed
	_, err = ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(badSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         3 * time.Second,
	})
	require.Error(t, err)

	// 2. Successful SSH session with exec + stdin/stdout IO
	cli, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(clientSigner)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         3 * time.Second,
	})
	require.NoError(t, err)

	sess, err := cli.NewSession()
	require.NoError(t, err)

	const inputPayload = "hello-ssh-metrics"

	sess.Stdin = bytes.NewBufferString(inputPayload)
	out, err := sess.Output("echo-stdin")
	require.NoError(t, err)
	assert.Equal(t, "echo:"+inputPayload, string(out))

	_ = sess.Close()
	require.NoError(t, cli.Close())

	// Wait briefly for server goroutines to finish session cleanup & defer metrics.
	require.Eventually(t, func() bool {
		collected := collectGatewayMetrics(t, reader)

		activeM, ok := collected[metrics.MetricDatadConnectionActive]
		if !ok {
			return false
		}

		dp, found := findGWInt64DP(
			t,
			activeM.Data.(metricdata.Sum[int64]).DataPoints,
			metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		)

		return found && dp.Value == 0
	}, 3*time.Second, 20*time.Millisecond)

	collected := collectGatewayMetrics(t, reader)

	// Connections: 1 success (publickey), 1 auth_failed (none)
	connsM := collected[metrics.MetricDatadConnections]
	okConn, found := findGWInt64DP(
		t,
		connsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadOutcome.String(metrics.OutcomeSuccess),
		metrics.AttrDatadAuthMethod.String(metrics.AuthMethodPublicKey),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), okConn.Value)

	failConn, found := findGWInt64DP(
		t,
		connsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadOutcome.String(metrics.OutcomeAuthFailed),
		metrics.AttrDatadAuthMethod.String(metrics.AuthMethodNone),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), failConn.Value)

	// Connection durations: handshake (2), upstream_connect (1), session (1)
	connDurDPs := collected[metrics.MetricDatadConnectionDuration].Data.(metricdata.Histogram[float64]).DataPoints
	hsDP, found := findGWHistDP(
		t,
		connDurDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadPhase.String(metrics.PhaseHandshake),
	)
	require.True(t, found)
	assert.Equal(t, uint64(2), hsDP.Count)

	upDP, found := findGWHistDP(
		t,
		connDurDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadPhase.String(metrics.PhaseUpstreamConnect),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), upDP.Count)

	sessDP, found := findGWHistDP(
		t,
		connDurDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadPhase.String(metrics.PhaseSession),
	)
	require.True(t, found)
	assert.Equal(t, uint64(1), sessDP.Count)

	// Active SSH channel returned to 0
	chanDP, found := findGWInt64DP(
		t,
		collected[metrics.MetricDatadSSHChannelActive].Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrDatadSSHChannelType.String("session"),
	)
	require.True(t, found)
	assert.Equal(t, int64(0), chanDP.Value)

	// SSH exec request counted
	execReqDP, found := findGWInt64DP(
		t,
		collected[metrics.MetricDatadRequests].Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadStatus.String("ok"),
		metrics.AttrDatadRequestType.String("exec"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), execReqDP.Value)

	// IO bytes counted in both directions
	ioDPs := collected[metrics.MetricDatadIO].Data.(metricdata.Sum[int64]).DataPoints
	rxDP, found := findGWInt64DP(
		t,
		ioDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrNetworkIODirection.String(metrics.IODirectionReceive),
	)
	require.True(t, found)
	assert.Equal(t, int64(len(inputPayload)), rxDP.Value)

	txDP, found := findGWInt64DP(
		t,
		ioDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrNetworkIODirection.String(metrics.IODirectionTransmit),
	)
	require.True(t, found)
	assert.Equal(t, int64(len("echo:"+inputPayload)), txDP.Value)
}
