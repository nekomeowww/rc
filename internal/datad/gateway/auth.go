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

package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/failsafe-go/failsafe-go"
	"github.com/failsafe-go/failsafe-go/circuitbreaker"
	"github.com/maypok86/otter/v2"
	"github.com/spiffe/go-spiffe/v2/spiffegrpc/grpccredentials"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	authv1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/auth/v1alpha1"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
	"github.com/nekomeowww/rc/pkg/telemetry"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	defaultGRPCAuthTimeout        = 3 * time.Second
	defaultAuthCacheMaxSize       = 4096
	defaultAuthCBFailureThreshold = uint(5)
	defaultAuthCBSuccessThreshold = uint(1)
	defaultAuthCBOpenDelay        = 10 * time.Second
)

// AuthResult identifies the local-cluster Workspace that an authenticated
// Data Plane request or SSH connection should be routed to.
type AuthResult struct {
	Namespace string
	Workspace string
	UserID    string
}

// SSHAuthRequest carries SSH handshake metadata and credentials for an
// external or built-in SSHAuthenticator.
type SSHAuthRequest struct {
	Username   string
	Authority  string
	RemoteAddr string
	Method     authv1alpha1.SSHAuthMethod
	PublicKey  ssh.PublicKey
	Password   []byte
}

// SSHAuthenticator validates an SSH client's credentials and maps the request
// (username, TLS SNI authority, key/password) to a local-cluster Workspace.
type SSHAuthenticator interface {
	AuthenticateSSH(ctx context.Context, req SSHAuthRequest) (AuthResult, error)
}

// ExecdAuthRequest carries OpenSandbox execd HTTP/WebSocket request metadata
// and access token for an external HTTPAuthenticator.
type ExecdAuthRequest struct {
	Authority   string
	Namespace   string
	Workspace   string
	AccessToken string
	Method      string
	Path        string
	RemoteAddr  string
}

// E2BAuthRequest carries E2B envd HTTP/ConnectRPC request metadata, access
// token, and optional signed /files URL fields for an external HTTPAuthenticator.
type E2BAuthRequest struct {
	Authority           string
	Namespace           string
	Workspace           string
	AccessToken         string
	Method              string
	Path                string
	RemoteAddr          string
	Signature           string
	SignatureExpiration int64
	FilePath            string
	Username            string
	Operation           string
}

// HTTPAuthenticator validates execd and E2B envd caller credentials and maps
// requests (via path or Host authority) to a local-cluster Workspace.
type HTTPAuthenticator interface {
	AuthenticateExecd(ctx context.Context, req ExecdAuthRequest) (AuthResult, error)
	AuthenticateE2B(ctx context.Context, req E2BAuthRequest) (AuthResult, error)
}

// GRPCAuthOption configures optional behavior on GRPCDataPlaneAuthenticator.
type GRPCAuthOption func(*GRPCDataPlaneAuthenticator)

// WithAuthCacheTTL enables a short-TTL in-memory cache for positive HTTP
// (execd and E2B) authentication decisions. Zero or negative disables caching.
func WithAuthCacheTTL(ttl time.Duration) GRPCAuthOption {
	return func(a *GRPCDataPlaneAuthenticator) {
		a.cacheTTL = ttl
	}
}

// WithAuthInsecure explicitly opts in to plaintext gRPC transport for
// DialGRPCDataPlaneAuthenticator when no CA file or SPIFFE mTLS is configured.
func WithAuthInsecure(allow bool) GRPCAuthOption {
	return func(a *GRPCDataPlaneAuthenticator) {
		a.allowInsecure = allow
	}
}

// WithAuthCircuitBreaker configures the consecutive backend-failure threshold
// and open-state delay before half-open probing for outbound gRPC auth calls.
// Zero or negative values fall back to defaults.
func WithAuthCircuitBreaker(failureThreshold uint, openDelay time.Duration) GRPCAuthOption {
	return func(a *GRPCDataPlaneAuthenticator) {
		a.cbFailureThreshold = failureThreshold
		a.cbOpenDelay = openDelay
	}
}

// GRPCDataPlaneAuthenticator delegates SSH, execd, and E2B envd authentication
// and Workspace routing to an external gRPC plugin implementing
// datad.auth.v1alpha1.DataPlaneAuthService.
type GRPCDataPlaneAuthenticator struct {
	client             authv1alpha1.DataPlaneAuthServiceClient
	timeout            time.Duration
	cacheTTL           time.Duration
	allowInsecure      bool
	cbFailureThreshold uint
	cbOpenDelay        time.Duration
	now                func() time.Time
	cache              *otter.Cache[string, AuthResult]
	breaker            circuitbreaker.CircuitBreaker[any]
}

// NewGRPCDataPlaneAuthenticator creates a gRPC-backed authenticator with the
// given client and per-RPC timeout (defaults to 3s).
func NewGRPCDataPlaneAuthenticator(
	client authv1alpha1.DataPlaneAuthServiceClient,
	timeout time.Duration,
	opts ...GRPCAuthOption,
) *GRPCDataPlaneAuthenticator {
	if timeout <= 0 {
		timeout = defaultGRPCAuthTimeout
	}

	auth := &GRPCDataPlaneAuthenticator{
		client:  client,
		timeout: timeout,
		now:     time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(auth)
		}
	}

	failureThreshold := auth.cbFailureThreshold
	if failureThreshold == 0 {
		failureThreshold = defaultAuthCBFailureThreshold
	}

	openDelay := auth.cbOpenDelay
	if openDelay <= 0 {
		openDelay = defaultAuthCBOpenDelay
	}

	auth.breaker = circuitbreaker.NewBuilder[any]().
		HandleIf(func(_ any, err error) bool {
			return isAuthBackendFailure(err)
		}).
		WithFailureThreshold(failureThreshold).
		WithSuccessThreshold(defaultAuthCBSuccessThreshold).
		WithDelay(openDelay).
		OnOpen(func(circuitbreaker.StateChangedEvent) {
			ctrl.Log.WithName("data-plane-gateway").Info("Opened data plane auth circuit breaker; calls fail closed until the plugin recovers", "openDelay", openDelay)
		}).
		OnClose(func(circuitbreaker.StateChangedEvent) {
			ctrl.Log.WithName("data-plane-gateway").Info("Closed data plane auth circuit breaker")
		}).
		Build()

	if auth.cacheTTL > 0 {
		auth.cache = otter.Must(&otter.Options[string, AuthResult]{
			MaximumSize:      defaultAuthCacheMaxSize,
			ExpiryCalculator: otter.ExpiryWriting[string, AuthResult](auth.cacheTTL),
			Clock: funcClock{
				now: func() time.Time {
					return auth.now()
				},
			},
		})
	}

	return auth
}

// DialGRPCDataPlaneAuthenticator dials target and returns a
// GRPCDataPlaneAuthenticator together with the underlying gRPC ClientConn
// (which the caller must close). When caFile is non-empty, TLS transport
// credentials verified against caFile are used; otherwise insecure transport
// is used for cluster-local plugins.
func DialGRPCDataPlaneAuthenticator(
	target string,
	timeout time.Duration,
	caFile string,
	opts ...GRPCAuthOption,
) (*GRPCDataPlaneAuthenticator, *grpc.ClientConn, error) {
	if strings.TrimSpace(target) == "" {
		return nil, nil, errors.New("gRPC data plane auth plugin target is required")
	}

	var probe GRPCDataPlaneAuthenticator

	for _, opt := range opts {
		if opt != nil {
			opt(&probe)
		}
	}

	var creds credentials.TransportCredentials

	switch {
	case strings.TrimSpace(caFile) != "":
		caPEM, err := os.ReadFile(caFile)
		if err != nil {
			return nil, nil, fmt.Errorf("read gRPC auth CA %s: %w", caFile, err)
		}

		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, nil, errors.New("parse gRPC auth CA " + caFile + ": no certificates found")
		}

		creds = credentials.NewTLS(&tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
		})
	case probe.allowInsecure:
		creds = insecure.NewCredentials()
	default:
		return nil, nil, errors.New("gRPC data plane auth requires a CA file, SPIFFE mTLS, or explicit WithAuthInsecure(true)")
	}

	return dialGRPCWithCreds(target, timeout, creds, opts...)
}

// DialGRPCDataPlaneAuthenticatorWithSPIFFE dials target using SPIFFE mTLS
// transport credentials, authorizing the server's SPIFFE ID against serverID.
func DialGRPCDataPlaneAuthenticatorWithSPIFFE(
	target string,
	timeout time.Duration,
	src providerspiffe.X509Source,
	serverID spiffeid.ID,
	opts ...GRPCAuthOption,
) (*GRPCDataPlaneAuthenticator, *grpc.ClientConn, error) {
	if strings.TrimSpace(target) == "" {
		return nil, nil, errors.New("gRPC data plane auth plugin target is required")
	}

	if src == nil {
		return nil, nil, errors.New("SPIFFE X509Source is required for gRPC SPIFFE mTLS")
	}

	if serverID.IsZero() {
		return nil, nil, errors.New("server SPIFFE ID is required for gRPC SPIFFE mTLS")
	}

	creds := grpccredentials.MTLSClientCredentials(src, src, tlsconfig.AuthorizeID(serverID))

	return dialGRPCWithCreds(target, timeout, creds, opts...)
}

func dialGRPCWithCreds(
	target string,
	timeout time.Duration,
	creds credentials.TransportCredentials,
	opts ...GRPCAuthOption,
) (*GRPCDataPlaneAuthenticator, *grpc.ClientConn, error) {
	conn, err := grpc.NewClient(
		target,
		grpc.WithTransportCredentials(creds),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler(
			otelgrpc.WithPropagators(telemetry.Propagator()),
		)),
	)
	if err != nil {
		return nil, nil, fmt.Errorf("dial gRPC auth plugin %s: %w", target, err)
	}

	client := authv1alpha1.NewDataPlaneAuthServiceClient(conn)

	return NewGRPCDataPlaneAuthenticator(client, timeout, opts...), conn, nil
}

// AuthenticateSSH calls DataPlaneAuthService.AuthenticateSSH. Any RPC error,
// denied response, or invalid Kubernetes label fails closed.
func (a *GRPCDataPlaneAuthenticator) AuthenticateSSH(ctx context.Context, req SSHAuthRequest) (AuthResult, error) {
	if a == nil || a.client == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	pbReq := &authv1alpha1.AuthenticateSSHRequest{
		Username:   req.Username,
		Authority:  req.Authority,
		RemoteAddr: req.RemoteAddr,
		Method:     req.Method,
	}

	switch req.Method {
	case authv1alpha1.SSHAuthMethod_SSH_AUTH_METHOD_PUBLIC_KEY:
		if req.PublicKey == nil {
			return AuthResult{}, sshproto.ErrUnauthorized
		}

		pbReq.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(req.PublicKey)))
		pbReq.PublicKeyFingerprint = ssh.FingerprintSHA256(req.PublicKey)
	case authv1alpha1.SSHAuthMethod_SSH_AUTH_METHOD_PASSWORD:
		pbReq.Password = string(req.Password)
	default:
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	resp, err := failsafe.WithAny[*authv1alpha1.AuthenticateSSHResponse](a.breaker).
		WithContext(ctx).
		Get(func() (*authv1alpha1.AuthenticateSSHResponse, error) {
			rpcCtx, cancel := context.WithTimeout(ctx, a.timeout)
			defer cancel()

			return a.client.AuthenticateSSH(rpcCtx, pbReq)
		})
	if err != nil || resp == nil {
		return AuthResult{}, failClosed("AuthenticateSSH", err)
	}

	return validateAuthDecision(resp.GetAllowed(), resp.GetNamespace(), resp.GetWorkspace(), resp.GetUserId())
}

// AuthenticateExecd calls DataPlaneAuthService.AuthenticateExecd. Positive
// decisions may be cached briefly when WithAuthCacheTTL is configured.
func (a *GRPCDataPlaneAuthenticator) AuthenticateExecd(ctx context.Context, req ExecdAuthRequest) (AuthResult, error) {
	if a == nil || a.client == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	cacheKey := a.execdCacheKey(req)
	if cached, ok := a.lookupCache(cacheKey); ok {
		return cached, nil
	}

	resp, err := failsafe.WithAny[*authv1alpha1.AuthenticateExecdResponse](a.breaker).
		WithContext(ctx).
		Get(func() (*authv1alpha1.AuthenticateExecdResponse, error) {
			rpcCtx, cancel := context.WithTimeout(ctx, a.timeout)
			defer cancel()

			return a.client.AuthenticateExecd(rpcCtx, &authv1alpha1.AuthenticateExecdRequest{
				Authority:   req.Authority,
				Namespace:   req.Namespace,
				Workspace:   req.Workspace,
				AccessToken: req.AccessToken,
				Method:      req.Method,
				Path:        req.Path,
				RemoteAddr:  req.RemoteAddr,
			})
		})
	if err != nil || resp == nil {
		return AuthResult{}, failClosed("AuthenticateExecd", err)
	}

	res, err := validateAuthDecision(resp.GetAllowed(), resp.GetNamespace(), resp.GetWorkspace(), resp.GetUserId())
	if err != nil {
		return AuthResult{}, err
	}

	a.storeCache(cacheKey, res)

	return res, nil
}

// AuthenticateE2B calls DataPlaneAuthService.AuthenticateE2B. Positive
// decisions may be cached briefly when WithAuthCacheTTL is configured.
func (a *GRPCDataPlaneAuthenticator) AuthenticateE2B(ctx context.Context, req E2BAuthRequest) (AuthResult, error) {
	if a == nil || a.client == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	cacheKey := a.e2bCacheKey(req)
	if cached, ok := a.lookupCache(cacheKey); ok {
		return cached, nil
	}

	resp, err := failsafe.WithAny[*authv1alpha1.AuthenticateE2BResponse](a.breaker).
		WithContext(ctx).
		Get(func() (*authv1alpha1.AuthenticateE2BResponse, error) {
			rpcCtx, cancel := context.WithTimeout(ctx, a.timeout)
			defer cancel()

			return a.client.AuthenticateE2B(rpcCtx, &authv1alpha1.AuthenticateE2BRequest{
				Authority:           req.Authority,
				Namespace:           req.Namespace,
				Workspace:           req.Workspace,
				AccessToken:         req.AccessToken,
				Method:              req.Method,
				Path:                req.Path,
				RemoteAddr:          req.RemoteAddr,
				Signature:           req.Signature,
				SignatureExpiration: req.SignatureExpiration,
				FilePath:            req.FilePath,
				Username:            req.Username,
				Operation:           req.Operation,
			})
		})
	if err != nil || resp == nil {
		return AuthResult{}, failClosed("AuthenticateE2B", err)
	}

	res, err := validateAuthDecision(resp.GetAllowed(), resp.GetNamespace(), resp.GetWorkspace(), resp.GetUserId())
	if err != nil {
		return AuthResult{}, err
	}

	a.storeCache(cacheKey, res)

	return res, nil
}

// failClosed returns the error of a failed auth RPC named method. It is
// always sshproto.ErrUnauthorized, so every caller fails closed. A backend
// failure is also logged and wrapped, so an outage of the auth plugin stays
// distinct from a wrong credential. A call refused by the open circuit
// breaker is not logged again: the breaker logs when it opens and closes.
func failClosed(method string, err error) error {
	if !isAuthBackendFailure(err) {
		return sshproto.ErrUnauthorized
	}

	if !errors.Is(err, circuitbreaker.ErrOpen) {
		ctrl.Log.WithName("data-plane-gateway").Error(err, "Data plane auth plugin call failed", "method", method)
	}

	return fmt.Errorf("%w: data plane auth plugin %s: %w", sshproto.ErrUnauthorized, method, err)
}

func isAuthBackendFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}

	st, ok := status.FromError(err)
	if !ok {
		return true
	}

	switch st.Code() {
	case codes.OK,
		codes.Canceled,
		codes.InvalidArgument,
		codes.NotFound,
		codes.PermissionDenied,
		codes.Unauthenticated,
		codes.FailedPrecondition:
		return false
	default:
		return true
	}
}

func validateAuthDecision(allowed bool, ns, ws, userID string) (AuthResult, error) {
	if !allowed {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	if !dns1123LabelRegexp.MatchString(ns) || !dns1123LabelRegexp.MatchString(ws) {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	return AuthResult{
		Namespace: ns,
		Workspace: ws,
		UserID:    userID,
	}, nil
}

func (a *GRPCDataPlaneAuthenticator) execdCacheKey(req ExecdAuthRequest) string {
	if a.cacheTTL <= 0 {
		return ""
	}

	return hashCacheParts(
		protocolExecd,
		req.Authority,
		req.Namespace,
		req.Workspace,
		req.AccessToken,
	)
}

func (a *GRPCDataPlaneAuthenticator) e2bCacheKey(req E2BAuthRequest) string {
	if a.cacheTTL <= 0 {
		return ""
	}

	return hashCacheParts(
		protocolEnvd,
		req.Authority,
		req.Namespace,
		req.Workspace,
		req.AccessToken,
		req.Signature,
		strconv.FormatInt(req.SignatureExpiration, 10),
		req.FilePath,
		req.Username,
		req.Operation,
	)
}

func hashCacheParts(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}

	return hex.EncodeToString(h.Sum(nil))
}

func (a *GRPCDataPlaneAuthenticator) lookupCache(key string) (AuthResult, bool) {
	if a.cache == nil || key == "" {
		return AuthResult{}, false
	}

	return a.cache.GetIfPresent(key)
}

func (a *GRPCDataPlaneAuthenticator) storeCache(key string, result AuthResult) {
	if a.cache == nil || key == "" {
		return
	}

	a.cache.Set(key, result)
}
