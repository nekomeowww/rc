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

// Package gateway implements the Workspace Data Plane Gateway.
// It authenticates external execd and envd requests by Workspace access token
// (or signed /files URL) and forwards them over mTLS to the Workspace runtime Pod.
package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/nekomeowww/rc/internal/datad/pki"
	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/syncx"
)

// ErrNotFound signals that the Workspace does not exist or has no Data Plane enabled.
var ErrNotFound = errors.New("workspace data plane not found")

const (
	protocolExecd = "execd"
	protocolEnvd  = "envd"
)

// Target describes the resolved runtime endpoints and authentication token for a Workspace.
type Target struct {
	Namespace         string
	Name              string
	Ready             bool
	State             string
	ExecdAddress      string   // host:port of the primary OpenSandbox execd listener (44772)
	Address           string   // host:port of the E2B envd-compatible listener (49983)
	SSHAddress        string   // host:port of the in-Pod mTLS SSH listener (2222)
	SSHEnabled        bool     // true when spec.dataPlane.ssh.enabled is true
	SSHAuthorizedKeys []string // OpenSSH authorized_keys entries allowed for this Workspace
	ServerName        string   // expected mTLS ServerName (<name>.<namespace>.workspace.rc.ayaka.io)
	AccessToken       string
	Insecure          bool
}

// Resolver looks up the live routing target and current access token for a Workspace.
type Resolver interface {
	Resolve(ctx context.Context, namespace, name string) (Target, error)
}

// ClientCertProvider returns the current CA and gateway client certificate PEMs
// used to establish mTLS connections to Workspace runtimes.
type ClientCertProvider func(ctx context.Context) (caPEM, certPEM, keyPEM []byte, err error)

// Server routes external Data Plane requests to Workspace runtime Pods.
type Server struct {
	resolver           Resolver
	certProvider       ClientCertProvider
	hostResolver       HostResolver
	httpAuth           HTTPAuthenticator
	corsAllowedOrigins []string
	ipLimiter          *ipRateLimiter
	bandwidthLimitBPS  int64
	waitReadyTimeout   time.Duration
	waiter             syncx.Poller[Target]
	now                func() time.Time
	echo               *echo.Echo
}

// ServerOption configures optional behavior on the HTTP Data Plane Gateway.
type ServerOption func(*Server)

// WithHostResolver enables Host-header routing (for example
// "https://<subdomain>.example.com/...") with automatic execd/envd protocol
// detection alongside the default /namespaces/:ns/workspaces/:name routes.
func WithHostResolver(hr HostResolver) ServerOption {
	return func(s *Server) {
		s.hostResolver = hr
	}
}

// WithHTTPAuthenticator delegates execd and E2B envd authentication (and
// optional Host-header routing) to an external HTTPAuthenticator such as
// GRPCDataPlaneAuthenticator.
func WithHTTPAuthenticator(auth HTTPAuthenticator) ServerOption {
	return func(s *Server) {
		s.httpAuth = auth
	}
}

// WithCORSAllowedOrigins enables CORS middleware on the HTTP Data Plane
// Gateway for the given origins (for example "https://app.example.com" or "*").
func WithCORSAllowedOrigins(origins []string) ServerOption {
	return func(s *Server) {
		cleaned := make([]string, 0, len(origins))
		for _, origin := range origins {
			if trimmed := strings.TrimSpace(origin); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		s.corsAllowedOrigins = cleaned
	}
}

// WithWaitReadyTimeout makes the HTTP Gateway wait up to timeout (coalesced
// via singleflight) when a resolved Workspace is waking up before returning 503.
func WithWaitReadyTimeout(timeout time.Duration) ServerOption {
	return func(s *Server) {
		s.waitReadyTimeout = timeout
	}
}

// WithIPRateLimit enforces a per-client-IP request rate limit (requests/sec
// and burst) on HTTP Data Plane routes, returning 429 Too Many Requests when
// exceeded. Health probes (/healthz, /readyz) are exempt.
func WithIPRateLimit(rps float64, burst int) ServerOption {
	return func(s *Server) {
		s.ipLimiter = newIPRateLimiter(rps, burst)
	}
}

// WithBandwidthLimitBytesPerSec smoothly shapes proxied HTTP response streams
// to bytesPerSec without dropping connections. Zero or negative disables shaping.
func WithBandwidthLimitBytesPerSec(bytesPerSec int64) ServerOption {
	return func(s *Server) {
		s.bandwidthLimitBPS = bytesPerSec
	}
}

// NewServer creates a Data Plane Gateway server using Echo routing.
func NewServer(resolver Resolver, certProvider ClientCertProvider, opts ...ServerOption) *Server {
	s := &Server{
		resolver:     resolver,
		certProvider: certProvider,
		now:          time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	e := echo.New()

	if len(s.corsAllowedOrigins) > 0 {
		e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
			AllowOrigins: s.corsAllowedOrigins,
			AllowMethods: []string{
				http.MethodGet,
				http.MethodHead,
				http.MethodPost,
				http.MethodPut,
				http.MethodPatch,
				http.MethodDelete,
				http.MethodOptions,
			},
			AllowHeaders: []string{
				"Accept",
				"Authorization",
				"Content-Type",
				"Origin",
				"X-Requested-With",
				envd.AccessTokenHeader,
				execd.AccessTokenHeader,
				"Connect-Protocol-Version",
				"Connect-Timeout-Ms",
				"Connect-Content-Encoding",
				"Connect-Accept-Encoding",
				"X-Grpc-Web",
				"X-User-Agent",
			},
			ExposeHeaders: []string{
				"Content-Length",
				"Content-Type",
				"Grpc-Status",
				"Grpc-Message",
				"Connect-Error-Code",
				"Retry-After",
			},
			MaxAge: 600,
		}))
	}

	if s.ipLimiter != nil {
		e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
			return func(c *echo.Context) error {
				path := c.Request().URL.Path
				if path == "/healthz" || path == "/readyz" {
					return next(c)
				}
				if !s.ipLimiter.Allow(c.Request().RemoteAddr) {
					c.Response().Header().Set("Retry-After", "1")
					return c.JSON(http.StatusTooManyRequests, apierrors.TooManyRequests("rate limit exceeded"))
				}
				return next(c)
			}
		})
	}

	e.GET("/healthz", echox.Wrap(func(_ *echo.Context) (echox.Response, error) {
		return echox.NoContentResponse{Status: http.StatusOK}, nil
	}))
	e.GET("/readyz", echox.Wrap(func(_ *echo.Context) (echox.Response, error) {
		return echox.NoContentResponse{Status: http.StatusOK}, nil
	}))

	ws := e.Group("/namespaces/:namespace/workspaces/:name")
	ws.Any("/execd", s.proxyHandler(protocolExecd))
	ws.Any("/execd/*", s.proxyHandler(protocolExecd))
	ws.Any("/envd", s.proxyHandler(protocolEnvd))
	ws.Any("/envd/*", s.proxyHandler(protocolEnvd))
	ws.Any("/*", s.proxyHandler(protocolEnvd))

	if s.hostResolver != nil || s.httpAuth != nil {
		e.Any("/*", s.hostProxyHandler())
	}

	s.echo = e
	return s
}

func (s *Server) hostProxyHandler() echo.HandlerFunc {
	return echox.Wrap(func(c *echo.Context) (echox.Response, error) {
		w, r := c.Response(), c.Request()
		path := r.URL.Path
		if path == "" {
			path = "/"
		}
		protocol := protocolEnvd
		if execd.IsSimilarToHTTPRequest(r) {
			protocol = protocolExecd
		}
		if s.httpAuth != nil {
			res, err := s.authenticateHTTP(r, protocol, "", "", path)
			if err != nil {
				return nil, apierrors.Unauthorized("invalid or missing access token")
			}
			return s.serveWorkspaceProxy(w, r, res.Namespace, res.Workspace, protocol, path, true)
		}
		ns, name, err := s.hostResolver(r.Context(), r.Host)
		if err != nil || ns == "" || name == "" {
			return nil, apierrors.NotFound(fmt.Sprintf("workspace for host %q not found", r.Host))
		}
		return s.serveWorkspaceProxy(w, r, ns, name, protocol, path, false)
	})
}

// Handler returns the root http.Handler for the gateway.
func (s *Server) Handler() http.Handler {
	return s.echo
}

func (s *Server) proxyHandler(protocol string) echo.HandlerFunc {
	return echox.Wrap(func(c *echo.Context) (echox.Response, error) {
		w, r := c.Response(), c.Request()
		namespace := c.Param("namespace")
		name := c.Param("name")
		upstreamRemainder := "/" + strings.TrimPrefix(c.Param("*"), "/")
		if !isHealthProbe(protocol, r.Method, upstreamRemainder) && s.httpAuth != nil {
			res, err := s.authenticateHTTP(r, protocol, namespace, name, upstreamRemainder)
			if err != nil {
				return nil, apierrors.Unauthorized("invalid or missing access token")
			}
			return s.serveWorkspaceProxy(w, r, res.Namespace, res.Workspace, protocol, upstreamRemainder, true)
		}
		return s.serveWorkspaceProxy(w, r, namespace, name, protocol, upstreamRemainder, false)
	})
}

func isHealthProbe(protocol, method, remainder string) bool {
	return (protocol == protocolEnvd && method == http.MethodGet && remainder == "/health") ||
		(protocol == protocolExecd && method == http.MethodGet && remainder == "/ping")
}

func (s *Server) authenticateHTTP(r *http.Request, protocol, namespace, workspace, remainder string) (AuthResult, error) {
	authority := r.Host
	if fwd := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fwd != "" {
		first, _, _ := strings.Cut(fwd, ",")
		if trimmed := strings.TrimSpace(first); trimmed != "" {
			authority = trimmed
		}
	}
	if host, _, err := net.SplitHostPort(authority); err == nil {
		authority = host
	}
	if protocol == protocolExecd {
		token := extractExecdToken(r)
		return s.httpAuth.AuthenticateExecd(r.Context(), ExecdAuthRequest{
			Authority:   authority,
			Namespace:   namespace,
			Workspace:   workspace,
			AccessToken: token,
			Method:      r.Method,
			Path:        remainder,
			RemoteAddr:  r.RemoteAddr,
		})
	}
	req := E2BAuthRequest{
		Authority:   authority,
		Namespace:   namespace,
		Workspace:   workspace,
		AccessToken: extractE2BToken(r),
		Method:      r.Method,
		Path:        remainder,
		RemoteAddr:  r.RemoteAddr,
	}
	if remainder == "/files" {
		q := r.URL.Query()
		req.Signature = q.Get("signature")
		if rawExp := q.Get("signature_expiration"); rawExp != "" {
			if parsed, err := strconv.ParseInt(rawExp, 10, 64); err == nil {
				req.SignatureExpiration = parsed
			}
		}
		req.FilePath = q.Get("path")
		req.Username = q.Get("username")
		if r.Method == http.MethodPost {
			req.Operation = "write"
		} else {
			req.Operation = "read"
		}
	}
	return s.httpAuth.AuthenticateE2B(r.Context(), req)
}

func extractExecdToken(r *http.Request) string {
	if tok := r.Header.Get(execd.AccessTokenHeader); tok != "" {
		return tok
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return r.Header.Get(envd.AccessTokenHeader)
}

func extractE2BToken(r *http.Request) string {
	if tok := r.Header.Get(envd.AccessTokenHeader); tok != "" {
		return tok
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

func (s *Server) serveWorkspaceProxy(w http.ResponseWriter, r *http.Request, namespace, name, protocol, upstreamRemainder string, preAuthenticated bool) (echox.Response, error) {
	target, err := s.resolver.Resolve(r.Context(), namespace, name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, apierrors.NotFound(fmt.Sprintf("workspace %s/%s not found or data plane is disabled", namespace, name))
		}
		return nil, apierrors.BadGateway(fmt.Sprintf("resolve workspace %s/%s", namespace, name)).WithCause(err)
	}

	if !preAuthenticated && !isHealthProbe(protocol, r.Method, upstreamRemainder) {
		if !s.authenticate(r, protocol, upstreamRemainder, target.AccessToken) {
			return nil, apierrors.Unauthorized("invalid or missing access token")
		}
	}

	upstreamAddrFor := func(t Target) string {
		if protocol == protocolExecd {
			return t.ExecdAddress
		}
		return t.Address
	}

	if (!target.Ready || upstreamAddrFor(target) == "") && s.waitReadyTimeout > 0 {
		waited, waitErr := s.waiter.PollUntil(
			r.Context(),
			namespace+"/"+name,
			defaultWakePollInterval,
			s.waitReadyTimeout,
			func(pollCtx context.Context) (Target, error) {
				return s.resolver.Resolve(pollCtx, namespace, name)
			},
			func(t Target) bool {
				return t.Ready && upstreamAddrFor(t) != ""
			},
			func(pollErr error) bool {
				return errors.Is(pollErr, ErrNotFound)
			},
		)
		if waitErr == nil {
			target = waited
		}
	}

	upstreamAddr := upstreamAddrFor(target)
	if !target.Ready || upstreamAddr == "" {
		state := target.State
		if state == "" {
			state = "NotReady"
		}
		return nil, apierrors.ServiceUnavailable(
			fmt.Sprintf("workspace %s/%s is not ready (state: %s)", namespace, name, state),
		).WithHeader("Retry-After", "5")
	}

	transport, scheme, err := s.transportFor(r.Context(), target)
	if err != nil {
		return nil, apierrors.BadGateway("configure upstream transport").WithCause(err)
	}

	upstreamURL := &url.URL{
		Scheme: scheme,
		Host:   upstreamAddr,
	}
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstreamURL)
			pr.Out.URL.Path = upstreamRemainder
			pr.Out.URL.RawPath = ""
			pr.Out.Host = upstreamURL.Host
			// Never forward caller access tokens into the Workspace runtime Pod.
			pr.Out.Header.Del(envd.AccessTokenHeader)
			pr.Out.Header.Del(execd.AccessTokenHeader)
			if strings.HasPrefix(pr.Out.Header.Get("Authorization"), "Bearer ") {
				pr.Out.Header.Del("Authorization")
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if s.bandwidthLimitBPS > 0 && resp != nil && resp.Body != nil {
				resp.Body = newThrottledReadCloser(r.Context(), resp.Body, s.bandwidthLimitBPS)
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, proxyErr error) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(rw, `{"code":%d,"message":%q}`+"\n", http.StatusBadGateway, fmt.Sprintf("upstream data plane error: %v", proxyErr))
		},
	}
	proxy.ServeHTTP(w, r)
	return nil, nil
}

func (s *Server) transportFor(ctx context.Context, target Target) (http.RoundTripper, string, error) {
	if target.Insecure {
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		return &http.Transport{
			Protocols: protocols,
		}, "http", nil
	}
	if s.certProvider == nil {
		return nil, "", errors.New("mTLS client certificate provider is not configured")
	}
	caPEM, certPEM, keyPEM, err := s.certProvider(ctx)
	if err != nil {
		return nil, "", err
	}
	serverName := target.ServerName
	if serverName == "" {
		serverName = pki.WorkspaceServerName(target.Namespace, target.Name)
	}
	tlsCfg, err := pki.ClientTLSConfig(caPEM, certPEM, keyPEM, serverName)
	if err != nil {
		return nil, "", err
	}
	return &http.Transport{
		TLSClientConfig:   tlsCfg,
		ForceAttemptHTTP2: true,
	}, "https", nil
}

// authenticate checks caller tokens in constant time, or verifies an E2B
// signed /files URL when signature query parameters are provided.
func (s *Server) authenticate(r *http.Request, protocol, remainder, expectedToken string) bool {
	if expectedToken == "" {
		return false
	}
	if protocol == protocolExecd {
		if provided := r.Header.Get(execd.AccessTokenHeader); provided != "" {
			return subtle.ConstantTimeCompare([]byte(provided), []byte(expectedToken)) == 1
		}
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			token := strings.TrimPrefix(auth, "Bearer ")
			return subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) == 1
		}
	}
	if provided := r.Header.Get(envd.AccessTokenHeader); provided != "" {
		return subtle.ConstantTimeCompare([]byte(provided), []byte(expectedToken)) == 1
	}
	if protocol == protocolEnvd && remainder == "/files" {
		return s.verifySignedFileURL(r, expectedToken)
	}
	return false
}

// SignFileURL computes an E2B-compatible v1 file URL signature.
func SignFileURL(path, operation, username, token string, expiration int64) string {
	return envd.SignFileURL(path, operation, username, token, expiration)
}

func (s *Server) verifySignedFileURL(r *http.Request, token string) bool {
	q := r.URL.Query()
	sig := q.Get("signature")
	if sig == "" {
		return false
	}
	var exp int64
	if rawExp := q.Get("signature_expiration"); rawExp != "" {
		parsed, err := strconv.ParseInt(rawExp, 10, 64)
		if err != nil || parsed <= 0 {
			return false
		}
		if s.now().Unix() > parsed {
			return false
		}
		exp = parsed
	}
	op := "read"
	if r.Method == http.MethodPost {
		op = "write"
	}
	path := q.Get("path")
	user := q.Get("username")
	expected := envd.SignFileURL(path, op, user, token, exp)
	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}
