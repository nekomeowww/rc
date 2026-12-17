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
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nekomeowww/bo"
	"github.com/spf13/cobra"
	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"go.opentelemetry.io/otel"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
	"github.com/nekomeowww/rc/pkg/sshproto"
	"github.com/nekomeowww/rc/pkg/telemetry"
)

// NewCommand returns the `manager data-plane-gateway` Cobra subcommand.
func NewCommand(scheme *runtime.Scheme) *cobra.Command {
	var opts runnerOptions

	zapOpts := zap.Options{Development: true}

	cmd := &cobra.Command{
		Use:           "data-plane-gateway",
		Short:         "Run the Workspace Data Plane Gateway",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			err := runGateway(opts, zapOpts, scheme)
			if err != nil {
				return fmt.Errorf("data-plane-gateway: %w", err)
			}

			return nil
		},
	}
	opts.addFlags(cmd.Flags())

	zapFlags := flag.NewFlagSet("zap", flag.ContinueOnError)
	zapOpts.BindFlags(zapFlags)
	cmd.Flags().AddGoFlagSet(zapFlags)

	return cmd
}

func runGateway(opts runnerOptions, zapOpts zap.Options, scheme *runtime.Scheme) error {
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))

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

		shutdownErr := shutdownTelemetry(shutdownCtx)
		if shutdownErr != nil {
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

	if (opts.http.tlsCertFile == "") != (opts.http.tlsKeyFile == "") {
		return errors.New("--tls-cert-file and --tls-key-file must be set together")
	}

	trustDomain, tdErr := spiffeid.TrustDomainFromString(strings.TrimSpace(opts.upstream.spiffeTrustDomain))
	if tdErr != nil {
		return fmt.Errorf("parse --spiffe-trust-domain: %w", tdErr)
	}

	spiffeSource, srcErr := newGatewaySPIFFESource(context.Background(), opts.upstream)
	if srcErr != nil {
		return srcErr
	}

	defer func() { _ = spiffeSource.Close() }()

	if credDir := strings.TrimSpace(opts.upstream.spiffeCredentialDir); credDir != "" {
		log.Info("Enabled SPIFFE/SPIRE FileX509Source for upstream mTLS", "credentialDir", credDir, "trustDomain", trustDomain.Name())
	} else {
		log.Info("Enabled SPIFFE/SPIRE X509Source for upstream mTLS", "socket", opts.upstream.spiffeSocket, "trustDomain", trustDomain.Name())
	}

	resolver := &KubernetesResolver{
		Client:      kubeClient,
		TrustDomain: trustDomain,
		ExecdPort:   int32(opts.upstream.execdPort),
		Port:        int32(opts.upstream.envdPort),
		SSHPort:     int32(opts.upstream.sshPort),
	}

	authGRPCTarget := opts.auth.grpcTarget
	if authGRPCTarget == "" {
		authGRPCTarget = opts.auth.sshGRPCTarget
	}

	authGRPCTimeout := opts.auth.grpcTimeout
	if opts.auth.sshGRPCTimeout > 0 {
		authGRPCTimeout = opts.auth.sshGRPCTimeout
	}

	authGRPCCAFile := opts.auth.grpcCAFile
	if authGRPCCAFile == "" {
		authGRPCCAFile = opts.auth.sshGRPCCAFile
	}

	var grpcAuth *GRPCDataPlaneAuthenticator

	if authGRPCTarget != "" {
		var grpcConn io.Closer

		if strings.TrimSpace(opts.auth.grpcSPIFFEID) != "" {
			authServerID, idErr := spiffeid.FromString(strings.TrimSpace(opts.auth.grpcSPIFFEID))
			if idErr != nil {
				return fmt.Errorf("parse --auth-grpc-spiffe-id: %w", idErr)
			}

			grpcAuth, grpcConn, err = DialGRPCDataPlaneAuthenticatorWithSPIFFE(
				authGRPCTarget,
				authGRPCTimeout,
				spiffeSource,
				authServerID,
				WithAuthCacheTTL(opts.auth.grpcCacheTTL),
			)
		} else {
			grpcAuth, grpcConn, err = DialGRPCDataPlaneAuthenticator(
				authGRPCTarget,
				authGRPCTimeout,
				authGRPCCAFile,
				WithAuthCacheTTL(opts.auth.grpcCacheTTL),
				WithAuthInsecure(opts.auth.grpcInsecure),
			)
		}

		if err != nil {
			return fmt.Errorf("configure gRPC data plane auth plugin: %w", err)
		}

		defer func() { _ = grpcConn.Close() }()

		log.Info("Enabled external gRPC data plane auth plugin",
			"target", authGRPCTarget,
			"timeout", authGRPCTimeout,
			"cacheTTL", opts.auth.grpcCacheTTL,
			"spiffeID", opts.auth.grpcSPIFFEID)
	}

	gwMetrics, err := metrics.NewGatewayMetrics(otel.Meter(metrics.InstrumentationName))
	if err != nil {
		return fmt.Errorf("initialize gateway metrics: %w", err)
	}

	var (
		httpAuth HTTPAuthenticator
		sshAuth  SSHAuthenticator
	)

	if grpcAuth != nil {
		httpAuth = grpcAuth
		sshAuth = grpcAuth
	}

	bandwidthLimitBPS := int64(opts.http.bandwidthLimitMBPS * 1024 * 1024)
	gw := NewServer(resolver, spiffeSource, buildHTTPServerOptions(
		opts.ssh.waitReadyTimeout,
		httpAuth,
		opts.http.corsAllowedOrigins,
		opts.http.ipRateLimitRPS,
		opts.http.ipRateLimitBurst,
		bandwidthLimitBPS,
		gwMetrics,
	)...)

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	httpServer := &http.Server{
		Addr:              opts.http.listenAddr,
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

		log.Info("Starting Data Plane Gateway", "listen", opts.http.listenAddr, "execdPort", opts.upstream.execdPort, "envdPort", opts.upstream.envdPort)

		var runErr error

		if opts.http.tlsCertFile != "" && opts.http.tlsKeyFile != "" {
			extTLS, tlsErr := zerotrust.ReloadingExternalServerTLSConfig(ctx, opts.http.tlsCertFile, opts.http.tlsKeyFile, []string{"h2", http11ALPN})
			if tlsErr != nil {
				return tlsErr
			}

			httpServer.TLSConfig = extTLS
			runErr = httpServer.ListenAndServeTLS("", "")
		} else {
			runErr = httpServer.ListenAndServe()
		}

		if errors.Is(runErr, http.ErrServerClosed) {
			return nil
		}

		if runErr != nil {
			return fmt.Errorf("listen and serve: %w", runErr)
		}

		return nil
	})

	err = registerSSHGateways(addServer, resolver, spiffeSource, gw.Handler(), sshGatewayOptions{
		listenAddr:        opts.ssh.listenAddr,
		unifiedTLSListen:  opts.ssh.unifiedTLSListen,
		tlsCertFile:       opts.ssh.tlsCertFile,
		tlsKeyFile:        opts.ssh.tlsKeyFile,
		hostKeyFile:       opts.ssh.hostKeyFile,
		defaultAuthority:  opts.ssh.defaultAuthority,
		allowPasswordAuth: opts.ssh.allowPasswordAuth,
		waitReadyTimeout:  opts.ssh.waitReadyTimeout,
		authenticator:     sshAuth,
		ipRateLimitRPS:    opts.http.ipRateLimitRPS,
		ipRateLimitBurst:  opts.http.ipRateLimitBurst,
		bandwidthLimitBPS: bandwidthLimitBPS,
		upstreamPort:      opts.upstream.sshPort,
		metrics:           gwMetrics,
	})
	if err != nil {
		return err
	}

	app.Start()

	return serveErr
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
	spiffeSource providerspiffe.X509Source,
	httpHandler http.Handler,
	opts sshGatewayOptions,
) error {
	if opts.listenAddr == "" && opts.unifiedTLSListen == "" {
		return nil
	}

	log := ctrl.Log.WithName("data-plane-gateway")

	hostKey, ephemeral, err := sshproto.LoadOrGenerateHostKey(opts.hostKeyFile)
	if err != nil {
		return fmt.Errorf("load SSH gateway host key: %w", err)
	}

	if ephemeral {
		log.Info("Generated ephemeral Ed25519 SSH host key; pass --ssh-host-key-file for a persistent host key")
	}

	sshGW, err := NewSSHServer(resolver, spiffeSource, SSHConfig{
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
			return errors.New("--unified-tls-listen requires --ssh-tls-cert-file and --ssh-tls-key-file")
		}

		unified := NewUnifiedTLSServer(httpHandler, sshGW)

		addServer(func(ctx context.Context) error {
			unifiedCfg, loadErr := zerotrust.ReloadingExternalServerTLSConfig(
				ctx,
				opts.tlsCertFile,
				opts.tlsKeyFile,
				[]string{"h2", http11ALPN, sshALPN, sshproto.ProtocolALPN},
			)
			if loadErr != nil {
				return fmt.Errorf("load unified TLS key pair: %w", loadErr)
			}

			log.Info("Starting Unified TLS Data Plane Gateway (SSH + execd + envd)", "listen", opts.unifiedTLSListen)

			return unified.Serve(ctx, opts.unifiedTLSListen, unifiedCfg)
		})
	}

	return nil
}

func newGatewaySPIFFESource(ctx context.Context, opts runnerUpstreamOptions) (providerspiffe.X509Source, error) {
	if credDir := strings.TrimSpace(opts.spiffeCredentialDir); credDir != "" {
		return providerspiffe.NewFileX509Source(ctx, credDir)
	}

	srcCtx, srcCancel := context.WithTimeout(ctx, 30*time.Second)
	defer srcCancel()

	return providerspiffe.NewX509Source(srcCtx, opts.spiffeSocket)
}
