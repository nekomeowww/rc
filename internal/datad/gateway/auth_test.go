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
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	authv1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/auth/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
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
			AccessToken: "tok",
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
			AccessToken: "tok",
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

func TestGRPCAuthCacheSecurity(t *testing.T) {
	t.Parallel()

	t.Run("expired signed files URL fails closed instead of hitting cache", func(t *testing.T) {
		t.Parallel()

		const filesPath = "/files"

		now := time.Unix(1_700_000_000, 0)
		exp := now.Add(2 * time.Second).Unix()

		var clockMu sync.Mutex

		currentTime := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()

			return now
		}

		client := &stubAuthClient{
			e2bFn: func(_ context.Context, req *authv1alpha1.AuthenticateE2BRequest) (*authv1alpha1.AuthenticateE2BResponse, error) {
				if req.GetSignature() == "v1_signed_ok" && req.GetSignatureExpiration() == exp {
					return &authv1alpha1.AuthenticateE2BResponse{
						Allowed:   true,
						Namespace: testSSHNamespace,
						Workspace: testSSHWorkspace,
						UserId:    "u-signed",
					}, nil
				}

				return &authv1alpha1.AuthenticateE2BResponse{Allowed: false}, nil
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCacheTTL(30*time.Second),
			gateway.WithAuthClock(currentTime),
		)

		req := gateway.E2BAuthRequest{
			Namespace:           testSSHNamespace,
			Workspace:           testSSHWorkspace,
			Method:              http.MethodGet,
			Path:                filesPath,
			Signature:           "v1_signed_ok",
			SignatureExpiration: exp,
			FilePath:            "/workspace/hello.txt",
			Username:            "user",
			Operation:           "read",
		}

		// Initial call populates the cache.
		res, err := auth.AuthenticateE2B(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		// While still unexpired, a repeat call hits the cache.
		clockMu.Lock()
		now = now.Add(time.Second)
		clockMu.Unlock()

		res, err = auth.AuthenticateE2B(t.Context(), req)
		require.NoError(t, err)
		assert.Equal(t, testSSHWorkspace, res.Workspace)
		assert.Equal(t, int32(1), client.calls.Load())

		// Once SignatureExpiration has passed (even well inside cacheTTL), fail closed immediately.
		clockMu.Lock()
		now = time.Unix(exp+1, 0)
		clockMu.Unlock()

		_, err = auth.AuthenticateE2B(t.Context(), req)
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(1), client.calls.Load(), "expired signed URL must fail closed without hitting cache or backend")
	})

	t.Run("cached positive decision does not bypass method or path RBAC", func(t *testing.T) {
		t.Parallel()

		const (
			filesPath     = "/files"
			readonlyToken = "readonly-tok"
		)

		client := &stubAuthClient{
			execdFn: func(_ context.Context, req *authv1alpha1.AuthenticateExecdRequest) (*authv1alpha1.AuthenticateExecdResponse, error) {
				if req.GetMethod() == http.MethodGet && req.GetPath() == "/metrics" {
					return &authv1alpha1.AuthenticateExecdResponse{
						Allowed:   true,
						Namespace: testSSHNamespace,
						Workspace: testSSHWorkspace,
						UserId:    "u-readonly",
					}, nil
				}

				return &authv1alpha1.AuthenticateExecdResponse{Allowed: false}, nil
			},
			e2bFn: func(_ context.Context, req *authv1alpha1.AuthenticateE2BRequest) (*authv1alpha1.AuthenticateE2BResponse, error) {
				if req.GetMethod() == http.MethodGet && req.GetPath() == filesPath {
					return &authv1alpha1.AuthenticateE2BResponse{
						Allowed:   true,
						Namespace: testSSHNamespace,
						Workspace: testSSHWorkspace,
						UserId:    "u-readonly",
					}, nil
				}

				return &authv1alpha1.AuthenticateE2BResponse{Allowed: false}, nil
			},
		}

		auth := gateway.NewGRPCDataPlaneAuthenticator(
			client,
			time.Second,
			gateway.WithAuthCacheTTL(30*time.Second),
		)

		// Prime execd cache with allowed GET /metrics.
		execdGet := gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: readonlyToken,
			Method:      http.MethodGet,
			Path:        "/metrics",
		}
		_, err := auth.AuthenticateExecd(t.Context(), execdGet)
		require.NoError(t, err)
		assert.Equal(t, int32(1), client.calls.Load())

		// Identical GET /metrics hits cache.
		_, err = auth.AuthenticateExecd(t.Context(), execdGet)
		require.NoError(t, err)
		assert.Equal(t, int32(1), client.calls.Load())

		// Subsequent denied POST /command on same workspace/token must NOT reuse cached GET /metrics decision.
		_, err = auth.AuthenticateExecd(t.Context(), gateway.ExecdAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: readonlyToken,
			Method:      http.MethodPost,
			Path:        "/command",
		})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(2), client.calls.Load())

		// Prime E2B cache with allowed GET /files.
		e2bGet := gateway.E2BAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: readonlyToken,
			Method:      http.MethodGet,
			Path:        filesPath,
		}
		_, err = auth.AuthenticateE2B(t.Context(), e2bGet)
		require.NoError(t, err)
		assert.Equal(t, int32(3), client.calls.Load())

		// Subsequent denied POST /files on same workspace/token must NOT reuse cached GET /files decision.
		_, err = auth.AuthenticateE2B(t.Context(), gateway.E2BAuthRequest{
			Namespace:   testSSHNamespace,
			Workspace:   testSSHWorkspace,
			AccessToken: readonlyToken,
			Method:      http.MethodPost,
			Path:        filesPath,
		})
		require.ErrorIs(t, err, sshproto.ErrUnauthorized)
		assert.Equal(t, int32(4), client.calls.Load())
	})
}
