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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	authv1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/auth/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/internal/datad/sshserver"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

type stubAuthClient struct {
	mu      sync.Mutex
	calls   atomic.Int32
	execdFn func(context.Context, *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error)
	e2bFn   func(context.Context, *authv1alpha1.AuthenticateE2BRequest) (*authv1alpha1.AuthenticateE2BResponse, error)
}

func (s *stubAuthClient) AuthenticateSSH(
	_ context.Context,
	_ *authv1alpha1.AuthenticateSSHRequest,
	_ ...grpc.CallOption,
) (*authv1alpha1.AuthenticateSSHResponse, error) {
	s.calls.Add(1)
	return &authv1alpha1.AuthenticateSSHResponse{Allowed: false}, nil
}

func (s *stubAuthClient) AuthenticateExecd(
	ctx context.Context,
	in *authv1alpha1.AuthenticateExecdRequest,
	_ ...grpc.CallOption,
) (*authv1alpha1.AuthenticateExecdResponse, error) {
	s.calls.Add(1)

	s.mu.Lock()
	fn := s.execdFn
	s.mu.Unlock()

	if fn == nil {
		return &authv1alpha1.AuthenticateExecdResponse{Allowed: false}, nil
	}

	return fn(ctx, in)
}

func (s *stubAuthClient) AuthenticateE2B(
	ctx context.Context,
	in *authv1alpha1.AuthenticateE2BRequest,
	_ ...grpc.CallOption,
) (*authv1alpha1.AuthenticateE2BResponse, error) {
	s.calls.Add(1)

	s.mu.Lock()
	fn := s.e2bFn
	s.mu.Unlock()

	if fn == nil {
		return &authv1alpha1.AuthenticateE2BResponse{Allowed: false}, nil
	}

	return fn(ctx, in)
}

func TestGRPCAuthCircuitBreaker(t *testing.T) {
	t.Parallel()

	t.Run("opens on consecutive backend failures and recovers after open delay", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			execdFn: func(_ context.Context, _ *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				return nil, status.Error(codes.Unavailable, "auth backend down")
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCircuitBreaker(3, 60*time.Millisecond),
		)

		req := gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: testAuthToken,
		}

		// 3 consecutive Unavailable errors open the circuit breaker.
		for range 3 {
			_, err := auth.AuthenticateExecd(t.Context(), req)
			require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		}

		assert.Equal(t, int32(3), client.calls.Load())

		// While open, calls fail closed immediately without hitting the gRPC client.
		_, err := auth.AuthenticateExecd(t.Context(), req)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(3), client.calls.Load(), "open circuit must short-circuit backend calls")

		// Restore backend and wait for half-open probe window.
		client.mu.Lock()
		client.execdFn = func(_ context.Context, _ *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
			return &authv1alpha1.AuthenticateExecdResponse{
				Allowed:   true,
				Namespace: testSSHNamespace,
				Workspace: testSSHWorkspace,
				UserId:    "u-1",
			}, nil
		}
		client.mu.Unlock()

		require.Eventually(t, func() bool {
			res, authErr := auth.AuthenticateExecd(t.Context(), req)
			return authErr == nil && res.Namespace == testSSHNamespace && res.Workspace == testSSHWorkspace
		}, time.Second, 15*time.Millisecond, "half-open probe should succeed and close the circuit")
	})

	t.Run("does not trip on PermissionDenied Unauthenticated or normal denials", func(t *testing.T) {
		t.Parallel()

		var step atomic.Int32

		client := &stubAuthClient{
			execdFn: func(_ context.Context, _ *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				switch step.Add(1) % 3 {
				case 1:
					return nil, status.Error(codes.PermissionDenied, "forbidden")
				case 2:
					return nil, status.Error(codes.Unauthenticated, "bad token")
				default:
					return &authv1alpha1.AuthenticateExecdResponse{Allowed: false}, nil
				}
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCircuitBreaker(2, time.Minute),
		)

		req := gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: "bad",
		}

		// Even after many denials, the circuit remains closed and every call reaches the backend.
		for range 6 {
			_, err := auth.AuthenticateExecd(t.Context(), req)
			require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		}

		assert.Equal(t, int32(6), client.calls.Load(), "normal auth denials must not trip the circuit breaker")
	})

	t.Run("does not trip on caller context cancellation", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			execdFn: func(ctx context.Context, _ *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				return nil, ctx.Err()
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCircuitBreaker(2, time.Minute),
		)

		req := gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: testAuthToken,
		}

		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()

		for range 4 {
			_, err := auth.AuthenticateExecd(canceledCtx, req)
			require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		}

		// A subsequent healthy call succeeds immediately because the breaker never opened.
		client.mu.Lock()
		client.execdFn = func(_ context.Context, _ *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
			return &authv1alpha1.AuthenticateExecdResponse{
				Allowed:   true,
				Namespace: testSSHNamespace,
				Workspace: testSSHWorkspace,
			}, nil
		}
		client.mu.Unlock()

		res, err := auth.AuthenticateExecd(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
	})

	t.Run("nil receiver fails closed without panicking", func(t *testing.T) {
		t.Parallel()

		var auth *gateway.GRPCDataPlaneAuthenticator

		_, err := auth.AuthenticateSSH(t.Context(), gateway.SSHAuthRequest{})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)

		_, err = auth.AuthenticateExecd(t.Context(), gateway.ExecdAuthRequest{})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)

		_, err = auth.AuthenticateE2B(t.Context(), gateway.E2BAuthRequest{})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
	})
}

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
	testBadPluginToken   = "bad-plugin-ns"
	testInvalidNS        = "../invalid"
	testAuthUserID       = "uid-user"
	testAuthToken        = "tok"
	testFilesPath        = "/files"
	testClientRemoteAddr = "10.0.0.1:12345"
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

	validSig := req.GetPath() == testFilesPath &&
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
	t.Parallel()

	const testAuthority = "ws-abc.example.com"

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
	edgeTLSKeyPair := ca.IssueEdgeTLSKeyPair(t, testAuthority)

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

	// Start external gRPC DataPlaneAuthService plugin.
	goodSigner, goodPubKey, _ := generateTestEd25519KeyPair(t)
	badSigner, _, _ := generateTestEd25519KeyPair(t)

	grpcLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	grpcServer := grpc.NewServer()

	authv1alpha1.RegisterDataPlaneAuthServiceServer(grpcServer, &fakeDataPlaneAuthPlugin{
		allowedUser:      "user",
		allowedAuthority: testAuthority,
		allowedPubKey:    goodPubKey,
		targetNamespace:  testSSHNamespace,
		targetWorkspace:  testSSHWorkspace,
	})

	go func() {
		_ = grpcServer.Serve(grpcLn)
	}()

	t.Cleanup(grpcServer.GracefulStop)

	_, _, failClosedErr := gateway.DialGRPCDataPlaneAuthenticator(grpcLn.Addr().String(), 3*time.Second, "")
	require.Error(t, failClosedErr, "dial without CA file or explicit insecure opt-in must fail closed")

	grpcAuth, grpcConn, err := gateway.DialGRPCDataPlaneAuthenticator(grpcLn.Addr().String(), 3*time.Second, "", gateway.WithAuthInsecure(true))
	require.NoError(t, err)
	t.Cleanup(func() { _ = grpcConn.Close() })

	gwHostKey, err := sshproto.GenerateEd25519Signer()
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
				SPIFFEID:   wsID,
			},
		},
	}

	sshGW, err := gateway.NewSSHServer(resolver, gwSrc, gateway.SSHConfig{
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
	require.True(t, caPool.AppendCertsFromPEM(ca.CertPEM()))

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

	// 1. Valid user ("user") + valid SNI + valid Ed25519 key succeeds.
	client, err := dialViaSNI(testAuthority, "user", goodSigner)
	require.NoError(t, err)
	sess, err := client.NewSession()
	require.NoError(t, err)
	out, err := sess.Output("echo grpc-sni-ok")
	require.NoError(t, err)
	assert.Contains(t, string(out), "grpc-sni-ok")

	_ = sess.Close()
	_ = client.Close()

	// 2. Wrong key is rejected by gRPC plugin.
	_, err = dialViaSNI(testAuthority, "user", badSigner)
	require.Error(t, err)

	// 3. Wrong username is rejected by gRPC plugin.
	_, err = dialViaSNI(testAuthority, "other-user", goodSigner)
	require.Error(t, err)

	// 4. Buggy/malicious plugin returning invalid Kubernetes namespace fails closed.
	_, err = dialViaSNI(testAuthority, testBadPluginToken, goodSigner)
	require.Error(t, err)
}

func TestHTTPGatewayWithGRPCAuthExecdAndE2B(t *testing.T) {
	t.Parallel()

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
		gateway.WithAuthInsecure(true),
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

	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)

	client := &http.Client{Transport: transport}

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

		resp, doErr := client.Do(req)
		require.NoError(t, doErr)

		defer func() { _ = resp.Body.Close() }()

		body, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)

		return resp.StatusCode, string(body)
	}

	// 1. Execd Host-routed request with user API key succeeds and caches positive decision.
	statusCode, body := doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: userAPIKey,
	})
	assert.Equal(t, http.StatusOK, statusCode)
	assert.Equal(t, "execd:/command", body)
	assert.Equal(t, int32(1), plugin.execdCalls.Load())

	// Second identical execd request hits cache.
	statusCode, body = doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: userAPIKey,
	})
	assert.Equal(t, http.StatusOK, statusCode)
	assert.Equal(t, "execd:/command", body)
	assert.Equal(t, int32(1), plugin.execdCalls.Load())

	// 2. Execd wrong API key is rejected (not cached).
	statusCode, _ = doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: "wrong-key",
	})
	assert.Equal(t, http.StatusUnauthorized, statusCode)

	// 3. Execd invalid plugin namespace fails closed.
	statusCode, _ = doReq(http.MethodPost, ts.URL+"/command", testAuthority, map[string]string{
		execd.AccessTokenHeader: testBadPluginToken,
	})
	assert.Equal(t, http.StatusUnauthorized, statusCode)

	// 4. E2B envd path-routed request with user API key succeeds.
	statusCode, body = doReq(
		http.MethodGet,
		ts.URL+"/namespaces/"+testSSHNamespace+"/workspaces/"+testSSHWorkspace+"/envd/files",
		"",
		map[string]string{envd.AccessTokenHeader: userAPIKey},
	)
	assert.Equal(t, http.StatusOK, statusCode)
	assert.Equal(t, "envd:/files", body)
	assert.Equal(t, int32(1), plugin.e2bCalls.Load())

	// 5. E2B envd Host-routed signed /files URL succeeds.
	statusCode, body = doReq(
		http.MethodGet,
		ts.URL+"/files?path=/workspace/hello.txt&signature="+fileSignature+"&signature_expiration=9999999999&username=user",
		testAuthority,
		nil,
	)
	assert.Equal(t, http.StatusOK, statusCode)
	assert.Equal(t, "envd:/files", body)
	assert.Equal(t, int32(2), plugin.e2bCalls.Load())

	// 6. E2B envd unknown Host is rejected.
	statusCode, _ = doReq(http.MethodGet, ts.URL+testFilesPath, "unknown.example.com", map[string]string{
		envd.AccessTokenHeader: userAPIKey,
	})
	assert.Equal(t, http.StatusUnauthorized, statusCode)
}

func TestGRPCDataPlaneAuthenticatorBackendFailure(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// AuthenticateSSH, AuthenticateExecd, and AuthenticateE2B replaced every
	// RPC error with sshproto.ErrUnauthorized and dropped the cause, so an
	// outage of the auth plugin looked the same as a wrong password and was
	// never logged.
	//
	// The authenticator still fails closed with ErrUnauthorized, but now
	// wraps the backend error and logs it.
	t.Run("fails closed and keeps the backend error", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			execdFn: func(_ context.Context, _ *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				return nil, status.Error(codes.Unavailable, "auth backend down")
			},
		}
		auth := gateway.NewGRPCDataPlaneAuthenticator(client, time.Second)

		_, err := auth.AuthenticateExecd(t.Context(), gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: "backend-down-token",
		})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, codes.Unavailable, status.Code(err))
	})

	t.Run("keeps a denied decision a plain ErrUnauthorized", func(t *testing.T) {
		t.Parallel()

		auth := gateway.NewGRPCDataPlaneAuthenticator(&stubAuthClient{}, time.Second)

		_, err := auth.AuthenticateExecd(t.Context(), gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: "denied-token",
		})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, codes.Unknown, status.Code(err))
	})
}

func TestGRPCAuthCacheKeyIsolation(t *testing.T) {
	t.Parallel()

	t.Run("execd isolates cache by method path and remote address", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			execdFn: func(_ context.Context, req *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				allowed := req.GetMethod() == http.MethodGet &&
					req.GetPath() == "/directories/list" &&
					req.GetRemoteAddr() == testClientRemoteAddr
				if !allowed {
					return &authv1alpha1.AuthenticateExecdResponse{Allowed: false}, nil
				}

				return &authv1alpha1.AuthenticateExecdResponse{
					Allowed:   true,
					Namespace: testSSHNamespace,
					Workspace: testSSHWorkspace,
				}, nil
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCacheTTL(5*time.Second),
		)

		base := gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: testAuthToken,
			Method:      http.MethodGet,
			Path:        "/directories/list",
			RemoteAddr:  testClientRemoteAddr,
		}

		res, err := auth.AuthenticateExecd(t.Context(), base)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		res, err = auth.AuthenticateExecd(t.Context(), base)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		diffMethod := base
		diffMethod.Method = http.MethodPost
		_, err = auth.AuthenticateExecd(t.Context(), diffMethod)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(2), client.calls.Load())

		diffPath := base
		diffPath.Path = "/command"
		_, err = auth.AuthenticateExecd(t.Context(), diffPath)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(3), client.calls.Load())

		diffRemote := base
		diffRemote.RemoteAddr = "10.0.0.2:12345"
		_, err = auth.AuthenticateExecd(t.Context(), diffRemote)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(4), client.calls.Load())
	})

	t.Run("e2b isolates cache by method path and remote address", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			e2bFn: func(_ context.Context, req *authv1alpha1.AuthenticateE2BRequest) (*authv1alpha1.AuthenticateE2BResponse, error) {
				allowed := req.GetMethod() == http.MethodGet &&
					req.GetPath() == testFilesPath &&
					req.GetRemoteAddr() == testClientRemoteAddr
				if !allowed {
					return &authv1alpha1.AuthenticateE2BResponse{Allowed: false}, nil
				}

				return &authv1alpha1.AuthenticateE2BResponse{
					Allowed:   true,
					Namespace: testSSHNamespace,
					Workspace: testSSHWorkspace,
				}, nil
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCacheTTL(5*time.Second),
		)

		base := gateway.E2BAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: testAuthToken,
			Method:      http.MethodGet,
			Path:        testFilesPath,
			RemoteAddr:  testClientRemoteAddr,
		}

		res, err := auth.AuthenticateE2B(t.Context(), base)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		res, err = auth.AuthenticateE2B(t.Context(), base)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		diffMethod := base
		diffMethod.Method = http.MethodPost
		_, err = auth.AuthenticateE2B(t.Context(), diffMethod)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(2), client.calls.Load())

		diffPath := base
		diffPath.Path = "/process.Process/Start"
		_, err = auth.AuthenticateE2B(t.Context(), diffPath)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(3), client.calls.Load())

		diffRemote := base
		diffRemote.RemoteAddr = "10.0.0.2:54321"
		_, err = auth.AuthenticateE2B(t.Context(), diffRemote)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(4), client.calls.Load())
	})

	t.Run("e2b avoids NUL delimiter collisions across adjacent fields", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			e2bFn: func(_ context.Context, req *authv1alpha1.AuthenticateE2BRequest) (*authv1alpha1.AuthenticateE2BResponse, error) {
				if req.GetFilePath() == "a\x00b" && req.GetUsername() == "c" {
					return &authv1alpha1.AuthenticateE2BResponse{
						Allowed:   true,
						Namespace: testSSHNamespace,
						Workspace: testSSHWorkspace,
					}, nil
				}

				return &authv1alpha1.AuthenticateE2BResponse{Allowed: false}, nil
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCacheTTL(5*time.Second),
		)

		first := gateway.E2BAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: testAuthToken,
			Method:      http.MethodGet,
			Path:        testFilesPath,
			FilePath:    "a\x00b",
			Username:    "c",
		}

		res, err := auth.AuthenticateE2B(t.Context(), first)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		second := first
		second.FilePath = "a"
		second.Username = "b\x00c"

		_, err = auth.AuthenticateE2B(t.Context(), second)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(2), client.calls.Load())
	})

	t.Run("skips cache cleanly on invalid UTF-8 fields", func(t *testing.T) {
		t.Parallel()

		client := &stubAuthClient{
			execdFn: func(_ context.Context, req *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				if req.GetPath() == "/\xff" {
					return &authv1alpha1.AuthenticateExecdResponse{
						Allowed:   true,
						Namespace: testSSHNamespace,
						Workspace: testSSHWorkspace,
					}, nil
				}

				return &authv1alpha1.AuthenticateExecdResponse{
					Allowed:   true,
					Namespace: testSSHNamespace,
					Workspace: "ws-other",
				}, nil
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCacheTTL(5*time.Second),
		)

		invalidReq := gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: testAuthToken,
			Method:      http.MethodGet,
			Path:        "/\xff",
		}

		res, err := auth.AuthenticateExecd(t.Context(), invalidReq)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		res, err = auth.AuthenticateExecd(t.Context(), invalidReq)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(2), client.calls.Load())

		validReq := invalidReq
		validReq.Path = "/valid"

		res, err = auth.AuthenticateExecd(t.Context(), validReq)
		require.NoError(t, err)
		assert.Equal(t, "ws-other", res.Workspace)
		assert.Equal(t, int32(3), client.calls.Load())

		res, err = auth.AuthenticateExecd(t.Context(), validReq)
		require.NoError(t, err)
		assert.Equal(t, "ws-other", res.Workspace)
		assert.Equal(t, int32(3), client.calls.Load())
	})
}
