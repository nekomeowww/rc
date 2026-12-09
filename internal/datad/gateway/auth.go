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
	"sync"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffegrpc/grpccredentials"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/spiffe/go-spiffe/v2/spiffetls/tlsconfig"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	authv1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/auth/v1alpha1"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

const (
	defaultGRPCAuthTimeout  = 3 * time.Second
	defaultAuthCacheMaxSize = 4096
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

type authCacheEntry struct {
	result    AuthResult
	expiresAt time.Time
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

// GRPCDataPlaneAuthenticator delegates SSH, execd, and E2B envd authentication
// and Workspace routing to an external gRPC plugin implementing
// datad.auth.v1alpha1.DataPlaneAuthService.
type GRPCDataPlaneAuthenticator struct {
	client        authv1alpha1.DataPlaneAuthServiceClient
	timeout       time.Duration
	cacheTTL      time.Duration
	allowInsecure bool
	now           func() time.Time

	cacheMu sync.Mutex
	cache   map[string]authCacheEntry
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

	a := &GRPCDataPlaneAuthenticator{
		client:  client,
		timeout: timeout,
		now:     time.Now,
		cache:   make(map[string]authCacheEntry),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(a)
		}
	}

	return a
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
			return nil, nil, fmt.Errorf("parse gRPC auth CA %s: no certificates found", caFile)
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
	if a.client == nil {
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

	rpcCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	resp, err := a.client.AuthenticateSSH(rpcCtx, pbReq)
	if err != nil || resp == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	return validateAuthDecision(resp.GetAllowed(), resp.GetNamespace(), resp.GetWorkspace(), resp.GetUserId())
}

// AuthenticateExecd calls DataPlaneAuthService.AuthenticateExecd. Positive
// decisions may be cached briefly when WithAuthCacheTTL is configured.
func (a *GRPCDataPlaneAuthenticator) AuthenticateExecd(ctx context.Context, req ExecdAuthRequest) (AuthResult, error) {
	if a.client == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	cacheKey := a.execdCacheKey(req)
	if cached, ok := a.lookupCache(cacheKey); ok {
		return cached, nil
	}

	rpcCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	resp, err := a.client.AuthenticateExecd(rpcCtx, &authv1alpha1.AuthenticateExecdRequest{
		Authority:   req.Authority,
		Namespace:   req.Namespace,
		Workspace:   req.Workspace,
		AccessToken: req.AccessToken,
		Method:      req.Method,
		Path:        req.Path,
		RemoteAddr:  req.RemoteAddr,
	})
	if err != nil || resp == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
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
	if a.client == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	cacheKey := a.e2bCacheKey(req)
	if cached, ok := a.lookupCache(cacheKey); ok {
		return cached, nil
	}

	rpcCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	resp, err := a.client.AuthenticateE2B(rpcCtx, &authv1alpha1.AuthenticateE2BRequest{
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
	if err != nil || resp == nil {
		return AuthResult{}, sshproto.ErrUnauthorized
	}

	res, err := validateAuthDecision(resp.GetAllowed(), resp.GetNamespace(), resp.GetWorkspace(), resp.GetUserId())
	if err != nil {
		return AuthResult{}, err
	}

	a.storeCache(cacheKey, res)

	return res, nil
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
	if a.cacheTTL <= 0 || key == "" {
		return AuthResult{}, false
	}

	now := a.now()
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()

	entry, ok := a.cache[key]
	if !ok {
		return AuthResult{}, false
	}

	if !now.Before(entry.expiresAt) {
		delete(a.cache, key)
		return AuthResult{}, false
	}

	return entry.result, true
}

func (a *GRPCDataPlaneAuthenticator) storeCache(key string, result AuthResult) {
	if a.cacheTTL <= 0 || key == "" {
		return
	}

	now := a.now()
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()

	if len(a.cache) >= defaultAuthCacheMaxSize {
		for k, v := range a.cache {
			if !now.Before(v.expiresAt) {
				delete(a.cache, k)
			}
		}

		if len(a.cache) >= defaultAuthCacheMaxSize {
			clear(a.cache)
		}
	}

	a.cache[key] = authCacheEntry{
		result:    result,
		expiresAt: now.Add(a.cacheTTL),
	}
}
