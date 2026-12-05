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
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nekomeowww/bo"
	"go.opentelemetry.io/otel"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/nekomeowww/rc/internal/datad/pki"
	datadssh "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/ssh"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/metrics"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

// Run executes the `manager data-plane-gateway` subcommand.
func Run(args []string, scheme *runtime.Scheme) error {
	fs := flag.NewFlagSet("data-plane-gateway", flag.ExitOnError)
	var listenAddr string
	var tlsCertFile string
	var tlsKeyFile string
	var corsAllowedOrigins string
	var ipRateLimitRPS float64
	var ipRateLimitBurst int
	var bandwidthLimitMBPS float64
	var sshListenAddr string
	var unifiedTLSListenAddr string
	var sshTLSCertFile string
	var sshTLSKeyFile string
	var sshHostKeyFile string
	var sshDefaultAuthority string
	var sshAllowPasswordAuth bool
	var sshWaitReadyTimeout time.Duration
	var authGRPCTarget string
	var authGRPCTimeout time.Duration
	var authGRPCCAFile string
	var authGRPCCacheTTL time.Duration
	var sshAuthGRPCTarget string
	var sshAuthGRPCTimeout time.Duration
	var sshAuthGRPCCAFile string
	var caFile string
	var clientCertFile string
	var clientKeyFile string
	var caSecretNamespace string
	var caSecretName string
	var execdUpstreamPort int
	var upstreamPort int
	var sshUpstreamPort int

	fs.StringVar(&listenAddr, "listen", ":8080", "Address the Data Plane Gateway listens on")
	fs.StringVar(&tlsCertFile, "tls-cert-file", "", "Optional TLS certificate file for external callers")
	fs.StringVar(&tlsKeyFile, "tls-key-file", "", "Optional TLS private key file for external callers")
	fs.StringVar(&corsAllowedOrigins, "cors-allowed-origins", "", "Optional comma-separated list of CORS allowed origins for HTTP Data Plane endpoints (for example https://app.example.com or *)")
	fs.Float64Var(&ipRateLimitRPS, "ip-rate-limit-rps", 0, "Optional per-client-IP request/handshake rate limit in requests per second (0 disables)")
	fs.IntVar(&ipRateLimitBurst, "ip-rate-limit-burst", 40, "Burst size for --ip-rate-limit-rps")
	fs.Float64Var(&bandwidthLimitMBPS, "bandwidth-limit-mbps", 0, "Optional smooth per-stream/connection bandwidth shaping cap in MB/s (for example 50; 0 disables)")
	fs.StringVar(&sshListenAddr, "ssh-listen", "", "Optional TCP address for the SSH Data Plane Gateway (for example :2222)")
	fs.StringVar(&unifiedTLSListenAddr, "unified-tls-listen", "", "Optional single-port TLS address demuxing SSH (ALPN/4-byte peek) and HTTPS (execd/envd) on one port (for example :443)")
	fs.StringVar(&sshTLSCertFile, "ssh-tls-cert-file", "", "TLS certificate file for --unified-tls-listen")
	fs.StringVar(&sshTLSKeyFile, "ssh-tls-key-file", "", "TLS private key file for --unified-tls-listen")
	fs.StringVar(&sshHostKeyFile, "ssh-host-key-file", "", "Optional PEM SSH host private key file for the SSH Gateway (generates ephemeral Ed25519 key when unset)")
	fs.StringVar(&sshDefaultAuthority, "ssh-default-authority", "", "Optional default authority passed to SSH auth plugins when SNI is absent")
	fs.BoolVar(&sshAllowPasswordAuth, "ssh-allow-password-auth", false, "Allow SSH password authentication (pubkey-only by default)")
	fs.DurationVar(&sshWaitReadyTimeout, "ssh-wait-ready-timeout", 0, "Optional duration to wait for an authenticated waking Workspace Pod to become Ready (for example 30s)")
	fs.StringVar(&authGRPCTarget, "auth-grpc-target", "", "Optional gRPC endpoint implementing datad.auth.v1alpha1.DataPlaneAuthService for external SSH/execd/E2B auth and routing")
	fs.DurationVar(&authGRPCTimeout, "auth-grpc-timeout", defaultGRPCAuthTimeout, "Per-RPC timeout for the external gRPC data plane auth plugin")
	fs.StringVar(&authGRPCCAFile, "auth-grpc-ca-file", "", "Optional CA PEM file for TLS to --auth-grpc-target (insecure when unset)")
	fs.DurationVar(&authGRPCCacheTTL, "auth-grpc-cache-ttl", 5*time.Second, "Positive auth decision cache TTL for HTTP (execd/E2B) gRPC auth (0 disables caching)")
	fs.StringVar(&sshAuthGRPCTarget, "ssh-auth-grpc-target", "", "Alias for --auth-grpc-target")
	fs.DurationVar(&sshAuthGRPCTimeout, "ssh-auth-grpc-timeout", 0, "Alias for --auth-grpc-timeout")
	fs.StringVar(&sshAuthGRPCCAFile, "ssh-auth-grpc-ca-file", "", "Alias for --auth-grpc-ca-file")
	fs.StringVar(&caFile, "ca-file", "", "PEM CA certificate file for verifying Workspace runtime server certs")
	fs.StringVar(&clientCertFile, "client-cert-file", "", "PEM client certificate file for mTLS to Workspace runtimes")
	fs.StringVar(&clientKeyFile, "client-key-file", "", "PEM client private key file for mTLS to Workspace runtimes")
	fs.StringVar(&caSecretNamespace, "ca-secret-namespace", os.Getenv("POD_NAMESPACE"),
		"Namespace of the internal Data Plane CA Secret (used when --ca-file is unset)")
	fs.StringVar(&caSecretName, "ca-secret-name", "rc-data-plane-ca", "Name of the internal Data Plane CA Secret")
	fs.IntVar(&execdUpstreamPort, "execd-upstream-port", execd.DefaultPort,
		"TCP port of the primary execd listener on Workspace runtime Pods")
	fs.IntVar(&upstreamPort, "upstream-port", envd.DefaultPort, "TCP port of the envd listener on Workspace runtime Pods")
	fs.IntVar(&sshUpstreamPort, "ssh-upstream-port", datadssh.DefaultPort, "TCP port of the mTLS SSH listener on Workspace runtime Pods")

	opts := zap.Options{Development: true}
	opts.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	log := ctrl.Log.WithName("data-plane-gateway")

	shutdownTelemetry, err := telemetry.Init(context.Background(), telemetry.Config{
		ServiceName:    "rc-datad-gateway",
		ServiceVersion: version.Version,
	})
	if err != nil {
		return fmt.Errorf("initialize OpenTelemetry: %w", err)
	}
	defer func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if shutdownErr := shutdownTelemetry(shutdownCtx); shutdownErr != nil {
			log.Error(shutdownErr, "Failed to shut down OpenTelemetry")
		}
	}()

	cfg, err := ctrl.GetConfig()
	if err != nil {
		return fmt.Errorf("load Kubernetes config: %w", err)
	}
	kubeClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return fmt.Errorf("create Kubernetes client: %w", err)
	}

	certProvider := buildClientCertProvider(kubeClient, caFile, clientCertFile, clientKeyFile, caSecretNamespace, caSecretName)

	resolver := &KubernetesResolver{
		Client:    kubeClient,
		ExecdPort: int32(execdUpstreamPort),
		Port:      int32(upstreamPort),
		SSHPort:   int32(sshUpstreamPort),
	}
	if authGRPCTarget == "" {
		authGRPCTarget = sshAuthGRPCTarget
	}
	if sshAuthGRPCTimeout > 0 {
		authGRPCTimeout = sshAuthGRPCTimeout
	}
	if authGRPCCAFile == "" {
		authGRPCCAFile = sshAuthGRPCCAFile
	}

	var grpcAuth *GRPCDataPlaneAuthenticator
	if authGRPCTarget != "" {
		var grpcConn io.Closer
		grpcAuth, grpcConn, err = DialGRPCDataPlaneAuthenticator(
			authGRPCTarget,
			authGRPCTimeout,
			authGRPCCAFile,
			WithAuthCacheTTL(authGRPCCacheTTL),
		)
		if err != nil {
			return fmt.Errorf("configure gRPC data plane auth plugin: %w", err)
		}
		defer func() { _ = grpcConn.Close() }()
		log.Info("Enabled external gRPC data plane auth plugin", "target", authGRPCTarget, "timeout", authGRPCTimeout, "cacheTTL", authGRPCCacheTTL)
	}

	gwMetrics, err := metrics.NewGatewayMetrics(otel.Meter(metrics.InstrumentationName))
	if err != nil {
		return fmt.Errorf("initialize gateway metrics: %w", err)
	}

	bandwidthLimitBPS := int64(bandwidthLimitMBPS * 1024 * 1024)
	gw := NewServer(resolver, certProvider, buildHTTPServerOptions(
		sshWaitReadyTimeout,
		grpcAuth,
		corsAllowedOrigins,
		ipRateLimitRPS,
		ipRateLimitBurst,
		bandwidthLimitBPS,
		gwMetrics,
	)...)

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	httpServer := &http.Server{
		Addr:              listenAddr,
		Handler:           gw.Handler(),
		Protocols:         protocols,
		ReadHeaderTimeout: 30 * time.Second,
	}

	app := bo.New()
	var (
		serveErrMu sync.Mutex
		serveErr   error
	)
	recordErr := func(err error) error {
		if err != nil {
			serveErrMu.Lock()
			if serveErr == nil {
				serveErr = err
			}
			serveErrMu.Unlock()
		}
		return err
	}
	addServer := func(serve func(context.Context) error) {
		app.Add(func(_ context.Context, lc bo.LifeCycle) error {
			srvCtx, srvCancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			lc.Append(bo.Hook{
				OnStart: func(_ context.Context) error {
					defer close(done)
					return recordErr(serve(srvCtx))
				},
				OnStop: func(stopCtx context.Context) error {
					srvCancel()
					select {
					case <-done:
						return nil
					case <-stopCtx.Done():
						return stopCtx.Err()
					}
				},
			})
			return nil
		})
	}

	addServer(func(ctx context.Context) error {
		stop := context.AfterFunc(ctx, func() {
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			_ = httpServer.Shutdown(shutdownCtx)
		})
		defer stop()

		log.Info("Starting Data Plane Gateway", "listen", listenAddr, "execdPort", execdUpstreamPort, "envdPort", upstreamPort)
		var runErr error
		if tlsCertFile != "" && tlsKeyFile != "" {
			runErr = httpServer.ListenAndServeTLS(tlsCertFile, tlsKeyFile)
		} else {
			runErr = httpServer.ListenAndServe()
		}
		if errors.Is(runErr, http.ErrServerClosed) {
			return nil
		}
		return runErr
	})

	if err := registerSSHGateways(addServer, resolver, certProvider, gw.Handler(), sshGatewayOptions{
		listenAddr:        sshListenAddr,
		unifiedTLSListen:  unifiedTLSListenAddr,
		tlsCertFile:       sshTLSCertFile,
		tlsKeyFile:        sshTLSKeyFile,
		hostKeyFile:       sshHostKeyFile,
		defaultAuthority:  sshDefaultAuthority,
		allowPasswordAuth: sshAllowPasswordAuth,
		waitReadyTimeout:  sshWaitReadyTimeout,
		authenticator:     grpcAuth,
		ipRateLimitRPS:    ipRateLimitRPS,
		ipRateLimitBurst:  ipRateLimitBurst,
		bandwidthLimitBPS: bandwidthLimitBPS,
		upstreamPort:      sshUpstreamPort,
		metrics:           gwMetrics,
	}); err != nil {
		return err
	}

	app.Start()
	return serveErr
}

func buildClientCertProvider(
	kubeClient client.Client,
	caFile string,
	clientCertFile string,
	clientKeyFile string,
	caSecretNamespace string,
	caSecretName string,
) ClientCertProvider {
	if caFile != "" && clientCertFile != "" && clientKeyFile != "" {
		return func(_ context.Context) ([]byte, []byte, []byte, error) {
			caPEM, err := os.ReadFile(caFile)
			if err != nil {
				return nil, nil, nil, err
			}
			certPEM, err := os.ReadFile(clientCertFile)
			if err != nil {
				return nil, nil, nil, err
			}
			keyPEM, err := os.ReadFile(clientKeyFile)
			if err != nil {
				return nil, nil, nil, err
			}
			return caPEM, certPEM, keyPEM, nil
		}
	}

	var (
		certMu        sync.Mutex
		cachedBundle  pki.Bundle
		cachedExpires time.Time
	)
	return func(ctx context.Context) ([]byte, []byte, []byte, error) {
		if caSecretNamespace == "" {
			return nil, nil, nil, fmt.Errorf(
				"data plane gateway requires --ca-file/--client-cert-file/--client-key-file or --ca-secret-namespace",
			)
		}
		certMu.Lock()
		if len(cachedBundle.CertPEM) > 0 && time.Now().Before(cachedExpires) {
			b := cachedBundle
			certMu.Unlock()
			return b.CAPEM, b.CertPEM, b.KeyPEM, nil
		}
		certMu.Unlock()

		secret := &corev1.Secret{}
		key := types.NamespacedName{Namespace: caSecretNamespace, Name: caSecretName}
		if err := kubeClient.Get(ctx, key, secret); err != nil {
			return nil, nil, nil, err
		}
		const clientCertValidity = time.Hour
		bundle, err := pki.IssueClientCert(secret.Data["tls.crt"], secret.Data["tls.key"], "", clientCertValidity)
		if err != nil {
			return nil, nil, nil, err
		}
		certMu.Lock()
		cachedBundle = bundle
		cachedExpires = time.Now().Add(clientCertValidity - 5*time.Minute)
		certMu.Unlock()
		return bundle.CAPEM, bundle.CertPEM, bundle.KeyPEM, nil
	}
}

func buildHTTPServerOptions(
	waitReadyTimeout time.Duration,
	httpAuth HTTPAuthenticator,
	corsAllowedOrigins string,
	ipRateLimitRPS float64,
	ipRateLimitBurst int,
	bandwidthLimitBPS int64,
	gwMetrics *metrics.GatewayMetrics,
) []ServerOption {
	opts := []ServerOption{WithWaitReadyTimeout(waitReadyTimeout)}
	if httpAuth != nil {
		opts = append(opts, WithHTTPAuthenticator(httpAuth))
	}
	if corsAllowedOrigins != "" {
		opts = append(opts, WithCORSAllowedOrigins(strings.Split(corsAllowedOrigins, ",")))
	}
	if ipRateLimitRPS > 0 {
		opts = append(opts, WithIPRateLimit(ipRateLimitRPS, ipRateLimitBurst))
	}
	if bandwidthLimitBPS > 0 {
		opts = append(opts, WithBandwidthLimitBytesPerSec(bandwidthLimitBPS))
	}
	if gwMetrics != nil {
		opts = append(opts, WithMetrics(gwMetrics))
	}
	return opts
}

type sshGatewayOptions struct {
	listenAddr        string
	unifiedTLSListen  string
	tlsCertFile       string
	tlsKeyFile        string
	hostKeyFile       string
	defaultAuthority  string
	allowPasswordAuth bool
	waitReadyTimeout  time.Duration
	authenticator     SSHAuthenticator
	ipRateLimitRPS    float64
	ipRateLimitBurst  int
	bandwidthLimitBPS int64
	upstreamPort      int
	metrics           *metrics.GatewayMetrics
}

func registerSSHGateways(
	addServer func(func(context.Context) error),
	resolver Resolver,
	certProvider ClientCertProvider,
	httpHandler http.Handler,
	opts sshGatewayOptions,
) error {
	if opts.listenAddr == "" && opts.unifiedTLSListen == "" {
		return nil
	}
	log := ctrl.Log.WithName("data-plane-gateway")

	hostKey, ephemeral, err := datadssh.LoadOrGenerateHostKey(opts.hostKeyFile)
	if err != nil {
		return fmt.Errorf("load SSH gateway host key: %w", err)
	}
	if ephemeral {
		log.Info("Generated ephemeral Ed25519 SSH host key; pass --ssh-host-key-file for a persistent host key")
	}

	sshGW, err := NewSSHServer(resolver, certProvider, SSHConfig{
		HostKey:                   hostKey,
		Authenticator:             opts.authenticator,
		DefaultAuthority:          opts.defaultAuthority,
		WaitReadyTimeout:          opts.waitReadyTimeout,
		AllowPasswordAuth:         opts.allowPasswordAuth,
		IPRateLimitRPS:            opts.ipRateLimitRPS,
		IPRateLimitBurst:          opts.ipRateLimitBurst,
		BandwidthLimitBytesPerSec: opts.bandwidthLimitBPS,
		Metrics:                   opts.metrics,
	})
	if err != nil {
		return fmt.Errorf("create SSH gateway: %w", err)
	}

	if opts.listenAddr != "" {
		addServer(func(ctx context.Context) error {
			log.Info("Starting SSH Data Plane Gateway", "listen", opts.listenAddr, "upstreamPort", opts.upstreamPort)
			return sshGW.Serve(ctx, opts.listenAddr)
		})
	}

	if opts.unifiedTLSListen != "" {
		if opts.tlsCertFile == "" || opts.tlsKeyFile == "" {
			return fmt.Errorf("--unified-tls-listen requires --ssh-tls-cert-file and --ssh-tls-key-file")
		}
		tlsCert, loadErr := tls.LoadX509KeyPair(opts.tlsCertFile, opts.tlsKeyFile)
		if loadErr != nil {
			return fmt.Errorf("load unified TLS key pair: %w", loadErr)
		}
		unifiedCfg := &tls.Config{
			Certificates: []tls.Certificate{tlsCert},
			NextProtos:   []string{"h2", "http/1.1", sshALPN, pki.SSHProtocolALPN},
		}
		unified := NewUnifiedTLSServer(httpHandler, sshGW)
		addServer(func(ctx context.Context) error {
			log.Info("Starting Unified TLS Data Plane Gateway (SSH + execd + envd)", "listen", opts.unifiedTLSListen)
			return unified.Serve(ctx, opts.unifiedTLSListen, unifiedCfg)
		})
	}

	return nil
}
