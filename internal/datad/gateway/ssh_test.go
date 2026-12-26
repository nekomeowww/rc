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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"golang.org/x/crypto/ssh"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/datad/sshserver"
	"github.com/nekomeowww/rc/internal/metrics"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

const (
	testSSHNamespace    = "team-a"
	testSSHWorkspace    = "ws-1"
	testSSHTargetKey    = "team-a/ws-1"
	testSSHStateRunning = "Running"
	testSSHUserTarget   = "ws-1.team-a"
	testOSWindows       = "windows"
	testSSHALPN         = "ssh"
)

func TestParseSSHUsername(t *testing.T) {
	t.Parallel()

	ns, ws, err := gateway.ParseSSHUsername("sandbox-1.team-a")
	require.NoError(t, err)
	assert.Equal(t, "team-a", ns)
	assert.Equal(t, "sandbox-1", ws)

	ns, ws, err = gateway.ParseSSHUsername("alice@sandbox-1.team-a")
	require.NoError(t, err)
	assert.Equal(t, "team-a", ns)
	assert.Equal(t, "sandbox-1", ws)

	invalid := []string{
		"",
		"sandbox-only",
		"a.b.c",
		"../etc.team-a",
		"WS.team-a",
		"-bad.team-a",
		"ws.-bad",
		strings.Repeat("a", 64) + ".team-a",
	}
	for _, raw := range invalid {
		_, _, parseErr := gateway.ParseSSHUsername(raw)
		assert.Error(t, parseErr, "expected %q to fail username parsing", raw)
	}
}

func generateTestEd25519KeyPair(t *testing.T) (ssh.Signer, string, string) {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(priv)
	require.NoError(t, err)
	sshPub, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)

	block, err := ssh.MarshalPrivateKey(priv, "")
	require.NoError(t, err)
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600))

	return signer, string(ssh.MarshalAuthorizedKey(sshPub)), keyPath
}

func TestSSHGatewayEndToEndWithEd25519AndMTLS(t *testing.T) { //nolint:paralleltest // serial test (env/cwd/global state)
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	workspaceDir := filepath.Join(tmp, "workspace")

	require.NoError(t, os.MkdirAll(homeDir, 0o755))
	require.NoError(t, os.MkdirAll(workspaceDir, 0o755))

	td := spiffeid.RequireTrustDomainFromString("test.rc.internal")
	ca := providerspiffe.NewTestCA(t, td)
	gwID := spiffeid.RequireFromString("spiffe://test.rc.internal/ns/rc-system/sa/data-plane-gateway")
	wsID, err := providerspiffe.WorkspaceID(td, testSSHNamespace, testSSHWorkspace)
	require.NoError(t, err)
	gwSrc := ca.CreateX509Source(t, gwID)
	wsSrc := ca.CreateX509Source(t, wsID)

	supervisor := rcsupervisor.New(
		filepath.Join(tmp, "state"),
		2*time.Second,
		rcsupervisor.WithRoots(homeDir, workspaceDir, filepath.Join(tmp, "run")),
	)
	t.Cleanup(supervisor.Shutdown)

	// Start in-Pod mTLS SSH server.
	podSSH := sshserver.NewServer(supervisor, homeDir, workspaceDir)
	podLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	podErrCh := make(chan error, 1)

	go func() {
		podErrCh <- podSSH.ServeListener(ctx, podLn, sshserver.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
			WorkspaceDir:          workspaceDir,
		})
	}()

	// Generate local Ed25519 client key pairs (one authorized, one unauthorized).
	goodSigner, goodPubKey, goodKeyPath := generateTestEd25519KeyPair(t)
	badSigner, _, _ := generateTestEd25519KeyPair(t)
	gwHostKey, err := sshproto.GenerateEd25519Signer()
	require.NoError(t, err)

	accessToken := "super-secret-workspace-access-token-0123456789"
	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:         testSSHNamespace,
				Name:              testSSHWorkspace,
				Ready:             true,
				State:             testSSHStateRunning,
				SSHAddress:        podLn.Addr().String(),
				SSHEnabled:        true,
				SSHAuthorizedKeys: []string{goodPubKey},
				SPIFFEID:          wsID,
				AccessToken:       accessToken,
			},
			"team-a/ws-suspended": {
				Namespace:         testSSHNamespace,
				Name:              "ws-suspended",
				Ready:             false,
				State:             "Suspended",
				SSHEnabled:        true,
				SSHAuthorizedKeys: []string{goodPubKey},
				AccessToken:       accessToken,
			},
			"team-a/ws-no-ssh": {
				Namespace:   testSSHNamespace,
				Name:        "ws-no-ssh",
				Ready:       true,
				State:       testSSHStateRunning,
				SSHEnabled:  false,
				AccessToken: accessToken,
			},
		},
	}

	sshGW, err := gateway.NewSSHServer(resolver, gwSrc, gateway.SSHConfig{
		HostKey: gwHostKey,
	})
	require.NoError(t, err)

	gwLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	gwErrCh := make(chan error, 1)

	go func() {
		gwErrCh <- sshGW.ServeListener(ctx, gwLn)
	}()

	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-gwErrCh)
		require.NoError(t, <-podErrCh)
	})

	hostKeyCallback := ssh.FixedHostKey(gwHostKey.PublicKey())

	// 1. Unauthorized Ed25519 key must be rejected.
	_, err = ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(badSigner)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         3 * time.Second,
	})
	require.Error(t, err, "unauthorized Ed25519 key must be rejected")

	// 2. Wrong password must be rejected.
	_, err = ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.Password("wrong-token")},
		HostKeyCallback: hostKeyCallback,
		Timeout:         3 * time.Second,
	})
	require.Error(t, err, "wrong access token password must be rejected")

	// 3. Workspace with SSH disabled must reject even with valid token.
	_, err = ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
		User:            "ws-no-ssh.team-a",
		Auth:            []ssh.AuthMethod{ssh.Password(accessToken)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         3 * time.Second,
	})
	require.Error(t, err, "workspace with SSH disabled must be rejected")

	// 4. Suspended workspace authenticates but rejects channels (never auto-starts).
	suspClient, err := ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
		User:            "ws-suspended.team-a",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(goodSigner)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         3 * time.Second,
	})
	require.NoError(t, err)
	_, err = suspClient.NewSession()
	require.Error(t, err, "suspended workspace must reject new channels")

	_ = suspClient.Close()

	// 5. Connect with authorized local Ed25519 key (with pinned host key!).
	client, err := ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
		User:            "user@ws-1.team-a",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(goodSigner)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	// 5a. Exec command with stdout, stderr, and exit code.
	sess, err := client.NewSession()
	require.NoError(t, err)

	var stdout, stderr bytes.Buffer

	sess.Stdout = &stdout

	sess.Stderr = &stderr

	if runtime.GOOS == testOSWindows {
		require.NoError(t, sess.Run("echo hello-ssh"))
	} else {
		require.NoError(t, sess.Run("echo hello-ssh && echo err-line >&2"))
		assert.Contains(t, stderr.String(), "err-line")
	}

	assert.Contains(t, stdout.String(), "hello-ssh")

	_ = sess.Close()

	// 5b. Non-zero exit code propagation.
	sessExit, err := client.NewSession()
	require.NoError(t, err)

	exitErr := sessExit.Run("exit 7")

	var sshExitErr *ssh.ExitError

	require.ErrorAs(t, exitErr, &sshExitErr)
	assert.Equal(t, 7, sshExitErr.ExitStatus())

	_ = sessExit.Close()

	// 5c. Custom env vars are forwarded into the session process.
	sessEnv, err := client.NewSession()
	require.NoError(t, err)
	require.NoError(t, sessEnv.Setenv("MY_CUSTOM_ENV", "hello-env"))
	require.NoError(t, sessEnv.Setenv("LANG", "C.UTF-8"))

	if runtime.GOOS == testOSWindows {
		envOut, envErr := sessEnv.Output("echo %MY_CUSTOM_ENV%")
		require.NoError(t, envErr)
		assert.Contains(t, string(envOut), "hello-env")
	} else {
		envOut, envErr := sessEnv.Output("printf '%s' \"$MY_CUSTOM_ENV\"")
		require.NoError(t, envErr)
		assert.Equal(t, "hello-env", string(envOut))
	}

	_ = sessEnv.Close()

	// 5d. Stdin + EOF propagation.
	if runtime.GOOS != testOSWindows {
		sessIn, err := client.NewSession()
		require.NoError(t, err)

		sessIn.Stdin = strings.NewReader("piped-input-data\n")
		out, err := sessIn.Output("cat")
		require.NoError(t, err)
		assert.Equal(t, "piped-input-data\n", string(out))

		_ = sessIn.Close()
	}

	// 5e. Interactive PTY shell + resize.
	if runtime.GOOS != testOSWindows {
		sessPTY, err := client.NewSession()
		require.NoError(t, err)
		require.NoError(t, sessPTY.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{}))
		stdinPipe, err := sessPTY.StdinPipe()
		require.NoError(t, err)

		var ptyOut bytes.Buffer

		sessPTY.Stdout = &ptyOut
		require.NoError(t, sessPTY.Shell())
		require.NoError(t, sessPTY.WindowChange(40, 120))

		_, err = io.WriteString(stdinPipe, "echo pty-ok && exit 0\n")
		require.NoError(t, err)
		require.NoError(t, sessPTY.Wait())
		assert.Contains(t, ptyOut.String(), "pty-ok")

		_ = sessPTY.Close()
	}

	// 5f. SFTP upload and download (relative to server workspace working directory).
	sftpClient, err := sftp.NewClient(client)
	require.NoError(t, err)

	const remotePath = "sftp-hello.txt"

	f, err := sftpClient.Create(remotePath)
	require.NoError(t, err)
	_, err = f.Write([]byte("hello via sftp"))
	require.NoError(t, err)
	require.NoError(t, f.Close())

	rf, err := sftpClient.Open(remotePath)
	require.NoError(t, err)
	content, err := io.ReadAll(rf)
	require.NoError(t, err)
	require.NoError(t, rf.Close())
	assert.Equal(t, "hello via sftp", string(content))
	require.NoError(t, sftpClient.Close())

	// 5g. direct-tcpip to loopback inside the Pod succeeds.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = echoLn.Close() })

	go func() {
		conn, acceptErr := echoLn.Accept()
		if acceptErr != nil {
			return
		}

		defer func() { _ = conn.Close() }()

		_, _ = io.Copy(conn, conn)
	}()

	fwdConn, err := client.Dial("tcp", echoLn.Addr().String())
	require.NoError(t, err)
	_, err = fwdConn.Write([]byte("ping-loopback"))
	require.NoError(t, err)

	reply := make([]byte, len("ping-loopback"))
	_, err = io.ReadFull(fwdConn, reply)
	require.NoError(t, err)
	assert.Equal(t, "ping-loopback", string(reply))

	_ = fwdConn.Close()

	// 5h. Remote port forwarding (tcpip-forward) on the Gateway must be REJECTED.
	_, err = client.Listen("tcp", "127.0.0.1:0")
	require.Error(t, err, "tcpip-forward global request must be rejected")

	// 6. Password auth is disabled by default (pubkey-only).
	_, err = ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
		User:            testSSHUserTarget,
		Auth:            []ssh.AuthMethod{ssh.Password(accessToken)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         3 * time.Second,
	})
	require.Error(t, err, "password auth must be rejected by default (pubkey-only)")

	// 7. Real OpenSSH CLI (`ssh -i <ed25519-key>`) smoke test when `ssh` is installed.
	sshBin, lookErr := exec.LookPath("ssh")
	if lookErr == nil && runtime.GOOS != testOSWindows {
		host, port, splitErr := net.SplitHostPort(gwLn.Addr().String())
		require.NoError(t, splitErr)

		knownHosts := filepath.Join(tmp, "known_hosts")
		knownLine := fmt.Sprintf("[%s]:%s %s", host, port, string(ssh.MarshalAuthorizedKey(gwHostKey.PublicKey())))
		require.NoError(t, os.WriteFile(knownHosts, []byte(knownLine), 0o600))

		cmd := exec.CommandContext(ctx, sshBin,
			"-i", goodKeyPath,
			"-p", port,
			"-o", "IdentitiesOnly=yes",
			"-o", "BatchMode=yes",
			"-o", "StrictHostKeyChecking=yes",
			"-o", "UserKnownHostsFile="+knownHosts,
			testSSHUserTarget+"@"+host,
			"echo openssh-ed25519-ok && cat sftp-hello.txt",
		)
		out, runErr := cmd.CombinedOutput()
		require.NoError(t, runErr, "openssh cli failed: %s", string(out))
		assert.Contains(t, string(out), "openssh-ed25519-ok")
		assert.Contains(t, string(out), "hello via sftp")
	}

	// 8. Abrupt client disconnect during an active PTY session must NOT deadlock
	// gateway/in-pod cleanup or leak connection slots.
	if runtime.GOOS != testOSWindows {
		abruptClient, err := ssh.Dial("tcp", gwLn.Addr().String(), &ssh.ClientConfig{
			User:            testSSHUserTarget,
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(goodSigner)},
			HostKeyCallback: hostKeyCallback,
			Timeout:         5 * time.Second,
		})
		require.NoError(t, err)
		abruptSess, err := abruptClient.NewSession()
		require.NoError(t, err)
		require.NoError(t, abruptSess.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{}))
		require.NoError(t, abruptSess.Start("sleep 60"))
		// Drop the TCP/SSH connection immediately without exiting the shell.
		require.NoError(t, abruptClient.Close())
	}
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

	// Declined SSH channel request (upstream replies false, no transport error)
	// must record status="rejected" instead of "error".
	require.Error(t, sess.Setenv("LANG", "C"))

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

	// Dedicated error counter recorded for SSH auth failure
	sshAuthErrDP, found := findGWInt64DP(
		t,
		collected[metrics.MetricDatadErrors].Data.(metricdata.Sum[int64]).DataPoints,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadErrorReason.String(metrics.DatadErrorAuthFailed),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), sshAuthErrDP.Value)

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

	// SSH exec request counted as ok, declined env request counted as rejected (not error)
	reqDPs := collected[metrics.MetricDatadRequests].Data.(metricdata.Sum[int64]).DataPoints
	execReqDP, found := findGWInt64DP(
		t,
		reqDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadStatus.String(metrics.RequestStatusOK),
		metrics.AttrDatadRequestType.String("exec"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), execReqDP.Value)

	envRejectedDP, found := findGWInt64DP(
		t,
		reqDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadStatus.String(metrics.RequestStatusRejected),
		metrics.AttrDatadRequestType.String("env"),
	)
	require.True(t, found)
	assert.Equal(t, int64(1), envRejectedDP.Value)

	_, hasEnvErr := findGWInt64DP(
		t,
		reqDPs,
		metrics.AttrNetworkProtocolName.String(metrics.ProtocolSSH),
		metrics.AttrDatadStatus.String(metrics.RequestStatusError),
		metrics.AttrDatadRequestType.String("env"),
	)
	assert.False(t, hasEnvErr)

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

// failingListener fails every Accept, as a listener does after the process
// runs out of file descriptors, until it is closed.
type failingListener struct {
	mu      sync.Mutex
	closed  bool
	accepts atomic.Int64
}

func (l *failingListener) Accept() (net.Conn, error) {
	l.accepts.Add(1)

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return nil, net.ErrClosed
	}

	return nil, errors.New("accept tcp: too many open files")
}

func (l *failingListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.closed = true

	return nil
}

func (l *failingListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

func TestSSHServerServeListener(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// ServeListener retried a failed Accept at once with no delay and no log,
	// so an Accept error that persists, such as EMFILE, spun one CPU core and
	// left no trace of why SSH connections were refused.
	//
	// The loop now logs the error and waits with a doubling delay, as
	// net/http.Server does, before it calls Accept again.
	t.Run("backs off while Accept keeps failing", func(t *testing.T) {
		t.Parallel()

		srv, err := gateway.NewSSHServer(&mapResolver{}, nil, gateway.SSHConfig{})
		require.NoError(t, err)

		ln := &failingListener{}

		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()

		require.NoError(t, srv.ServeListener(ctx, ln))
		assert.Less(t, ln.accepts.Load(), int64(50), "Accept must not be retried in a tight loop")
	})
}
