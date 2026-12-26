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
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	authv1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/auth/v1alpha1"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/pkg/netx"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/ratelimit"
	"github.com/nekomeowww/rc/pkg/sshproto"
	"github.com/nekomeowww/rc/pkg/syncx"
	ctrl "sigs.k8s.io/controller-runtime"
)

const (
	defaultSSHMaxConnections      = 256
	defaultSSHMaxChannelsPerConn  = 32
	defaultSSHHandshakeTimeout    = 15 * time.Second
	defaultSSHUpstreamDialTimeout = 10 * time.Second
	defaultSSHRejectGraceTimeout  = 3 * time.Second
	defaultSSHMaxAuthTries        = 6
	minSSHPasswordTokenLength     = 32
	sshPermNamespaceKey           = "rc-namespace"
	sshPermWorkspaceKey           = "rc-workspace"
	sshPermAuthMethodKey          = "rc-auth-method"
	sshPermUserIDKey              = "rc-user-id"
)

var dns1123LabelRegexp = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// SSHConfig configures the Data Plane Gateway SSH proxy.
type SSHConfig struct {
	HostKey             ssh.Signer
	Authenticator       SSHAuthenticator
	DefaultAuthority    string
	MaxConnections      int
	MaxChannelsPerConn  int
	HandshakeTimeout    time.Duration
	UpstreamDialTimeout time.Duration
	// WaitReadyTimeout, when positive, waits (with singleflight coalescing) for
	// an authenticated waking Workspace Pod to become Ready before rejecting.
	WaitReadyTimeout time.Duration
	// AllowPasswordAuth opts into SSH password authentication (using the
	// Workspace access token or external gRPC plugin). By default, SSH is
	// public-key only.
	AllowPasswordAuth bool
	// IPRateLimitRPS and IPRateLimitBurst bound incoming SSH handshakes per
	// client IP. Zero disables per-IP rate limiting.
	IPRateLimitRPS   float64
	IPRateLimitBurst int
	// BandwidthLimitBytesPerSec smoothly shapes SSH channel traffic per
	// connection without dropping it. Zero disables shaping.
	BandwidthLimitBytesPerSec int64
	// Metrics records OpenTelemetry SSH Data Plane Gateway metrics when non-nil.
	Metrics *metrics.GatewayMetrics
}

// SSHServer terminates external SSH connections, authenticates callers against
// Workspace authorized keys/access tokens or an external gRPC SSHAuthenticator
// plugin, and multiplexes SSH channels over TLS 1.3 mTLS directly to the
// Workspace Pod's in-Pod SSH listener.
type SSHServer struct {
	resolver            Resolver
	spiffeSource        providerspiffe.X509Source
	authenticator       SSHAuthenticator
	defaultAuthority    string
	hostKey             ssh.Signer
	maxConnections      int
	maxChannelsPerConn  int
	handshakeTimeout    time.Duration
	upstreamDialTimeout time.Duration
	waitReadyTimeout    time.Duration
	waiter              syncx.Poller[Target]
	allowPasswordAuth   bool
	ipLimiter           *ipRateLimiter
	bandwidthLimitBPS   int64
	metrics             *metrics.GatewayMetrics
}

// NewSSHServer constructs an SSH Data Plane Gateway proxy.
func NewSSHServer(resolver Resolver, spiffeSource providerspiffe.X509Source, cfg SSHConfig) (*SSHServer, error) {
	if resolver == nil {
		return nil, errors.New("resolver is required")
	}

	hostKey := cfg.HostKey
	if hostKey == nil {
		var err error

		hostKey, err = sshproto.GenerateEd25519Signer()
		if err != nil {
			return nil, err
		}
	}

	maxConns := cfg.MaxConnections
	if maxConns <= 0 {
		maxConns = defaultSSHMaxConnections
	}

	maxChans := cfg.MaxChannelsPerConn
	if maxChans <= 0 {
		maxChans = defaultSSHMaxChannelsPerConn
	}

	handshakeTimeout := cfg.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = defaultSSHHandshakeTimeout
	}

	upstreamDialTimeout := cfg.UpstreamDialTimeout
	if upstreamDialTimeout <= 0 {
		upstreamDialTimeout = defaultSSHUpstreamDialTimeout
	}

	return &SSHServer{
		resolver:            resolver,
		spiffeSource:        spiffeSource,
		authenticator:       cfg.Authenticator,
		defaultAuthority:    strings.TrimSpace(cfg.DefaultAuthority),
		hostKey:             hostKey,
		maxConnections:      maxConns,
		maxChannelsPerConn:  maxChans,
		handshakeTimeout:    handshakeTimeout,
		upstreamDialTimeout: upstreamDialTimeout,
		waitReadyTimeout:    cfg.WaitReadyTimeout,
		allowPasswordAuth:   cfg.AllowPasswordAuth,
		ipLimiter:           newIPRateLimiter(cfg.IPRateLimitRPS, cfg.IPRateLimitBurst),
		bandwidthLimitBPS:   cfg.BandwidthLimitBytesPerSec,
		metrics:             cfg.Metrics,
	}, nil
}

// ParseSSHUsername parses a Gateway SSH username into a Kubernetes namespace
// and Workspace name. Supported formats:
//   - "<workspace>.<namespace>"
//   - "<user>@<workspace>.<namespace>"
//
// Both workspace and namespace are strictly validated as DNS-1123 labels.
func ParseSSHUsername(raw string) (string, string, error) {
	if raw == "" || len(raw) > 256 {
		return "", "", errors.New("invalid ssh username")
	}

	target := raw
	if _, after, ok := strings.CutLast(raw, "@"); ok {
		target = after
	}

	parts := strings.Split(target, ".")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid ssh target %q: expected <workspace>.<namespace>", target)
	}

	workspace, namespace := parts[0], parts[1]
	if !dns1123LabelRegexp.MatchString(workspace) || !dns1123LabelRegexp.MatchString(namespace) {
		return "", "", fmt.Errorf("invalid ssh target %q: workspace and namespace must be DNS-1123 labels", target)
	}

	return namespace, workspace, nil
}

// Serve binds addr and serves SSH proxy connections until ctx is cancelled.
func (s *SSHServer) Serve(ctx context.Context, addr string) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on ssh gateway %s: %w", addr, err)
	}

	return s.ServeListener(ctx, ln)
}

// ServeListener serves SSH proxy connections on ln until ctx is cancelled.
func (s *SSHServer) ServeListener(ctx context.Context, ln net.Listener) error {
	sem := syncx.NewSemaphore(s.maxConnections)

	serveCtx, serveCancel := context.WithCancel(ctx)
	defer serveCancel()

	go func() {
		<-serveCtx.Done()

		_ = ln.Close()
	}()

	var wg sync.WaitGroup
	defer wg.Wait()

	logAcceptError := func(err error, retryIn time.Duration) {
		ctrl.Log.WithName("data-plane-gateway").Error(err, "Could not accept an SSH connection", "retryIn", retryIn)
	}

	for {
		// Accept retries a failed Accept itself; an error means ctx ended
		// or ln closed.
		rawConn, err := netx.Accept(ctx, ln, logAcceptError)
		if err != nil {
			return nil
		}

		if !sem.TryAcquire() {
			s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeCapacityExceeded, metrics.AuthMethodNone)

			_ = rawConn.Close()

			continue
		}

		wg.Add(1)

		go func(c net.Conn) {
			defer wg.Done()
			defer sem.Release()

			s.HandleAuthenticatedTransportConn(ctx, c, s.defaultAuthority)
		}(rawConn)
	}
}

type authResolveCache struct {
	mu      sync.Mutex
	key     string
	target  Target
	err     error
	fetched bool
}

// HandleAuthenticatedTransportConn handles a connection whose outer TLS layer
// (if any) has already been terminated and whose SNI authority has already been
// extracted (for example by UnifiedTLSServer).
func (s *SSHServer) HandleAuthenticatedTransportConn(ctx context.Context, conn net.Conn, authority string) {
	if authority == "" {
		authority = s.defaultAuthority
	}

	s.handleConnWithAuthority(ctx, conn, authority)
}

func (s *SSHServer) resolveForAuth(ctx context.Context, cache *authResolveCache, ns, name string) (Target, error) {
	k := ns + "/" + name

	cache.mu.Lock()
	if cache.fetched && cache.key == k {
		t, err := cache.target, cache.err
		cache.mu.Unlock()

		return t, err
	}
	cache.mu.Unlock()

	authCtx, cancel := context.WithTimeout(ctx, s.handshakeTimeout)
	defer cancel()

	t, err := s.resolver.Resolve(authCtx, ns, name)

	cache.mu.Lock()
	cache.key = k
	cache.target = t
	cache.err = err
	cache.fetched = true
	cache.mu.Unlock()

	return t, err
}

func (s *SSHServer) serverConfig(ctx context.Context, cache *authResolveCache, authority string) *ssh.ServerConfig {
	cfg := &ssh.ServerConfig{
		MaxAuthTries:      defaultSSHMaxAuthTries,
		ServerVersion:     "SSH-2.0-rc-gateway",
		PublicKeyCallback: s.publicKeyCallback(ctx, cache, authority),
	}
	if s.allowPasswordAuth {
		cfg.PasswordCallback = s.passwordCallback(ctx, cache, authority)
	}

	cfg.AddHostKey(s.hostKey)

	return cfg
}

func (s *SSHServer) publicKeyCallback(ctx context.Context, cache *authResolveCache, authority string) func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
	return func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if s.authenticator != nil {
			res, err := s.authenticator.AuthenticateSSH(ctx, SSHAuthRequest{
				Username:   conn.User(),
				Authority:  authority,
				RemoteAddr: conn.RemoteAddr().String(),
				Method:     authv1alpha1.SSHAuthMethod_SSH_AUTH_METHOD_PUBLIC_KEY,
				PublicKey:  key,
			})
			if err != nil {
				return nil, sshproto.ErrUnauthorized
			}

			return &ssh.Permissions{
				Extensions: map[string]string{
					sshPermNamespaceKey:  res.Namespace,
					sshPermWorkspaceKey:  res.Workspace,
					sshPermAuthMethodKey: "publickey",
					sshPermUserIDKey:     res.UserID,
				},
			}, nil
		}

		ns, name, err := ParseSSHUsername(conn.User())
		if err != nil {
			return nil, sshproto.ErrUnauthorized
		}

		target, err := s.resolveForAuth(ctx, cache, ns, name)
		if err != nil || !target.SSHEnabled || len(target.SSHAuthorizedKeys) == 0 {
			return nil, sshproto.ErrUnauthorized
		}

		allowed := sshproto.ParseAuthorizedKeys(target.SSHAuthorizedKeys)
		if !sshproto.MatchAuthorizedKey(key, allowed) {
			return nil, sshproto.ErrUnauthorized
		}

		return &ssh.Permissions{
			Extensions: map[string]string{
				sshPermNamespaceKey:  ns,
				sshPermWorkspaceKey:  name,
				sshPermAuthMethodKey: "publickey",
			},
		}, nil
	}
}

func (s *SSHServer) passwordCallback(ctx context.Context, cache *authResolveCache, authority string) func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) {
	return func(conn ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
		if s.authenticator != nil {
			res, err := s.authenticator.AuthenticateSSH(ctx, SSHAuthRequest{
				Username:   conn.User(),
				Authority:  authority,
				RemoteAddr: conn.RemoteAddr().String(),
				Method:     authv1alpha1.SSHAuthMethod_SSH_AUTH_METHOD_PASSWORD,
				Password:   password,
			})
			if err != nil {
				return nil, sshproto.ErrUnauthorized
			}

			return &ssh.Permissions{
				Extensions: map[string]string{
					sshPermNamespaceKey:  res.Namespace,
					sshPermWorkspaceKey:  res.Workspace,
					sshPermAuthMethodKey: "password",
					sshPermUserIDKey:     res.UserID,
				},
			}, nil
		}

		ns, name, err := ParseSSHUsername(conn.User())
		if err != nil {
			return nil, sshproto.ErrUnauthorized
		}

		target, err := s.resolveForAuth(ctx, cache, ns, name)
		if err != nil || !target.SSHEnabled || len(target.AccessToken) < minSSHPasswordTokenLength {
			return nil, sshproto.ErrUnauthorized
		}

		if subtle.ConstantTimeCompare(password, []byte(target.AccessToken)) != 1 {
			return nil, sshproto.ErrUnauthorized
		}

		return &ssh.Permissions{
			Extensions: map[string]string{
				sshPermNamespaceKey:  ns,
				sshPermWorkspaceKey:  name,
				sshPermAuthMethodKey: "password",
			},
		}, nil
	}
}

func (s *SSHServer) handleConnWithAuthority(ctx context.Context, rawConn net.Conn, authority string) {
	defer func() { _ = rawConn.Close() }()

	s.metrics.AddActiveConnection(ctx, metrics.ProtocolSSH, 1)
	defer s.metrics.AddActiveConnection(ctx, metrics.ProtocolSSH, -1)

	if s.ipLimiter != nil && rawConn.RemoteAddr() != nil && !s.ipLimiter.Allow(rawConn.RemoteAddr().String()) {
		s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeRateLimited, metrics.AuthMethodNone)
		s.metrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorRateLimited)

		return
	}

	err := rawConn.SetDeadline(time.Now().Add(s.handshakeTimeout))
	if err != nil {
		return
	}

	handshakeStart := time.Now()
	cache := &authResolveCache{}

	serverConn, chans, reqs, err := ssh.NewServerConn(rawConn, s.serverConfig(ctx, cache, authority))
	s.metrics.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseHandshake, time.Since(handshakeStart))

	if err != nil {
		s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeAuthFailed, metrics.AuthMethodNone)
		s.metrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorAuthFailed)

		return
	}

	defer func() { _ = serverConn.Close() }()

	_ = rawConn.SetDeadline(time.Time{})

	if serverConn.Permissions == nil {
		s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeAuthFailed, metrics.AuthMethodUnknown)
		s.metrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorAuthFailed)

		return
	}

	authMethod := serverConn.Permissions.Extensions[sshPermAuthMethodKey]
	if authMethod == "" {
		authMethod = metrics.AuthMethodUnknown
	}

	ns := serverConn.Permissions.Extensions[sshPermNamespaceKey]

	name := serverConn.Permissions.Extensions[sshPermWorkspaceKey]

	if ns == "" || name == "" {
		s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeInvalidTarget, authMethod)
		return
	}

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	go func() {
		<-connCtx.Done()

		_ = serverConn.Close()
	}()

	upstreamStart := time.Now()

	target, err := s.resolveForAuth(connCtx, cache, ns, name)
	if err == nil && target.SSHEnabled && (!target.Ready || target.SSHAddress == "") && s.waitReadyTimeout > 0 {
		waited, waitErr := s.waiter.PollUntil(
			connCtx,
			ns+"/"+name,
			defaultWakePollInterval,
			s.waitReadyTimeout,
			func(pollCtx context.Context) (Target, error) {
				return s.resolver.Resolve(pollCtx, ns, name)
			},
			func(t Target) bool {
				return t.SSHEnabled && t.Ready && t.SSHAddress != ""
			},
			func(pollErr error) bool {
				return errors.Is(pollErr, ErrNotFound)
			},
		)
		if waitErr == nil {
			target = waited
		}
	}

	if err != nil || !target.SSHEnabled || !target.Ready || target.SSHAddress == "" {
		s.metrics.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseUpstreamConnect, time.Since(upstreamStart))
		s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeNotReady, authMethod)
		s.metrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorNotReady)
		ctrl.Log.WithName("data-plane-gateway").Info("Workspace SSH target is not ready", "namespace", ns, "workspace", name, "protocol", metrics.ProtocolSSH, "state", target.State, "reason", metrics.DatadErrorNotReady)
		rejectAndClose(rawConn, serverConn, chans, reqs, "workspace is not ready for ssh")

		return
	}

	upstreamClient, err := s.dialUpstream(connCtx, target)
	s.metrics.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseUpstreamConnect, time.Since(upstreamStart))

	if err != nil {
		s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeUpstreamError, authMethod)
		s.metrics.RecordError(ctx, metrics.ProtocolSSH, metrics.DatadErrorUpstreamConnect)
		ctrl.Log.WithName("data-plane-gateway").Error(err, "Failed to dial upstream workspace SSH runtime", "namespace", ns, "workspace", name, "protocol", metrics.ProtocolSSH, "reason", metrics.DatadErrorUpstreamConnect)
		rejectAndClose(rawConn, serverConn, chans, reqs, "failed to connect to workspace ssh runtime")

		return
	}

	defer func() { _ = upstreamClient.Close() }()

	s.metrics.RecordConnection(ctx, metrics.ProtocolSSH, metrics.OutcomeSuccess, authMethod)

	sessionStart := time.Now()

	defer func() {
		s.metrics.RecordConnectionDuration(ctx, metrics.ProtocolSSH, metrics.PhaseSession, time.Since(sessionStart))
	}()

	// Tear down the downstream client if the upstream Pod connection dies.
	go func() {
		_ = upstreamClient.Wait()

		connCancel()
	}()

	go handleGatewayGlobalRequests(reqs)

	chanSem := syncx.NewSemaphore(s.maxChannelsPerConn)
	connBandwidthLimiter := ratelimit.NewBandwidthLimiter(s.bandwidthLimitBPS)

	var chanWG sync.WaitGroup

	for newChan := range chans {
		switch newChan.ChannelType() {
		case "session", "direct-tcpip":
			if !chanSem.TryAcquire() {
				_ = newChan.Reject(ssh.ResourceShortage, "too many concurrent channels")
				continue
			}

			chanWG.Add(1)

			go func(nc ssh.NewChannel) {
				defer chanWG.Done()
				defer chanSem.Release()

				proxyChannel(connCtx, ns, name, nc, upstreamClient, connBandwidthLimiter, s.metrics)
			}(newChan)
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, fmt.Sprintf("unsupported channel type %q", newChan.ChannelType()))
		}
	}

	// Close upstream BEFORE waiting for proxyChannel goroutines so abrupt
	// downstream disconnects immediately release upstream channels and slots.
	_ = upstreamClient.Close()

	connCancel()
	chanWG.Wait()
}
