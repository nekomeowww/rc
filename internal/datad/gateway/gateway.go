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
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	echootel "github.com/labstack/echo-otel/v5"
	"github.com/labstack/echo/v5"
	"github.com/samber/lo"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/nekomeowww/rc/internal/datad/gateway/middlewares"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/pkg/apierrors"
	"github.com/nekomeowww/rc/pkg/echox"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/syncx"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

// ErrNotFound signals that the Workspace does not exist or has no Data Plane enabled.
var ErrNotFound = errors.New("workspace data plane not found")

const (
	protocolExecd = "execd"
	protocolEnvd  = "envd"
	envdFilesPath = "/files"
)

// Target describes the resolved runtime endpoints and authentication token for a Workspace.
type Target struct {
	Namespace         string
	Name              string
	Ready             bool
	State             string
	ExecdAddress      string      // host:port of the primary OpenSandbox execd listener (44772)
	Address           string      // host:port of the E2B envd-compatible listener (49983)
	SSHAddress        string      // host:port of the in-Pod mTLS SSH listener (2222)
	SSHEnabled        bool        // true when spec.dataPlane.ssh.enabled is true
	SSHAuthorizedKeys []string    // OpenSSH authorized_keys entries allowed for this Workspace
	SPIFFEID          spiffeid.ID // expected peer SPIFFE ID (<td >/ns/<namespace>/ws/<name>)
	AccessToken       string
	Insecure          bool
}

// Resolver looks up the live routing target and current access token for a Workspace.
type Resolver interface {
	Resolve(ctx context.Context, namespace, name string) (Target, error)
}

// Server routes external Data Plane requests to Workspace runtime Pods.
type Server struct {
	resolver             Resolver
	spiffeSource         providerspiffe.X509Source
	spiffeTransport      http.RoundTripper
	spiffeHTTP1Transport http.RoundTripper
	insecureTransport    http.RoundTripper
	hostResolver         HostResolver
	httpAuth             HTTPAuthenticator
	corsAllowedOrigins   []string
	ipRateLimitRPS       float64
	ipRateLimitBurst     int
	bandwidthLimitBPS    int64
	waitReadyTimeout     time.Duration
	waiter               syncx.Poller[Target]
	metrics              *metrics.GatewayMetrics
	now                  func() time.Time
	echo                 *echo.Echo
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
		cleaned := lo.FilterMap(origins, func(origin string, _ int) (string, bool) {
			trimmed := strings.TrimSpace(origin)
			return trimmed, trimmed != ""
		})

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
		s.ipRateLimitRPS = rps
		s.ipRateLimitBurst = burst
	}
}

// WithBandwidthLimitBytesPerSec smoothly shapes proxied HTTP response streams
// to bytesPerSec without dropping connections. Zero or negative disables shaping.
func WithBandwidthLimitBytesPerSec(bytesPerSec int64) ServerOption {
	return func(s *Server) {
		s.bandwidthLimitBPS = bytesPerSec
	}
}

// WithMetrics attaches OpenTelemetry Data Plane Gateway metrics to the HTTP server.
func WithMetrics(m *metrics.GatewayMetrics) ServerOption {
	return func(s *Server) {
		s.metrics = m
	}
}

// NewServer creates a Data Plane Gateway server using Echo routing.
func NewServer(resolver Resolver, spiffeSource providerspiffe.X509Source, opts ...ServerOption) *Server {
	srv := &Server{
		resolver:     resolver,
		spiffeSource: spiffeSource,
		now:          time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(srv)
		}
	}

	srv.insecureTransport = newInsecureTransport()
	if srv.spiffeSource != nil {
		srv.spiffeTransport = newSPIFFETransport(srv.spiffeSource, nil, true)
		srv.spiffeHTTP1Transport = newSPIFFETransport(srv.spiffeSource, []string{"http/1.1"}, false)
	}

	elem := echo.New()
	elem.Use(echootel.NewMiddlewareWithConfig(echootel.Config{
		Propagators: telemetry.Propagator(),
		Skipper: func(c *echo.Context) bool {
			p := c.Request().URL.Path
			return p == "/healthz" || p == "/readyz"
		},
	}))
	elem.Use(telemetry.TraceparentResponseMiddleware())

	if len(srv.corsAllowedOrigins) > 0 {
		elem.Use(middlewares.NewCORS(srv.corsAllowedOrigins))
	}

	if srv.ipRateLimitRPS > 0 {
		elem.Use(middlewares.NewRateLimit(
			srv.ipRateLimitRPS,
			middlewares.NewRateLimitOptions().
				WithBurst(srv.ipRateLimitBurst).
				WithSkipPaths("/healthz", "/readyz"),
		))
	}

	if srv.bandwidthLimitBPS > 0 {
		elem.Use(middlewares.NewBandwidthLimit(
			srv.bandwidthLimitBPS,
			middlewares.NewBandwidthLimitOptions().
				WithSkipPaths("/healthz", "/readyz"),
		))
	}

	elem.GET("/healthz", echox.Wrap(func(_ *echo.Context) (echox.Response, error) {
		return echox.NoContentResponse{Status: http.StatusOK}, nil
	}))
	elem.GET("/readyz", echox.Wrap(func(_ *echo.Context) (echox.Response, error) {
		return echox.NoContentResponse{Status: http.StatusOK}, nil
	}))

	ws := elem.Group("/namespaces/:namespace/workspaces/:name")
	ws.Any("/execd", srv.proxyHandler(protocolExecd))
	ws.Any("/execd/*", srv.proxyHandler(protocolExecd))
	ws.Any("/envd", srv.proxyHandler(protocolEnvd))
	ws.Any("/envd/*", srv.proxyHandler(protocolEnvd))
	ws.Any("/*", srv.proxyHandler(protocolEnvd))

	if srv.hostResolver != nil || srv.httpAuth != nil {
		elem.Any("/*", srv.hostProxyHandler())
	}

	srv.echo = elem

	return srv
}

// Handler returns the root http.Handler for the gateway.
func (s *Server) Handler() http.Handler {
	return s.echo
}

func (s *Server) hostProxyHandler() echo.HandlerFunc {
	return echox.Wrap(func(c *echo.Context) (echox.Response, error) {
		r := c.Request()

		path := r.URL.Path
		if path == "" {
			path = "/"
		}

		protocol := protocolEnvd
		if execd.IsSimilarToHTTPRequest(r) {
			protocol = protocolExecd
		}

		reqType := classifyHTTPRequestType(protocol, r.Method, path)

		return s.instrumentedProxy(c, protocol, reqType, func(w http.ResponseWriter, r *http.Request) (echox.Response, error) {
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
	})
}

func (s *Server) proxyHandler(protocol string) echo.HandlerFunc {
	return echox.Wrap(func(c *echo.Context) (echox.Response, error) {
		r := c.Request()
		namespace := c.Param("namespace")
		name := c.Param("name")
		upstreamRemainder := "/" + strings.TrimPrefix(c.Param("*"), "/")
		reqType := classifyHTTPRequestType(protocol, r.Method, upstreamRemainder)

		return s.instrumentedProxy(c, protocol, reqType, func(w http.ResponseWriter, r *http.Request) (echox.Response, error) {
			if !isHealthProbe(protocol, r.Method, upstreamRemainder) && s.httpAuth != nil {
				res, err := s.authenticateHTTP(r, protocol, namespace, name, upstreamRemainder)
				if err != nil {
					return nil, apierrors.Unauthorized("invalid or missing access token")
				}

				return s.serveWorkspaceProxy(w, r, res.Namespace, res.Workspace, protocol, upstreamRemainder, true)
			}

			return s.serveWorkspaceProxy(w, r, namespace, name, protocol, upstreamRemainder, false)
		})
	})
}

func (s *Server) instrumentedProxy(
	c *echo.Context,
	protocol string,
	requestType string,
	fn func(w http.ResponseWriter, r *http.Request) (echox.Response, error),
) (echox.Response, error) {
	w, r := c.Response(), c.Request()
	if s.metrics == nil {
		return fn(w, r)
	}

	ctx := r.Context()

	s.metrics.AddActiveConnection(ctx, protocol, 1)
	defer s.metrics.AddActiveConnection(ctx, protocol, -1)

	start := time.Now()
	rec := &statusResponseWriter{
		ResponseWriter: w,
		ctx:            ctx,
		metrics:        s.metrics,
		protocol:       protocol,
	}
	resp, err := fn(rec, r)

	status := http.StatusOK

	if err != nil {
		apiErr, ok := errors.AsType[*apierrors.Error](err)
		if ok && apiErr.Status > 0 {
			status = apiErr.Status
		} else {
			status = http.StatusInternalServerError
		}
	} else if rec.wroteHeader {
		status = rec.status
	}

	s.metrics.RecordRequest(ctx, protocol, metrics.HTTPRequestStatus(status), requestType, time.Since(start))

	if errReason := metrics.HTTPDatadErrorReason(status); errReason != "" {
		s.metrics.RecordError(ctx, protocol, errReason)
	}

	return resp, err
}

type statusResponseWriter struct {
	http.ResponseWriter

	ctx         context.Context
	metrics     *metrics.GatewayMetrics
	protocol    string
	status      int
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}

	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}

	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.metrics.RecordIO(w.ctx, w.protocol, metrics.IODirectionTransmit, int64(n))
	}

	if err != nil {
		return n, fmt.Errorf("write: %w", err)
	}

	return n, nil
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func classifyHTTPRequestType(protocol, method, remainder string) string {
	if isHealthProbe(protocol, method, remainder) {
		return "health"
	}

	if protocol == protocolExecd {
		switch {
		case strings.HasPrefix(remainder, "/command"):
			return "command"
		case strings.HasPrefix(remainder, "/files"):
			return "files"
		case strings.HasPrefix(remainder, "/code"):
			return "code"
		case strings.HasPrefix(remainder, "/metrics"):
			return "metrics"
		default:
			return "proxy"
		}
	}

	switch {
	case remainder == envdFilesPath:
		return "files"
	case strings.HasPrefix(remainder, "/process."):
		return "process"
	case strings.HasPrefix(remainder, "/filesystem."):
		return "filesystem"
	default:
		return "proxy"
	}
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

	host, _, err := net.SplitHostPort(authority)
	if err == nil {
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

	if remainder == envdFilesPath {
		q := r.URL.Query()

		req.Signature = q.Get("signature")

		if rawExp := q.Get("signature_expiration"); rawExp != "" {
			parsed, err := strconv.ParseInt(rawExp, 10, 64)
			if err == nil {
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
	span := trace.SpanFromContext(r.Context())
	if span.IsRecording() {
		span.SetAttributes(
			semconv.K8SNamespaceName(namespace),
			attribute.String("rc.workspace.name", name),
			metrics.AttrNetworkProtocolName.String(protocol),
		)
	}

	target, err := s.resolver.Resolve(r.Context(), namespace, name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, apierrors.NotFound("workspace " + namespace + "/" + name + " not found or data plane is disabled")
		}

		ctrl.Log.WithName("data-plane-gateway").Error(err, "Failed to resolve workspace data plane target", "namespace", namespace, "workspace", name, "protocol", protocol, "status", http.StatusBadGateway, "reason", metrics.DatadErrorUpstreamError)
		if span.IsRecording() {
			span.RecordError(err)
			span.SetStatus(codes.Error, "resolve workspace failed")
		}

		return nil, apierrors.BadGateway("resolve workspace " + namespace + "/" + name).WithCause(err)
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

	upstreamConnectStart := time.Now()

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
		s.metrics.RecordConnectionDuration(r.Context(), protocol, metrics.PhaseUpstreamConnect, time.Since(upstreamConnectStart))

		state := target.State
		if state == "" {
			state = "NotReady"
		}

		ctrl.Log.WithName("data-plane-gateway").Info("Workspace data plane target is not ready", "namespace", namespace, "workspace", name, "protocol", protocol, "state", state, "status", http.StatusServiceUnavailable, "reason", metrics.DatadErrorNotReady)
		if span.IsRecording() {
			span.SetStatus(codes.Error, "workspace not ready: "+state)
		}

		return nil, apierrors.ServiceUnavailable(
			fmt.Sprintf("workspace %s/%s is not ready (state: %s)", namespace, name, state),
		).WithHeader("Retry-After", "5")
	}

	transport, scheme, useSPIFFEPool, err := s.transportFor(r, target)
	s.metrics.RecordConnectionDuration(r.Context(), protocol, metrics.PhaseUpstreamConnect, time.Since(upstreamConnectStart))

	if err != nil {
		ctrl.Log.WithName("data-plane-gateway").Error(err, "Failed to configure upstream transport", "namespace", namespace, "workspace", name, "protocol", protocol)
		return nil, apierrors.BadGateway("configure upstream transport").WithCause(err)
	}

	upstreamHost := upstreamAddr
	if useSPIFFEPool {
		// Key the shared http.Transport connection pool by Workspace identity +
		// Pod IP/port so recycled Pod IPs never share pooled connections across
		// different Workspaces.
		upstreamHost = fmt.Sprintf("%s.%s.%s", name, namespace, upstreamAddr)
		r = r.WithContext(withSPIFFEDialTarget(r.Context(), spiffeDialTarget{
			addr:     upstreamAddr,
			spiffeID: target.SPIFFEID,
		}))
	}

	upstreamURL := &url.URL{
		Scheme: scheme,
		Host:   upstreamHost,
	}
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstreamURL)
			pr.Out.URL.Path = upstreamRemainder
			pr.Out.URL.RawPath = ""
			pr.Out.Host = upstreamAddr
			// Never forward caller access tokens into the Workspace runtime Pod.
			pr.Out.Header.Del(envd.AccessTokenHeader)
			pr.Out.Header.Del(execd.AccessTokenHeader)

			if strings.HasPrefix(pr.Out.Header.Get("Authorization"), "Bearer ") {
				pr.Out.Header.Del("Authorization")
			}
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, proxyErr error) {
			ctrl.Log.WithName("data-plane-gateway").Error(proxyErr, "Upstream data plane proxy error", "namespace", namespace, "workspace", name, "protocol", protocol, "upstream", upstreamAddr)
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(rw, `{"code":%d,"message":%q}`+"\n", http.StatusBadGateway, fmt.Sprintf("upstream data plane error: %v", proxyErr))
		},
	}
	proxy.ServeHTTP(w, r)

	return nil, nil
}

type spiffeDialTarget struct {
	addr     string
	spiffeID spiffeid.ID
}

type spiffeDialTargetKey struct{}

func withSPIFFEDialTarget(ctx context.Context, target spiffeDialTarget) context.Context {
	return context.WithValue(ctx, spiffeDialTargetKey{}, target)
}

func newInsecureTransport() http.RoundTripper {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	base := &http.Transport{
		Protocols:           protocols,
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     60 * time.Second,
	}

	return otelhttp.NewTransport(base, otelhttp.WithPropagators(telemetry.Propagator()))
}

func newSPIFFETransport(src providerspiffe.X509Source, nextProtos []string, forceAttemptHTTP2 bool) http.RoundTripper {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	base := &http.Transport{
		ForceAttemptHTTP2:   forceAttemptHTTP2,
		MaxIdleConns:        512,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     60 * time.Second,
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dt, ok := ctx.Value(spiffeDialTargetKey{}).(spiffeDialTarget)
			if !ok || dt.addr == "" || dt.spiffeID.IsZero() {
				return nil, errors.New("missing SPIFFE dial target for " + addr)
			}

			rawConn, err := dialer.DialContext(ctx, network, dt.addr)
			if err != nil {
				return nil, fmt.Errorf("dial context: %w", err)
			}

			tlsCfg := providerspiffe.MTLSClientConfig(src, dt.spiffeID, nextProtos)

			tlsConn := tls.Client(rawConn, tlsCfg)

			// NOTICE: net/http ignores Transport.TLSHandshakeTimeout when DialTLSContext is set,
			// and detaches dial contexts via context.WithoutCancel. Apply the 10s handshake
			// deadline explicitly so stalled upstream peers cannot hang dials indefinitely.
			// Remove only if Go's http.Transport applies TLSHandshakeTimeout to DialTLSContext.
			handshakeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			err = tlsConn.HandshakeContext(handshakeCtx)
			if err != nil {
				_ = rawConn.Close()
				return nil, fmt.Errorf("handshake context: %w", err)
			}

			return tlsConn, nil
		},
	}

	if !forceAttemptHTTP2 {
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		base.Protocols = protocols
	}

	return otelhttp.NewTransport(base, otelhttp.WithPropagators(telemetry.Propagator()))
}

func (s *Server) transportFor(r *http.Request, target Target) (http.RoundTripper, string, bool, error) {
	if target.Insecure {
		return s.insecureTransport, "http", false, nil
	}

	if s.spiffeTransport == nil || s.spiffeHTTP1Transport == nil {
		return nil, "", false, errors.New("SPIFFE X509Source is not configured on gateway")
	}

	if target.SPIFFEID.IsZero() {
		return nil, "", false, fmt.Errorf("target %s/%s has no SPIFFE ID", target.Namespace, target.Name)
	}

	if isUpgradeRequest(r) {
		return s.spiffeHTTP1Transport, "https", true, nil
	}

	return s.spiffeTransport, "https", true, nil
}

func isUpgradeRequest(r *http.Request) bool {
	if r == nil || strings.TrimSpace(r.Header.Get("Upgrade")) == "" {
		return false
	}

	for _, connHeader := range r.Header.Values("Connection") {
		for token := range strings.SplitSeq(connHeader, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}

	return false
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

	if protocol == protocolEnvd && remainder == envdFilesPath {
		return s.verifySignedFileURL(r, expectedToken)
	}

	return false
}

// SignFileURL computes an E2B-compatible v1 file URL signature.
func SignFileURL(path, operation, username, token string, expiration int64) string {
	return envd.SignFileURL(path, operation, username, token, expiration)
}

func (s *Server) verifySignedFileURL(r *http.Request, token string) bool {
	query := r.URL.Query()

	sig := query.Get("signature")
	if sig == "" {
		return false
	}

	var exp int64

	if rawExp := query.Get("signature_expiration"); rawExp != "" {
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

	path := query.Get("path")
	user := query.Get("username")
	expected := envd.SignFileURL(path, op, user, token, exp)

	return subtle.ConstantTimeCompare([]byte(sig), []byte(expected)) == 1
}
