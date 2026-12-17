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
	"os"
	"time"

	"github.com/spf13/pflag"

	"github.com/nekomeowww/rc/pkg/envd"
	"github.com/nekomeowww/rc/pkg/execd"
	"github.com/nekomeowww/rc/pkg/sshproto"
)

// Supported `data-plane-gateway` feature flag groups:
//   - HTTP/RateLimit: --listen, --tls-cert-file, --tls-key-file, --cors-allowed-origins,
//     --ip-rate-limit-rps, --ip-rate-limit-burst, --bandwidth-limit-mbps
//   - SSH/UnifiedTLS: --ssh-listen, --unified-tls-listen, --ssh-tls-cert-file, --ssh-tls-key-file,
//     --ssh-host-key-file, --ssh-default-authority, --ssh-allow-password-auth, --ssh-wait-ready-timeout
//   - Auth gRPC:      --auth-grpc-target, --auth-grpc-timeout, --auth-grpc-ca-file, --auth-grpc-spiffe-id,
//     --auth-grpc-cache-ttl, --ssh-auth-grpc-*
//   - Upstream/mTLS:  --spiffe-socket, --spiffe-trust-domain, --execd-upstream-port,
//     --upstream-port, --ssh-upstream-port
type runnerOptions struct {
	http     runnerHTTPOptions
	ssh      runnerSSHOptions
	auth     runnerAuthOptions
	upstream runnerUpstreamOptions
}

type runnerHTTPOptions struct {
	listenAddr         string
	tlsCertFile        string
	tlsKeyFile         string
	corsAllowedOrigins string
	ipRateLimitRPS     float64
	ipRateLimitBurst   int
	bandwidthLimitMBPS float64
}

type runnerSSHOptions struct {
	listenAddr        string
	unifiedTLSListen  string
	tlsCertFile       string
	tlsKeyFile        string
	hostKeyFile       string
	defaultAuthority  string
	allowPasswordAuth bool
	waitReadyTimeout  time.Duration
}

type runnerAuthOptions struct {
	grpcTarget     string
	grpcTimeout    time.Duration
	grpcCAFile     string
	grpcSPIFFEID   string
	grpcInsecure   bool
	grpcCacheTTL   time.Duration
	sshGRPCTarget  string
	sshGRPCTimeout time.Duration
	sshGRPCCAFile  string
}

type runnerUpstreamOptions struct {
	spiffeSocket        string
	spiffeCredentialDir string
	spiffeTrustDomain   string
	execdPort           int
	envdPort            int
	sshPort             int
}

func (o *runnerOptions) addFlags(fs *pflag.FlagSet) {
	o.http.addFlags(fs)
	o.ssh.addFlags(fs)
	o.auth.addFlags(fs)
	o.upstream.addFlags(fs)
}

func (o *runnerHTTPOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.listenAddr, "listen", ":8080", "Address the Data Plane Gateway listens on")
	fs.StringVar(&o.tlsCertFile, "tls-cert-file", "", "Optional TLS certificate file for external callers")
	fs.StringVar(&o.tlsKeyFile, "tls-key-file", "", "Optional TLS private key file for external callers")
	fs.StringVar(&o.corsAllowedOrigins, "cors-allowed-origins", "",
		"Optional comma-separated list of CORS allowed origins for HTTP Data Plane endpoints (for example https://app.example.com or *)")
	fs.Float64Var(&o.ipRateLimitRPS, "ip-rate-limit-rps", 0,
		"Optional per-client-IP request/handshake rate limit in requests per second (0 disables)")
	fs.IntVar(&o.ipRateLimitBurst, "ip-rate-limit-burst", 40, "Burst size for --ip-rate-limit-rps")
	fs.Float64Var(&o.bandwidthLimitMBPS, "bandwidth-limit-mbps", 0,
		"Optional smooth per-stream/connection bandwidth shaping cap in MB/s (for example 50; 0 disables)")
}

func (o *runnerSSHOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.listenAddr, "ssh-listen", "",
		"Optional TCP address for the SSH Data Plane Gateway (for example :2222)")
	fs.StringVar(&o.unifiedTLSListen, "unified-tls-listen", "",
		"Optional single-port TLS address demuxing SSH (ALPN/4-byte peek) and HTTPS (execd/envd) on one port (for example :443)")
	fs.StringVar(&o.tlsCertFile, "ssh-tls-cert-file", "", "TLS certificate file for --unified-tls-listen")
	fs.StringVar(&o.tlsKeyFile, "ssh-tls-key-file", "", "TLS private key file for --unified-tls-listen")
	fs.StringVar(&o.hostKeyFile, "ssh-host-key-file", "",
		"Optional PEM SSH host private key file for the SSH Gateway (generates ephemeral Ed25519 key when unset)")
	fs.StringVar(&o.defaultAuthority, "ssh-default-authority", "",
		"Optional default authority passed to SSH auth plugins when SNI is absent")
	fs.BoolVar(&o.allowPasswordAuth, "ssh-allow-password-auth", false,
		"Allow SSH password authentication (pubkey-only by default)")
	fs.DurationVar(&o.waitReadyTimeout, "ssh-wait-ready-timeout", 0,
		"Optional duration to wait for an authenticated waking Workspace Pod to become Ready (for example 30s)")
}

func (o *runnerAuthOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.grpcTarget, "auth-grpc-target", "",
		"Optional gRPC endpoint implementing datad.auth.v1alpha1.DataPlaneAuthService for external SSH/execd/E2B auth and routing")
	fs.DurationVar(&o.grpcTimeout, "auth-grpc-timeout", defaultGRPCAuthTimeout,
		"Per-RPC timeout for the external gRPC data plane auth plugin")
	fs.StringVar(&o.grpcCAFile, "auth-grpc-ca-file", "",
		"Optional CA PEM file for TLS to --auth-grpc-target")
	fs.StringVar(&o.grpcSPIFFEID, "auth-grpc-spiffe-id", "",
		"Optional SPIFFE ID of the gRPC auth plugin server for SPIFFE mTLS (requires --spiffe-socket or --spiffe-credential-dir)")
	fs.BoolVar(&o.grpcInsecure, "auth-grpc-insecure", false,
		"Allow plaintext gRPC to --auth-grpc-target when neither --auth-grpc-ca-file nor --auth-grpc-spiffe-id is set")
	fs.DurationVar(&o.grpcCacheTTL, "auth-grpc-cache-ttl", 5*time.Second,
		"Positive auth decision cache TTL for HTTP (execd/E2B) gRPC auth (0 disables caching)")
	fs.StringVar(&o.sshGRPCTarget, "ssh-auth-grpc-target", "", "Alias for --auth-grpc-target")
	fs.DurationVar(&o.sshGRPCTimeout, "ssh-auth-grpc-timeout", 0, "Alias for --auth-grpc-timeout")
	fs.StringVar(&o.sshGRPCCAFile, "ssh-auth-grpc-ca-file", "", "Alias for --auth-grpc-ca-file")
}

func (o *runnerUpstreamOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.spiffeSocket, "spiffe-socket", os.Getenv("SPIFFE_ENDPOINT_SOCKET"),
		"SPIFFE Workload API socket URI for upstream mTLS (defaults to unix:///spiffe-workload-api/spire-agent.sock)")
	fs.StringVar(&o.spiffeCredentialDir, "spiffe-credential-dir", "",
		"Directory containing SPIFFE Filesystem Delivery credentials (credential-bundle.private-key.x509.pem and *.spiffe-trust-bundle.x509.pem); overrides --spiffe-socket when set")
	fs.StringVar(&o.spiffeTrustDomain, "spiffe-trust-domain", "",
		"SPIFFE trust domain for Workspace Pods (required, for example cluster.example.com)")
	fs.IntVar(&o.execdPort, "execd-upstream-port", execd.DefaultPort,
		"TCP port of the primary execd listener on Workspace runtime Pods")
	fs.IntVar(&o.envdPort, "upstream-port", envd.DefaultPort,
		"TCP port of the envd listener on Workspace runtime Pods")
	fs.IntVar(&o.sshPort, "ssh-upstream-port", sshproto.DefaultPort,
		"TCP port of the mTLS SSH listener on Workspace runtime Pods")
}
