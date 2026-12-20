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
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"golang.org/x/crypto/ssh"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	envdconnectrpc "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/envd/connectrpc"
	execdhttp "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/execd/http"
	datadssh "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/ssh"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

func TestUnifiedTLSProtocolDemuxAndWakeWait(t *testing.T) {
	t.Parallel()

	const subdomainHost = "k7x9m2p4q1ab.example.com"

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	workspaceDir := filepath.Join(tmp, "workspace")

	require.NoError(t, os.MkdirAll(homeDir, 0o755))
	require.NoError(t, os.MkdirAll(workspaceDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(homeDir, "hello.txt"), []byte("from-dataplane"), 0o600))

	td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
	ca := providerspiffe.NewTestCA(t, td)
	gwID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, testSSHNamespace, testSSHWorkspace)
	require.NoError(t, err)
	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)
	edgeTLSKeyPair := ca.IssueEdgeTLSKeyPair(t, subdomainHost)

	supervisor := rckube.NewSupervisor(
		filepath.Join(tmp, "state"),
		2*time.Second,
		rckube.WithRoots(homeDir, workspaceDir, filepath.Join(tmp, "run")),
	)
	t.Cleanup(supervisor.Shutdown)

	// Start all 3 in-Pod mTLS listeners (envd, execd, ssh).
	envdLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	execdLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	envdErrCh := make(chan error, 1)

	go func() {
		envdErrCh <- envdconnectrpc.NewServer(supervisor, homeDir, "agent").ServeListener(ctx, envdLn, envdconnectrpc.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
		})
	}()

	execdErrCh := make(chan error, 1)

	go func() {
		execdErrCh <- execdhttp.NewServer(supervisor, homeDir, workspaceDir, "agent").ServeListener(ctx, execdLn, execdhttp.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
			WorkspaceDir:          workspaceDir,
		})
	}()

	sshErrCh := make(chan error, 1)

	go func() {
		sshErrCh <- datadssh.NewServer(supervisor, homeDir, workspaceDir).ServeListener(ctx, sshLn, datadssh.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
			WorkspaceDir:          workspaceDir,
		})
	}()

	goodSigner, goodPubKey, _ := generateTestEd25519KeyPair(t)
	gwHostKey, err := sshproto.GenerateEd25519Signer()
	require.NoError(t, err)

	accessToken := "unified-tls-test-access-token-0123456789"
	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:         testSSHNamespace,
				Name:              testSSHWorkspace,
				Ready:             true,
				State:             testSSHStateRunning,
				Address:           envdLn.Addr().String(),
				ExecdAddress:      execdLn.Addr().String(),
				SSHAddress:        sshLn.Addr().String(),
				SSHEnabled:        true,
				SSHAuthorizedKeys: []string{goodPubKey},
				SPIFFEID:          wsID,
				AccessToken:       accessToken,
			},
		},
	}

	hostResolver := func(_ context.Context, host string) (string, string, error) {
		h, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(host)), ":")
		if h == subdomainHost {
			return testSSHNamespace, testSSHWorkspace, nil
		}

		return "", "", gateway.ErrNotFound
	}

	httpGW := gateway.NewServer(
		resolver,
		gwSrc,
		gateway.WithHostResolver(hostResolver),
		gateway.WithWaitReadyTimeout(3*time.Second),
	)
	sshGW, err := gateway.NewSSHServer(resolver, gwSrc, gateway.SSHConfig{
		HostKey:          gwHostKey,
		WaitReadyTimeout: 3 * time.Second,
	})
	require.NoError(t, err)

	unified := gateway.NewUnifiedTLSServer(httpGW.Handler(), sshGW)
	unifiedLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	unifiedErrCh := make(chan error, 1)

	go func() {
		unifiedErrCh <- unified.ServeListener(ctx, unifiedLn, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{edgeTLSKeyPair},
		})
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-unifiedErrCh)
		require.NoError(t, <-envdErrCh)
		require.NoError(t, <-execdErrCh)
		require.NoError(t, <-sshErrCh)
	})

	caPool := x509.NewCertPool()
	require.True(t, caPool.AppendCertsFromPEM(ca.CertPEM()))

	// 1. SSH over TLS WITHOUT ALPN (detected purely via 4-byte bufio.Peek("SSH-")).
	tlsConn, err := tls.Dial("tcp", unifiedLn.Addr().String(), &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    caPool,
		ServerName: subdomainHost,
	})
	require.NoError(t, err)
	c, chans, reqs, err := ssh.NewClientConn(tlsConn, subdomainHost, &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(goodSigner)},
		HostKeyCallback: ssh.FixedHostKey(gwHostKey.PublicKey()),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)

	sshClient := ssh.NewClient(c, chans, reqs)
	sess, err := sshClient.NewSession()
	require.NoError(t, err)
	out, err := sess.Output("echo peek-ssh-ok")
	require.NoError(t, err)
	assert.Contains(t, string(out), "peek-ssh-ok")

	_ = sess.Close()
	_ = sshClient.Close()

	// HTTP client dialing the exact same unified TLS port with SNI = subdomainHost.
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS13,
				RootCAs:    caPool,
				ServerName: subdomainHost,
			},
			DialContext: func(dialCtx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(dialCtx, network, unifiedLn.Addr().String())
			},
		},
	}

	// 2. E2B (envd) routed automatically by Host + path/header on the same port.
	envdHealthResp, err := httpClient.Get("https://" + subdomainHost + "/health")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, envdHealthResp.StatusCode)
	_ = envdHealthResp.Body.Close()

	envdFileReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+subdomainHost+"/files?path=hello.txt", nil)
	require.NoError(t, err)
	envdFileReq.Header.Set("X-Access-Token", accessToken)
	envdFileResp, err := httpClient.Do(envdFileReq)
	require.NoError(t, err)
	body, err := io.ReadAll(envdFileResp.Body)
	require.NoError(t, err)

	_ = envdFileResp.Body.Close()
	assert.Equal(t, http.StatusOK, envdFileResp.StatusCode)
	assert.Equal(t, "from-dataplane", string(body))

	// 3. OpenSandbox (execd) routed automatically by Host + path/header on the same port.
	execdPingResp, err := httpClient.Get("https://" + subdomainHost + "/ping")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, execdPingResp.StatusCode)
	_ = execdPingResp.Body.Close()

	// 4. Wake-wait with singleflight: mark Workspace not Ready, then flip Ready
	//    after 350ms; SSH client should seamlessly wait and execute.
	resolver.mu.Lock()
	notReady := resolver.targets[testSSHTargetKey]
	notReady.Ready = false
	notReady.State = "Waking"
	resolver.targets[testSSHTargetKey] = notReady
	resolver.mu.Unlock()

	go func() {
		time.Sleep(350 * time.Millisecond)
		resolver.mu.Lock()
		ready := resolver.targets[testSSHTargetKey]
		ready.Ready = true
		ready.State = testSSHStateRunning
		resolver.targets[testSSHTargetKey] = ready
		resolver.mu.Unlock()
	}()

	wakeTLS, err := tls.Dial("tcp", unifiedLn.Addr().String(), &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    caPool,
		ServerName: subdomainHost,
		NextProtos: []string{testSSHALPN},
	})
	require.NoError(t, err)
	wc, wchans, wreqs, err := ssh.NewClientConn(wakeTLS, subdomainHost, &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(goodSigner)},
		HostKeyCallback: ssh.FixedHostKey(gwHostKey.PublicKey()),
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)

	wakeClient := ssh.NewClient(wc, wchans, wreqs)
	wakeSess, err := wakeClient.NewSession()
	require.NoError(t, err)
	wakeOut, err := wakeSess.Output("echo woke-up-ok")
	require.NoError(t, err)
	assert.Contains(t, string(wakeOut), "woke-up-ok")

	_ = wakeSess.Close()
	_ = wakeClient.Close()
}

func TestUnifiedTLSSSHMaxConnectionsEnforced(t *testing.T) {
	t.Parallel()

	const subdomainHost = "cap-limit.example.com"

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	t.Cleanup(func() {
		assert.NoError(t, mp.Shutdown(context.Background()))
	})

	gm, err := metrics.NewGatewayMetrics(mp.Meter(metrics.InstrumentationName))
	require.NoError(t, err)

	td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
	ca := providerspiffe.NewTestCA(t, td)
	edgeTLSKeyPair := ca.IssueEdgeTLSKeyPair(t, subdomainHost)

	upstreamAddr := startFakeUpstreamSSH(t)
	goodSigner, goodPubKey, _ := generateTestEd25519KeyPair(t)
	gwHostKey, err := sshproto.GenerateEd25519Signer()
	require.NoError(t, err)

	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:         testSSHNamespace,
				Name:              testSSHWorkspace,
				Ready:             true,
				State:             testSSHStateRunning,
				SSHAddress:        upstreamAddr,
				SSHEnabled:        true,
				SSHAuthorizedKeys: []string{goodPubKey},
				Insecure:          true,
			},
		},
	}

	sshGW, err := gateway.NewSSHServer(resolver, nil, gateway.SSHConfig{
		HostKey:        gwHostKey,
		MaxConnections: 1,
		Metrics:        gm,
	})
	require.NoError(t, err)

	unified := gateway.NewUnifiedTLSServer(http.NotFoundHandler(), sshGW)
	unifiedLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	unifiedErrCh := make(chan error, 1)

	go func() {
		unifiedErrCh <- unified.ServeListener(ctx, unifiedLn, &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{edgeTLSKeyPair},
		})
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-unifiedErrCh)
	})

	caPool := x509.NewCertPool()
	require.True(t, caPool.AppendCertsFromPEM(ca.CertPEM()))

	dialUnifiedSSH := func() (*ssh.Client, error) {
		tlsConn, dialErr := tls.Dial("tcp", unifiedLn.Addr().String(), &tls.Config{
			MinVersion: tls.VersionTLS13,
			RootCAs:    caPool,
			ServerName: subdomainHost,
			NextProtos: []string{testSSHALPN},
		})
		if dialErr != nil {
			return nil, dialErr
		}

		c, chans, reqs, sshErr := ssh.NewClientConn(tlsConn, subdomainHost, &ssh.ClientConfig{
			User:            testSSHUserTarget,
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(goodSigner)},
			HostKeyCallback: ssh.FixedHostKey(gwHostKey.PublicKey()),
			Timeout:         2 * time.Second,
		})
		if sshErr != nil {
			_ = tlsConn.Close()
			return nil, sshErr
		}

		return ssh.NewClient(c, chans, reqs), nil
	}

	// 1. First SSH connection acquires the single allowed slot.
	firstClient, err := dialUnifiedSSH()
	require.NoError(t, err)

	// 2. Second concurrent SSH connection must be rejected immediately while the first is active.
	secondClient, secondErr := dialUnifiedSSH()
	if secondClient != nil {
		_ = secondClient.Close()
	}

	require.Error(t, secondErr, "2nd concurrent SSH connection behind UnifiedTLSServer must be rejected when MaxConnections=1")

	collected := collectGatewayMetrics(t, reader)
	connsM, hasConns := collected[metrics.MetricDatadConnections]
	require.True(t, hasConns)

	capDP, found := findGWInt64DP(
		t,
		connsM.Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadOutcome.String(metrics.OutcomeCapacityExceeded),
		metrics.AttrDatadAuthMethod.String(metrics.AuthMethodNone),
	)
	require.True(t, found, "capacity_exceeded metric must be recorded")
	assert.Equal(t, int64(1), capDP.Value)

	// 3. Closing the first connection releases the slot so a subsequent connection succeeds.
	require.NoError(t, firstClient.Close())

	require.Eventually(t, func() bool {
		thirdClient, thirdErr := dialUnifiedSSH()
		if thirdErr != nil {
			return false
		}

		_ = thirdClient.Close()

		return true
	}, 3*time.Second, 20*time.Millisecond, "new SSH connection should succeed once active connection closes")
}
