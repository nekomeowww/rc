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

// Package dockerd is the docker Module of the Docker sidecar: it checks that
// the Pod provides the decided Docker mode, runs dockerd, restarts it when it
// exits, and, in lazy mode, binds the public Docker socket at once and starts
// dockerd on the first client connection.
//
// Lazy mode is user-space socket activation for DinD images without systemd,
// like systemd's docker.socket with systemd-socket-proxyd, Podman's
// socket-activated API service, and OrbStack's lazy Docker socket:
//   - https://www.freedesktop.org/software/systemd/man/latest/systemd-socket-proxyd.html
//   - https://docs.docker.com/engine/daemon/systemd/
//   - https://docs.podman.io/en/latest/markdown/podman-system-service.1.html
//
// It keeps idle Workspaces at about zero dockerd memory, and the runtime
// container starts without waiting for a sidecar startup probe. Once
// started, dockerd runs until the container stops, so background containers
// such as `docker compose up -d` databases are never stopped while the
// Workspace runs.
package dockerd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
)

// ModuleName names the Docker Module.
const ModuleName module.Name = "docker"

const (
	// DefaultReadyTimeout bounds the wait for dockerd to accept connections.
	DefaultReadyTimeout = 60 * time.Second
	// DefaultContainerStopTimeout is the stop timeout dockerd gives a
	// Linux container that sets none.
	//
	// Source: https://github.com/moby/moby/blob/8d9e3502aba39127e4d12196dae16d306f76993d/container/container_unix.go#L23-L26
	DefaultContainerStopTimeout = 10 * time.Second
	// ShutdownGrace is what dockerd adds to the largest container stop
	// timeout to bound its own shutdown.
	//
	// Source: https://github.com/moby/moby/blob/8d9e3502aba39127e4d12196dae16d306f76993d/daemon/daemon.go#L1244-L1264
	ShutdownGrace = 5 * time.Second
	// DefaultStopTimeout bounds the wait for dockerd to exit after SIGTERM
	// before the Module kills its process group.
	//
	// NOTICE: dockerd bounds its own shutdown by the largest of
	// --shutdown-timeout (podmanifest.DockerShutdownTimeout, 10s) and every
	// container stop timeout plus ShutdownGrace: 15s for containers with the
	// default stop timeout. The kill comes 2s later, so dockerd stops its
	// containers and containerd before it, and the Module still fits in
	// podmanifest.DockerStopBudget. TestStopBudget in cmd/rc-kube checks
	// both.
	DefaultStopTimeout = DefaultContainerStopTimeout + ShutdownGrace + 2*time.Second
	// DefaultRestartBackoff is the first wait before dockerd restarts. It
	// doubles on every restart up to DefaultMaxRestartBackoff, and resets
	// after dockerd served for DefaultMaxRestartBackoff.
	DefaultRestartBackoff    = time.Second
	DefaultMaxRestartBackoff = 30 * time.Second

	pollInterval = 100 * time.Millisecond
)

// NewModuleParams configures the Docker Module.
type NewModuleParams struct {
	// Config is the Docker entry of the Pod Manifest.
	Config *podmanifest.Docker
	// Daemon is the dockerd command line the manager rendered after "--".
	// It must make dockerd listen on Config.DaemonSocket in lazy mode and
	// on Config.Socket otherwise.
	Daemon []string
	// Health is module.Env.ReportHealth: the Module reports dockerd down
	// and up again through it.
	Health func(err error)
	// Stdout and Stderr receive the dockerd output; nil means the rc-kube
	// output.
	Stdout io.Writer
	Stderr io.Writer

	// ReadyTimeout, StopTimeout, RestartBackoff, and MaxRestartBackoff
	// replace the defaults when not zero.
	ReadyTimeout      time.Duration
	StopTimeout       time.Duration
	RestartBackoff    time.Duration
	MaxRestartBackoff time.Duration

	// Logger receives what the cgroup nesting and /dev/kmsg preparation
	// steps did; nil means slog.Default().
	Logger *slog.Logger
}

// Module runs dockerd for the decided Docker mode.
type Module struct {
	config  podmanifest.Docker
	daemon  []string
	health  func(err error)
	stdout  io.Writer
	stderr  io.Writer
	ready   time.Duration
	stop    time.Duration
	backoff time.Duration
	maxWait time.Duration
	logger  *slog.Logger
	// cgroup holds the cgroup files; Probe sets it from the Probe Host
	// root when it is nil.
	cgroup cgroupFS
	// kmsg manages /dev/kmsg under the Pod root on Linux; Probe sets it
	// from the Probe Host root when it is nil.
	kmsg kmsgFS

	listener net.Listener
	// activate is closed by the first client connection in lazy mode.
	activate     chan struct{}
	activateOnce sync.Once
	// first receives the result of the first dockerd start without lazy
	// mode, for Ready.
	first     chan error
	firstOnce sync.Once

	mu sync.Mutex
	// up is closed while dockerd serves and replaced when it goes down.
	up chan struct{}
}

// NewModule returns the constructor of the Docker Module.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		if params.Config == nil {
			return nil, errors.New("docker Module needs the Docker entry of the Pod Manifest")
		}

		if len(params.Daemon) == 0 {
			return nil, errors.New("docker Module needs the dockerd command line after --")
		}

		health := params.Health
		if health == nil {
			health = func(error) {}
		}

		return &Module{
			config:   *params.Config,
			daemon:   params.Daemon,
			health:   health,
			stdout:   cmp.Or[io.Writer](params.Stdout, os.Stdout),
			stderr:   cmp.Or[io.Writer](params.Stderr, os.Stderr),
			ready:    cmp.Or(params.ReadyTimeout, DefaultReadyTimeout),
			stop:     cmp.Or(params.StopTimeout, DefaultStopTimeout),
			backoff:  cmp.Or(params.RestartBackoff, DefaultRestartBackoff),
			maxWait:  cmp.Or(params.MaxRestartBackoff, DefaultMaxRestartBackoff),
			logger:   cmp.Or(params.Logger, slog.Default()),
			activate: make(chan struct{}),
			first:    make(chan error, 1),
			up:       make(chan struct{}),
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Probe confirms the decided Docker mode, and that the data root is mounted
// on a block device when the Docker volume is in Block mode. It also takes
// the cgroup and /dev/kmsg filesystem roots from host, for the preparation
// steps of Serve.
func (m *Module) Probe(ctx context.Context, host *module.Host) (module.Facts, error) {
	claim, ok := module.ClaimForDockerMode(m.config.Mode)
	if !ok {
		return module.Facts{}, fmt.Errorf("docker mode %q has no capability path", m.config.Mode)
	}

	if m.cgroup == nil {
		m.cgroup = newRootFS(host.Root())
	}

	if m.kmsg == nil {
		m.kmsg = newKmsgFS(host.Root())
	}

	facts, err := module.ProbeClaims(ctx, host, module.NewProbes(), claim)
	if err != nil || !m.config.BlockVolume {
		return facts, err
	}

	// The catalogue's block Probe looks for device nodes, which this
	// container does not have: mount-docker-data holds the device.
	block, err := module.ProbeClaims(ctx, host, []module.Probe{module.NewBlockMountProbe(m.config.DataRoot)}, module.ClaimStorageBlockVolume)
	facts.Instances = append(facts.Instances, block.Instances...)

	return facts, err
}

// Start removes stale sockets and, in lazy mode, binds the public socket.
func (m *Module) Start(ctx context.Context) error {
	if !m.config.Lazy {
		_ = os.Remove(m.config.Socket)

		return nil
	}

	_ = os.Remove(m.config.DaemonSocket)

	listener, err := listenSocket(ctx, m.config.Socket, m.config.Group)
	if err != nil {
		return err
	}

	m.listener = listener

	return nil
}

// Ready returns at once in lazy mode, and after the first dockerd start
// otherwise. A first start that fails is a start failure of the Module.
func (m *Module) Ready(ctx context.Context) error {
	if m.config.Lazy {
		return nil
	}

	select {
	case err := <-m.first:
		return err
	case <-ctx.Done():
		return fmt.Errorf("wait for the first dockerd start: %w", ctx.Err())
	}
}

// Serve runs dockerd until ctx ends: at once, or on the first client
// connection in lazy mode. After dockerd served once, an exit restarts it
// with a bounded backoff and reports the Module down meanwhile (decision
// R7); only a first start without lazy mode that fails ends Serve.
func (m *Module) Serve(ctx context.Context) error {
	var connections sync.WaitGroup

	if m.listener != nil {
		stop := context.AfterFunc(ctx, func() { _ = m.listener.Close() })
		defer stop()

		connections.Go(func() { m.accept(ctx) })
	}

	defer connections.Wait()

	if m.config.Lazy {
		select {
		case <-m.activate:
		case <-ctx.Done():
			return nil
		}
	}

	return m.superviseDaemon(ctx)
}

// Stop closes the public socket and removes the sockets.
func (m *Module) Stop(context.Context) error {
	if m.listener != nil {
		_ = m.listener.Close()
		_ = os.Remove(m.config.DaemonSocket)
	}

	_ = os.Remove(m.config.Socket)

	return nil
}

// prepareCgroup runs the cgroup v2 nesting step (see nestCgroup) before the
// first dockerd start. It runs here, in the process tree of the container
// entrypoint, because processes that `kubectl exec` starts can live in
// another cgroup namespace, for example in a Kata Containers guest.
//
// A failure is only logged and dockerd starts anyway: dockerd still runs
// containers, only without the controllers that could not be enabled, which
// is how it ran before this step existed. Failing the Module would take
// Docker away for a limit most containers never set.
func (m *Module) prepareCgroup() {
	if m.cgroup == nil {
		return
	}

	nesting, err := nestCgroup(m.cgroup)
	if err != nil {
		m.logger.Warn("Could not nest the cgroup for dockerd, so container resource limits may not apply",
			"moved", nesting.Moved, "enabled", nesting.Enabled, "error", err)

		return
	}

	if len(nesting.Enabled) > 0 {
		m.logger.Info("Nested the cgroup for dockerd", "moved", nesting.Moved, "enabled", nesting.Enabled)
	}
}

func (m *Module) daemonSocket() string {
	if m.config.Lazy {
		return m.config.DaemonSocket
	}

	return m.config.Socket
}

// superviseDaemon prepares the cgroup and /dev/kmsg, then starts dockerd
// and restarts it whenever it exits.
func (m *Module) superviseDaemon(ctx context.Context) error {
	m.prepareCgroup()
	m.prepareKmsg()

	backoff := m.backoff
	served := false

	for {
		upSince, err := m.runDaemon(ctx)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // an ended ctx stops dockerd on purpose; its exit is no failure.
		}

		if !served && upSince.IsZero() && !m.config.Lazy {
			// Ready reports the failed start; the Runner then stops the
			// Module, which ends ctx.
			m.reportFirst(err)
			<-ctx.Done()

			return nil
		}

		served = served || !upSince.IsZero()
		if !upSince.IsZero() && time.Since(upSince) >= m.maxWait {
			backoff = m.backoff
		}

		verb := "exited"
		if upSince.IsZero() {
			verb = "did not start"
		}

		m.health(fmt.Errorf("dockerd %s: %w; restarting in %s", verb, err, backoff))

		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return nil
		}

		backoff = min(2*backoff, m.maxWait)
	}
}

// runDaemon runs dockerd once. It returns when dockerd exits or ctx ends,
// with the time dockerd started serving (zero when it never did) and why it
// ended. It stops dockerd when ctx ends.
func (m *Module) runDaemon(ctx context.Context) (time.Time, error) {
	_ = os.Remove(m.daemonSocket())

	// stopDaemon ends dockerd with SIGTERM and a grace period, so the command
	// context never cancels and kills it at once.
	//nolint:gosec // the manager renders the dockerd command line.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), m.daemon[0], m.daemon[1:]...)
	cmd.Stdout = m.stdout
	cmd.Stderr = m.stderr
	cmd.SysProcAttr = daemonProcAttr()

	err := cmd.Start()
	if err != nil {
		return time.Time{}, fmt.Errorf("start %s: %w", m.daemon[0], err)
	}

	exited := make(chan error, 1)

	go func() { exited <- describeExit(cmd.Wait()) }()

	gone, err := m.waitSocket(ctx, exited)
	if err != nil {
		if !gone {
			m.stopDaemon(cmd, exited)
		}

		return time.Time{}, err
	}

	upSince := time.Now()

	m.setUp(true)
	m.reportFirst(nil)

	select {
	case err = <-exited:
	case <-ctx.Done():
		m.stopDaemon(cmd, exited)

		err = fmt.Errorf("stop dockerd: %w", ctx.Err())
	}

	m.setUp(false)

	return upSince, err
}

// waitSocket waits until dockerd accepts connections on its socket. The
// boolean reports that it read the exit of dockerd from exited, so the caller
// must not wait for that exit again.
func (m *Module) waitSocket(ctx context.Context, exited <-chan error) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, m.ready)
	defer cancel()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var dialer net.Dialer

	for {
		conn, dialErr := dialer.DialContext(ctx, "unix", m.daemonSocket())
		if dialErr == nil {
			_ = conn.Close()

			return false, nil
		}

		select {
		case exitErr := <-exited:
			return true, fmt.Errorf("exited before it listened on %s: %w", m.daemonSocket(), exitErr)
		case <-ctx.Done():
			return false, fmt.Errorf("did not listen on %s in %s: %w", m.daemonSocket(), m.ready, ctx.Err())
		case <-ticker.C:
		}
	}
}

// stopDaemon sends dockerd SIGTERM and kills it after the stop timeout.
// SIGTERM goes only to the command line process, which docker-init passes on
// to dockerd, so dockerd stops its containers and containerd itself. The
// kill goes to the whole process group, since docker-init cannot pass
// SIGKILL on.
func (m *Module) stopDaemon(cmd *exec.Cmd, exited <-chan error) {
	_ = cmd.Process.Signal(syscall.SIGTERM)

	select {
	case <-exited: //nolint:errcheck // stopping: the exit status changes nothing.
	case <-time.After(m.stop):
		err := killDaemon(cmd.Process)
		if err != nil {
			m.logger.Error("Could not kill dockerd", "error", err)
		}

		<-exited //nolint:errcheck // stopping: the exit status changes nothing.
	}
}

func describeExit(err error) error {
	if err == nil {
		return errors.New("exit status 0")
	}

	return err
}

// reportFirst hands the result of the first dockerd start to Ready.
func (m *Module) reportFirst(err error) {
	m.firstOnce.Do(func() { m.first <- err })
}

// setUp records whether dockerd serves; an up report goes to the Runner.
func (m *Module) setUp(up bool) {
	m.mu.Lock()

	select {
	case <-m.up:
		if !up {
			m.up = make(chan struct{})
		}
	default:
		if up {
			close(m.up)
		}
	}

	m.mu.Unlock()

	if up {
		m.health(nil)
	}
}

func (m *Module) upChannel() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.up
}
