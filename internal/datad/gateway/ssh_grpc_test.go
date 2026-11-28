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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	authv1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/auth/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/datad/pki"
	datadssh "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/ssh"
	"github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
)

type fakeDataPlaneAuthPlugin struct {
	authv1alpha1.UnimplementedDataPlaneAuthServiceServer
	allowedUser      string
	allowedAuthority string
	allowedPubKey    string
	allowedAPIKey    string
	allowedSignature string
	targetNamespace  string
	targetWorkspace  string

	execdCalls atomic.Int32
	e2bCalls   atomic.Int32
}

const (
	testBadPluginToken = "bad-plugin-ns"
	testInvalidNS      = "../invalid"
	testAuthUserID     = "uid-neko"
)

func (f *fakeDataPlaneAuthPlugin) AuthenticateSSH(
	_ context.Context,
	req *authv1alpha1.AuthenticateSSHRequest,
) (*authv1alpha1.AuthenticateSSHResponse, error) {
	if req.GetUsername() == testBadPluginToken {
		return &authv1alpha1.AuthenticateSSHResponse{
			Allowed:   true,
			Namespace: testInvalidNS,
			Workspace: testSSHWorkspace,
		}, nil
	}
	if req.GetMethod() != authv1alpha1.SSHAuthMethod_SSH_AUTH_METHOD_PUBLIC_KEY {
		return &authv1alpha1.AuthenticateSSHResponse{Allowed: false, DenyReason: "pubkey required"}, nil
	}
	if req.GetUsername() != f.allowedUser || req.GetAuthority() != f.allowedAuthority {
		return &authv1alpha1.AuthenticateSSHResponse{Allowed: false, DenyReason: "unknown user or host"}, nil
	}
	if strings.TrimSpace(req.GetPublicKey()) != strings.TrimSpace(f.allowedPubKey) ||
		!strings.HasPrefix(req.GetPublicKeyFingerprint(), "SHA256:") {
		return &authv1alpha1.AuthenticateSSHResponse{Allowed: false, DenyReason: "key mismatch"}, nil
	}
	return &authv1alpha1.AuthenticateSSHResponse{
		Allowed:   true,
		Namespace: f.targetNamespace,
		Workspace: f.targetWorkspace,
		UserId:    testAuthUserID,
	}, nil
}

func (f *fakeDataPlaneAuthPlugin) AuthenticateExecd(
	_ context.Context,
	req *authv1alpha1.AuthenticateExecdRequest,
) (*authv1alpha1.AuthenticateExecdResponse, error) {
	f.execdCalls.Add(1)
	if req.GetAccessToken() == testBadPluginToken {
		return &authv1alpha1.AuthenticateExecdResponse{
			Allowed:   true,
			Namespace: testInvalidNS,
			Workspace: testSSHWorkspace,
		}, nil
	}
	if req.GetAccessToken() != f.allowedAPIKey {
		return &authv1alpha1.AuthenticateExecdResponse{Allowed: false, DenyReason: "invalid api key"}, nil
	}
	if req.GetNamespace() != "" && (req.GetNamespace() != f.targetNamespace || req.GetWorkspace() != f.targetWorkspace) {
		return &authv1alpha1.AuthenticateExecdResponse{Allowed: false, DenyReason: "workspace mismatch"}, nil
	}
	if req.GetNamespace() == "" && req.GetAuthority() != f.allowedAuthority {
		return &authv1alpha1.AuthenticateExecdResponse{Allowed: false, DenyReason: "unknown host"}, nil
	}
	return &authv1alpha1.AuthenticateExecdResponse{
		Allowed:   true,
		Namespace: f.targetNamespace,
		Workspace: f.targetWorkspace,
		UserId:    testAuthUserID,
	}, nil
}

func (f *fakeDataPlaneAuthPlugin) AuthenticateE2B(
	_ context.Context,
	req *authv1alpha1.AuthenticateE2BRequest,
) (*authv1alpha1.AuthenticateE2BResponse, error) {
	f.e2bCalls.Add(1)
	if req.GetAccessToken() == testBadPluginToken {
		return &authv1alpha1.AuthenticateE2BResponse{
			Allowed:   true,
			Namespace: testInvalidNS,
			Workspace: testSSHWorkspace,
		}, nil
	}
	validToken := req.GetAccessToken() != "" && req.GetAccessToken() == f.allowedAPIKey
	validSig := req.GetPath() == "/files" &&
		req.GetSignature() != "" &&
		req.GetSignature() == f.allowedSignature &&
		req.GetFilePath() == "/workspace/hello.txt" &&
		req.GetOperation() == "read"
	if !validToken && !validSig {
		return &authv1alpha1.AuthenticateE2BResponse{Allowed: false, DenyReason: "invalid credential"}, nil
	}
	if req.GetNamespace() == "" && req.GetAuthority() != f.allowedAuthority {
		return &authv1alpha1.AuthenticateE2BResponse{Allowed: false, DenyReason: "unknown host"}, nil
	}
	return &authv1alpha1.AuthenticateE2BResponse{
		Allowed:   true,
		Namespace: f.targetNamespace,
		Workspace: f.targetWorkspace,
		UserId:    testAuthUserID,
	}, nil
}

func TestSSHGatewayWithGRPCPluginAndTLSSNI(t *testing.T) {
	const testAuthority = "ws-abc.example.com"

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	workspaceDir := filepath.Join(tmp, "workspace")
	require.NoError(t, os.MkdirAll(homeDir, 0o755))
	require.NoError(t, os.MkdirAll(workspaceDir, 0o755))

	// Internal Data Plane CA & Pod mTLS certs.
	ca, err := pki.GenerateCA(time.Hour)
	require.NoError(t, err)
	serverName := pki.WorkspaceServerName(testSSHNamespace, testSSHWorkspace)
	podCert, err := pki.IssueServerCert(ca.CertPEM, ca.KeyPEM, serverName, time.Hour)
	require.NoError(t, err)
	cliCert, err := pki.IssueClientCert(ca.CertPEM, ca.KeyPEM, "", time.Hour)
	require.NoError(t, err)
	// Edge TLS cert for ws-abc.example.com.
	edgeCert, err := pki.IssueServerCert(ca.CertPEM, ca.KeyPEM, testAuthority, time.Hour)
	require.NoError(t, err)
	edgeTLSKeyPair, err := tls.X509KeyPair(edgeCert.CertPEM, edgeCert.KeyPEM)
	require.NoError(t, err)

	certDir := filepath.Join(tmp, "certs")
	require.NoError(t, os.MkdirAll(certDir, 0o700))
	caFile := filepath.Join(certDir, "ca.crt")
	certFile := filepath.Join(certDir, "tls.crt")
	keyFile := filepath.Join(certDir, "tls.key")
	require.NoError(t, os.WriteFile(caFile, ca.CertPEM, 0o600))
	require.NoError(t, os.WriteFile(certFile, podCert.CertPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, podCert.KeyPEM, 0o600))

	supervisor := rckube.NewSupervisor(
		filepath.Join(tmp, "state"),
		2*time.Second,
		rckube.WithRoots(homeDir, workspaceDir, filepath.Join(tmp, "run")),
	)
	t.Cleanup(supervisor.Shutdown)

	// Start in-Pod mTLS SSH server.
	podSSH := datadssh.NewServer(supervisor, homeDir, workspaceDir)
	podLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	podErrCh := make(chan error, 1)
	go func() {
		podErrCh <- podSSH.ServeListener(ctx, podLn, datadssh.Config{
			CAFile:       caFile,
			CertFile:     certFile,
			KeyFile:      keyFile,
			HomeDir:      homeDir,
			WorkspaceDir: workspaceDir,
		})
	}()

	// Start external gRPC DataPlaneAuthService plugin.
	goodSigner, goodPubKey, _ := generateTestEd25519KeyPair(t)
	badSigner, _, _ := generateTestEd25519KeyPair(t)

	grpcLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	grpcServer := grpc.NewServer()
	authv1alpha1.RegisterDataPlaneAuthServiceServer(grpcServer, &fakeDataPlaneAuthPlugin{
		allowedUser:      "neko",
		allowedAuthority: testAuthority,
		allowedPubKey:    goodPubKey,
		targetNamespace:  testSSHNamespace,
		targetWorkspace:  testSSHWorkspace,
	})
	go func() {
		_ = grpcServer.Serve(grpcLn)
	}()
	t.Cleanup(grpcServer.GracefulStop)

	grpcAuth, grpcConn, err := gateway.DialGRPCDataPlaneAuthenticator(grpcLn.Addr().String(), 3*time.Second, "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = grpcConn.Close() })

	gwHostKey, err := datadssh.GenerateEd25519Signer()
	require.NoError(t, err)
	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:  testSSHNamespace,
				Name:       testSSHWorkspace,
				Ready:      true,
				State:      testSSHStateRunning,
				SSHAddress: podLn.Addr().String(),
				SSHEnabled: true,
				ServerName: serverName,
			},
		},
	}
	certProvider := func(_ context.Context) ([]byte, []byte, []byte, error) {
		return ca.CertPEM, cliCert.CertPEM, cliCert.KeyPEM, nil
	}

	sshGW, err := gateway.NewSSHServer(resolver, certProvider, gateway.SSHConfig{
		HostKey:       gwHostKey,
		Authenticator: grpcAuth,
	})
	require.NoError(t, err)

	unified := gateway.NewUnifiedTLSServer(http.NotFoundHandler(), sshGW)
	gwLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	gwErrCh := make(chan error, 1)
	go func() {
		gwErrCh <- unified.ServeListener(ctx, gwLn, &tls.Config{
			Certificates: []tls.Certificate{edgeTLSKeyPair},
			NextProtos:   []string{testSSHALPN},
		})
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-gwErrCh)
		require.NoError(t, <-podErrCh)
	})

	caPool := x509.NewCertPool()
	require.True(t, caPool.AppendCertsFromPEM(ca.CertPEM))

	dialViaSNI := func(sni, user string, signer ssh.Signer) (*ssh.Client, error) {
		tlsConn, dialErr := tls.Dial("tcp", gwLn.Addr().String(), &tls.Config{
			RootCAs:    caPool,
			ServerName: sni,
			NextProtos: []string{testSSHALPN},
		})
		if dialErr != nil {
			return nil, dialErr
		}
		c, chans, reqs, sshErr := ssh.NewClientConn(tlsConn, sni, &ssh.ClientConfig{
			User:            user,
			Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: ssh.FixedHostKey(gwHostKey.PublicKey()),
			Timeout:         5 * time.Second,
		})
		if sshErr != nil {
			_ = tlsConn.Close()
			return nil, sshErr
		}
		return ssh.NewClient(c, chans, reqs), nil
	}

	// 1. Valid user ("neko") + valid SNI + valid Ed25519 key succeeds.
	client, err := dialViaSNI(testAuthority, "neko", goodSigner)
	require.NoError(t, err)
	sess, err := client.NewSession()
	require.NoError(t, err)
	out, err := sess.Output("echo grpc-sni-ok")
	require.NoError(t, err)
	assert.Contains(t, string(out), "grpc-sni-ok")
	_ = sess.Close()
	_ = client.Close()

	// 2. Wrong key is rejected by gRPC plugin.
	_, err = dialViaSNI(testAuthority, "neko", badSigner)
	require.Error(t, err)

	// 3. Wrong username is rejected by gRPC plugin.
	_, err = dialViaSNI(testAuthority, "other-user", goodSigner)
	require.Error(t, err)

	// 4. Buggy/malicious plugin returning invalid Kubernetes namespace fails closed.
	_, err = dialViaSNI(testAuthority, testBadPluginToken, goodSigner)
	require.Error(t, err)
}

func TestHTTPGatewayWithGRPCAuthExecdAndE2B(t *testing.T) {
	const (
		testAuthority = "ws-abc.example.com"
		userAPIKey    = "user-api-key-0123456789abcdef"
		fileSignature = "v1_signed_ok"
	)

	// Fake upstream execd and E2B envd servers verifying token stripping.
	execdUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get(execd.AccessTokenHeader))
		assert.Empty(t, r.Header.Get(envd.AccessTokenHeader))
		assert.Empty(t, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("execd:" + r.URL.Path))
	}))
	t.Cleanup(execdUpstream.Close)

	envdUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(t, r.Header.Get(envd.AccessTokenHeader))
		assert.Empty(t, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte("envd:" + r.URL.Path))
	}))
	t.Cleanup(envdUpstream.Close)

	plugin := &fakeDataPlaneAuthPlugin{
		allowedAuthority: testAuthority,
		allowedAPIKey:    userAPIKey,
		allowedSignature: fileSignature,
		targetNamespace:  testSSHNamespace,
		targetWorkspace:  testSSHWorkspace,
	}

	grpcLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	grpcServer := grpc.NewServer()
	authv1alpha1.RegisterDataPlaneAuthServiceServer(grpcServer, plugin)
	go func() {
		_ = grpcServer.Serve(grpcLn)
	}()
	t.Cleanup(grpcServer.GracefulStop)

	grpcAuth, grpcConn, err := gateway.DialGRPCDataPlaneAuthenticator(
		grpcLn.Addr().String(),
		3*time.Second,
		"",
		gateway.WithAuthCacheTTL(5*time.Second),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = grpcConn.Close() })

	resolver := &mapResolver{
		targets: map[string]gateway.Target{
			testSSHTargetKey: {
				Namespace:    testSSHNamespace,
				Name:         testSSHWorkspace,
				Ready:        true,
				State:        testSSHStateRunning,
				ExecdAddress: strings.TrimPrefix(execdUpstream.URL, "http://"),
				Address:      strings.TrimPrefix(envdUpstream.URL, "http://"),
				Insecure:     true,
			},
		},
	}

	gw := gateway.NewServer(resolver, nil, gateway.WithHTTPAuthenticator(grpcAuth))
	ts := httptest.NewServer(gw.Handler())
	t.Cleanup(ts.Close)

	doReq := func(method, url, host string, headers map[string]string) (int, string) {
		t.Helper()
		req, reqErr := http.NewRequestWithContext(context.Background(), method, url, nil)
		require.NoError(t, reqErr)
		if host != "" {
			req.Host = host
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, doErr := http.DefaultClient.Do(req)
		require.NoError(t, doErr)
		defer func() { _ = resp.Body.Close() }()
		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		return resp.StatusCode, string(body)
	}

	// 1. Execd Host-routed request with user API key succeeds and caches positive decision.
	status, body := doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: userAPIKey,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "execd:/command", body)
	assert.Equal(t, int32(1), plugin.execdCalls.Load())

	// Second identical execd request hits cache.
	status, body = doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: userAPIKey,
	})
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "execd:/command", body)
	assert.Equal(t, int32(1), plugin.execdCalls.Load())

	// 2. Execd wrong API key is rejected (not cached).
	status, _ = doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: "wrong-key",
	})
	assert.Equal(t, http.StatusUnauthorized, status)

	// 3. Execd invalid plugin namespace fails closed.
	status, _ = doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: testBadPluginToken,
	})
	assert.Equal(t, http.StatusUnauthorized, status)

	// 4. E2B envd path-routed request with user API key succeeds.
	status, body = doReq(
		http.MethodGet,
		ts.URL+"/namespaces/"+testSSHNamespace+"/workspaces/"+testSSHWorkspace+"/envd/files",
		"",
		map[string]string{envd.AccessTokenHeader: userAPIKey},
	)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "envd:/files", body)
	assert.Equal(t, int32(1), plugin.e2bCalls.Load())

	// 5. E2B envd Host-routed signed /files URL succeeds.
	status, body = doReq(
		http.MethodGet,
		ts.URL+"/files?path=/workspace/hello.txt&signature="+fileSignature+"&signature_expiration=9999999999&username=user",
		testAuthority,
		nil,
	)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "envd:/files", body)
	assert.Equal(t, int32(2), plugin.e2bCalls.Load())

	// 6. E2B envd unknown Host is rejected.
	status, _ = doReq(http.MethodGet, ts.URL+"/files", "unknown.example.com", map[string]string{
		envd.AccessTokenHeader: userAPIKey,
	})
	assert.Equal(t, http.StatusUnauthorized, status)
}
