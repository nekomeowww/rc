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

package needy

import (
	"context"
	"os/exec"
	"slices"
	"strconv"

	"al.essio.dev/pkg/shellescape"
)

// The words of needy's command line that every command shares.
const (
	cliRunner  = "runner"
	cliServe   = "serve"
	cliAddress = "--address"
	cliRoles   = "--roles"
)

// PullBaseImageScript fetches the base VM image of the binary's own version.
// The daemon needs it to plan image layers even without KVM. The release
// download sometimes ends early, so it is retried. needy refuses a runtime
// directory that other users can open, and an emptyDir is world-writable, so
// the script first makes a private one inside it.
const PullBaseImageScript = `set -e
mkdir -p -m 0700 "$NEEDY_RUNTIME_DIR"
for attempt in 1 2 3 4; do
  needy image pull --driver linux-firecracker -q && break
  [ "$attempt" -lt 4 ] || exit 1
  sleep $((attempt * 10))
done
`

// BridgeDialScript relays stdio to a bridge Pod's TCP listener.
// needy's connector_from_address accepts only exec: and unix: today, and
// needy's executor-base image ships node (and python3) rather than nc.
// It retries transient ECONNREFUSED/EHOSTUNREACH errors (200ms backoff up
// to 15s) while the bridge container finishes binding its listener.
const BridgeDialScript = `const net=require("net"),host=process.argv[1],port=+process.argv[2],deadline=Date.now()+15000;process.stdout.on("error",()=>process.exit(0));(function dial(){let ok=false;const s=net.connect(port,host,()=>{ok=true;process.stdin.pipe(s);s.pipe(process.stdout);s.on("close",()=>{process.stdin.destroy();process.stdout.end()})});s.on("error",e=>{if(!ok&&(e.code==="ECONNREFUSED"||e.code==="EHOSTUNREACH")&&Date.now()<deadline){s.destroy();setTimeout(dial,200);return}process.exit(1)})})()`

// Command represents an executable and its arguments. It implements
// fmt.Stringer with POSIX shell quoting and can be converted to argv or an
// *exec.Cmd.
type Command struct {
	bin  string
	args []string
}

// NewCommand constructs a Command for bin and args.
func NewCommand(bin string, args ...string) *Command {
	return &Command{
		bin:  bin,
		args: slices.Clone(args),
	}
}

// Args returns a freshly allocated [bin, args...] slice.
func (c *Command) Args() []string {
	if c == nil || c.bin == "" {
		return nil
	}

	argv := make([]string, 0, 1+len(c.args))
	argv = append(argv, c.bin)
	argv = append(argv, c.args...)

	return argv
}

// String returns the POSIX shell-escaped command line.
func (c *Command) String() string {
	return shellescape.QuoteCommand(c.Args())
}

// ToExecCommand converts the Command into an *exec.Cmd bound to ctx.
func (c *Command) ToExecCommand(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, c.bin, c.args...)
}

// CLI builds command lines for the needy binary.
type CLI struct {
	executable string
}

// CLIOption configures a CLI builder.
type CLIOption func(*CLI)

// WithExecutable overrides the needy executable path (defaults to ImageExecutable).
func WithExecutable(bin string) CLIOption {
	return func(cli *CLI) {
		if bin != "" {
			cli.executable = bin
		}
	}
}

// NewCLI creates a needy CLI command builder.
func NewCLI(opts ...CLIOption) *CLI {
	cli := &CLI{executable: ImageExecutable}

	for _, opt := range opts {
		if opt != nil {
			opt(cli)
		}
	}

	return cli
}

type daemonServeConfig struct {
	stateDir          string
	dataDir           string
	socket            string
	controlListen     string
	gatewayListen     string
	runnersFile       string
	clientsFile       string
	gatewayBlockCIDRs []string
}

// DaemonServeOption configures `needy daemon serve`.
type DaemonServeOption func(*daemonServeConfig)

// WithDaemonStateDir sets `--state-dir`.
func WithDaemonStateDir(dir string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.stateDir = dir
	}
}

// WithDaemonDataDir sets `--data-dir`.
func WithDaemonDataDir(dir string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.dataDir = dir
	}
}

// WithDaemonSocket sets `--socket`.
func WithDaemonSocket(path string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.socket = path
	}
}

// WithDaemonListen sets `--listen` (tcp://HOST:PORT).
func WithDaemonListen(address string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.controlListen = address
	}
}

// WithDaemonGatewayListen sets `--gateway-listen` (tcp://HOST:PORT).
func WithDaemonGatewayListen(address string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.gatewayListen = address
	}
}

// WithDaemonRunnersFile sets `--runners-file`.
func WithDaemonRunnersFile(path string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.runnersFile = path
	}
}

// WithDaemonClientsFile sets `--clients-file`.
func WithDaemonClientsFile(path string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.clientsFile = path
	}
}

// WithDaemonGatewayBlockCIDRs appends ranges refused by the gateway.
func WithDaemonGatewayBlockCIDRs(cidrs ...string) DaemonServeOption {
	return func(cfg *daemonServeConfig) {
		cfg.gatewayBlockCIDRs = append(cfg.gatewayBlockCIDRs, cidrs...)
	}
}

// DaemonServe builds the command for a shared-cluster daemon. It refuses host
// file mappings, whose host would be the daemon's own Pod, and reads its
// runners and clients from files provisioned before it starts.
func (cli *CLI) DaemonServe(opts ...DaemonServeOption) *Command {
	var cfg daemonServeConfig

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	args := make([]string, 0, 12+2*len(cfg.gatewayBlockCIDRs))
	args = append(args, "daemon", cliServe)

	if cfg.stateDir != "" {
		args = append(args, "--state-dir", cfg.stateDir)
	}

	if cfg.dataDir != "" {
		args = append(args, "--data-dir", cfg.dataDir)
	}

	if cfg.socket != "" {
		args = append(args, "--socket", cfg.socket)
	}

	args = append(args,
		"--listen", cfg.controlListen,
		"--gateway-listen", cfg.gatewayListen,
		"--runners-file", cfg.runnersFile,
		"--clients-file", cfg.clientsFile,
		"--disable-host-files",
	)

	for _, cidr := range cfg.gatewayBlockCIDRs {
		args = append(args, "--gateway-block-cidr", cidr)
	}

	return NewCommand(cli.executable, args...)
}

// DaemonCheck builds the command that checks the daemon's health through its
// management socket, inside its own container. A TCP probe would come from the
// node, which a NetworkPolicy may refuse under a CNI that applies policy to
// host traffic.
func (cli *CLI) DaemonCheck() *Command {
	return NewCommand(
		cli.executable,
		"config", "context", "check", "local",
		"-q",
		"--timeout", "2s",
	)
}

type actorRunnerConfig struct {
	address                 string
	gateway                 string
	credentialFile          string
	workDir                 string
	upstream                string
	upstreamCredentialsFile string
}

// ActorRunnerOption configures an ephemeral actor runner.
type ActorRunnerOption func(*actorRunnerConfig)

// WithActorAddress sets `--address` (the daemon's tcp://HOST:PORT control address).
func WithActorAddress(address string) ActorRunnerOption {
	return func(cfg *actorRunnerConfig) {
		cfg.address = address
	}
}

// WithActorGateway sets `--gateway` (the daemon's tcp://HOST:PORT gateway).
func WithActorGateway(gateway string) ActorRunnerOption {
	return func(cfg *actorRunnerConfig) {
		cfg.gateway = gateway
	}
}

// WithActorCredentialFile sets `--credential-file`.
func WithActorCredentialFile(path string) ActorRunnerOption {
	return func(cfg *actorRunnerConfig) {
		cfg.credentialFile = path
	}
}

// WithActorWorkDir sets `--work-dir` (the VM's work directory).
func WithActorWorkDir(dir string) ActorRunnerOption {
	return func(cfg *actorRunnerConfig) {
		cfg.workDir = dir
	}
}

// WithActorUpstream sets `--gateway-upstream` (socks5h:// or socks5:// proxy).
func WithActorUpstream(upstream string) ActorRunnerOption {
	return func(cfg *actorRunnerConfig) {
		cfg.upstream = upstream
	}
}

// WithActorUpstreamCredentialsFile sets `--gateway-upstream-credentials-file`.
func WithActorUpstreamCredentialsFile(path string) ActorRunnerOption {
	return func(cfg *actorRunnerConfig) {
		cfg.upstreamCredentialsFile = path
	}
}

// ActorRunner builds the command for an ephemeral actor runner: it serves one
// actor in a Firecracker VM and exits when that actor ends.
func (cli *CLI) ActorRunner(opts ...ActorRunnerOption) *Command {
	var cfg actorRunnerConfig

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	args := []string{
		cliRunner, cliServe,
		cliAddress, cfg.address,
		"--credential-file", cfg.credentialFile,
		cliRoles, string(RoleActor),
		"--ephemeral",
		"--gateway", cfg.gateway,
		"--work-dir", cfg.workDir,
	}
	if cfg.upstream != "" {
		args = append(args, "--gateway-upstream", cfg.upstream)
		if cfg.upstreamCredentialsFile != "" {
			args = append(args, "--gateway-upstream-credentials-file", cfg.upstreamCredentialsFile)
		}
	}

	return NewCommand(cli.executable, args...)
}

type executorRunnerConfig struct {
	address        string
	name           string
	credentialEnv  string
	credentialFile string
	workDir        string
	activityHook   string
}

// ExecutorRunnerOption configures an executor runner.
type ExecutorRunnerOption func(*executorRunnerConfig)

// WithExecutorAddress sets `--address` (the daemon's tcp://HOST:PORT control address).
func WithExecutorAddress(address string) ExecutorRunnerOption {
	return func(cfg *executorRunnerConfig) {
		cfg.address = address
	}
}

// WithExecutorName sets `--name` (the runner's entry in the daemon's runners file).
func WithExecutorName(name string) ExecutorRunnerOption {
	return func(cfg *executorRunnerConfig) {
		cfg.name = name
	}
}

// WithExecutorCredentialEnv sets `--credential-env` (environment variable holding the credential).
func WithExecutorCredentialEnv(envVar string) ExecutorRunnerOption {
	return func(cfg *executorRunnerConfig) {
		cfg.credentialEnv = envVar
	}
}

// WithExecutorCredentialFile sets `--credential-file`.
func WithExecutorCredentialFile(path string) ExecutorRunnerOption {
	return func(cfg *executorRunnerConfig) {
		cfg.credentialFile = path
	}
}

// WithExecutorWorkDir sets `--work-dir`.
func WithExecutorWorkDir(dir string) ExecutorRunnerOption {
	return func(cfg *executorRunnerConfig) {
		cfg.workDir = dir
	}
}

// WithExecutorActivityHook sets `--activity-hook` (run with `sh -c` on exec traffic).
func WithExecutorActivityHook(hook string) ExecutorRunnerOption {
	return func(cfg *executorRunnerConfig) {
		cfg.activityHook = hook
	}
}

// ExecutorRunner builds the command for an executor runner.
func (cli *CLI) ExecutorRunner(opts ...ExecutorRunnerOption) *Command {
	var cfg executorRunnerConfig

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	args := []string{
		cliRunner, cliServe,
		cliAddress, cfg.address,
		"--name", cfg.name,
	}
	if cfg.credentialEnv != "" {
		args = append(args, "--credential-env", cfg.credentialEnv)
	}

	if cfg.credentialFile != "" {
		args = append(args, "--credential-file", cfg.credentialFile)
	}

	args = append(args, cliRoles, string(RoleExecutor))

	if cfg.workDir != "" {
		args = append(args, "--work-dir", cfg.workDir)
	}

	if cfg.activityHook != "" {
		args = append(args, "--activity-hook", cfg.activityHook)
	}

	return NewCommand(cli.executable, args...)
}

// BridgeDialCommand builds the node command that relays stdio to a bridge TCP
// listener at host:port.
func BridgeDialCommand(host string, port int32) *Command {
	return NewCommand("node", "-e", BridgeDialScript, host, strconv.FormatInt(int64(port), 10))
}

// BridgeDialEndpoint returns the needy `exec:` endpoint string that relays
// stdio to a bridge TCP listener at host:port.
func BridgeDialEndpoint(host string, port int32) string {
	return "exec:" + BridgeDialCommand(host, port).String()
}
