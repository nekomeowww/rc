//go:build !windows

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

// NOTICE: the fake dockerd is killed with Unix signals, and the Docker
// sidecar only runs in Linux Pods, so these tests do not build on Windows.

package dockerd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/rckube/module/moduletest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// fakeDockerdCommand makes the test binary act as dockerd (see
// runFakeDockerd), so the Module runs a real child process.
const fakeDockerdCommand = "fake-dockerd"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == fakeDockerdCommand {
		os.Exit(runFakeDockerd(os.Args[2:]))
	}

	os.Exit(m.Run())
}

// runFakeDockerd is a stand-in dockerd: "fake-dockerd SOCKET STARTS
// BEHAVIOR". It appends its PID to the file STARTS, then behaves:
//   - serve: listen on SOCKET and echo every connection;
//   - fail: exit 3 at once;
//   - fail-first: fail when it is the first start, serve otherwise;
//   - hang: never listen;
//   - wrap: act as docker-init, which ignores SIGTERM here, and run
//     "fake-dockerd SOCKET STARTS serve" as its child.
func runFakeDockerd(args []string) int {
	socket, starts, behavior := args[0], args[1], args[2]

	if behavior == "wrap" {
		return runFakeDockerInit(socket, starts)
	}

	previous, _ := os.ReadFile(starts)

	file, err := os.OpenFile(starts, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 2
	}

	_, _ = fmt.Fprintln(file, os.Getpid())
	_ = file.Close()

	switch {
	case behavior == "fail", behavior == "fail-first" && len(previous) == 0:
		return 3
	case behavior == "hang":
		select {}
	}

	listener, err := net.Listen("unix", socket)
	if err != nil {
		return 2
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			return 0
		}

		go func() {
			defer func() { _ = conn.Close() }()

			_, _ = io.Copy(conn, conn)
		}()
	}
}

// runFakeDockerInit stands in for docker-init whose child dockerd does not
// stop on SIGTERM: it never exits on SIGTERM itself, and its child serves on
// socket with the same stdout and stderr.
func runFakeDockerInit(socket, starts string) int {
	signal.Ignore(syscall.SIGTERM)

	//nolint:gosec // the test binary runs itself.
	child := exec.Command(os.Args[0], fakeDockerdCommand, socket, starts, "serve")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr

	err := child.Run()
	if err != nil {
		return 2
	}

	return 0
}

// dockerPod is a fake Docker sidecar: its sockets, the file the fake dockerd
// records its starts in, and the Pod the Probes read.
type dockerPod struct {
	t      *testing.T
	dir    string
	starts string
	pod    *moduletest.Pod
	config podmanifest.Docker
	// cgroup replaces the cgroup files under the Pod root when not nil.
	cgroup cgroupFS
	// kmsg replaces /dev/kmsg operations under the Pod root when not nil.
	kmsg kmsgFS
}

func newDockerPod(t *testing.T, mode runtimedef.DockerMode, lazy bool) *dockerPod {
	t.Helper()

	//nolint:usetesting // macOS t.TempDir() paths can exceed the 104-byte sun_path limit.
	dir, err := os.MkdirTemp("", "rcd-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	pod := moduletest.NewPod(t).CgroupV2().Capabilities(moduletest.PrivilegedCapabilities)
	config := podmanifest.Docker{Mode: mode, Lazy: lazy, Socket: filepath.Join(dir, "docker.sock")}

	if lazy {
		config.DaemonSocket = filepath.Join(dir, "dockerd.sock")
	}

	return &dockerPod{t: t, dir: dir, starts: filepath.Join(dir, "starts"), pod: pod, config: config}
}

// runner returns a Runner with the Docker Module registered as the Docker
// sidecar does, running the fake dockerd with behavior.
func (p *dockerPod) runner(behavior string, opts ...module.RunnerOption) *module.Runner {
	p.t.Helper()

	daemonSocket := p.config.Socket
	if p.config.Lazy {
		daemonSocket = p.config.DaemonSocket
	}

	table := []module.Registration{{
		Name:         ModuleName,
		Container:    podmanifest.DockerContainerName,
		AfterRunning: module.FailureReported,
		Enabled:      func(m *podmanifest.Manifest) bool { return m.Docker != nil },
		New: func(env module.Env) (module.Module, error) {
			docker, err := NewModule()(NewModuleParams{
				Config:            env.Manifest.Docker,
				Daemon:            []string{os.Args[0], fakeDockerdCommand, daemonSocket, p.starts, behavior},
				Health:            env.ReportHealth,
				Stdout:            io.Discard,
				Stderr:            io.Discard,
				ReadyTimeout:      5 * time.Second,
				StopTimeout:       time.Second,
				RestartBackoff:    10 * time.Millisecond,
				MaxRestartBackoff: 50 * time.Millisecond,
				Logger:            slog.New(slog.DiscardHandler),
			})
			if err == nil {
				if p.cgroup != nil {
					docker.cgroup = p.cgroup
				}

				if p.kmsg != nil {
					docker.kmsg = p.kmsg
				}
			}

			return docker, err
		},
	}}

	manifest := &podmanifest.Manifest{APIVersion: podmanifest.APIVersion, Docker: &p.config}
	runner, err := module.NewRunner(podmanifest.DockerContainerName, manifest, table, append([]module.RunnerOption{
		module.WithProbeHost(p.pod.Host()),
		module.WithLogger(slog.New(slog.DiscardHandler)),
	}, opts...)...)
	require.NoError(p.t, err)

	return runner
}

// runResult is the result of a Runner run that start began. done closes
// when Run returns, after err is set, so any number of readers can wait
// for it.
type runResult struct {
	done chan struct{}
	err  error
}

// ended reports whether Run returned, and its error.
func (r *runResult) ended() (bool, error) {
	select {
	case <-r.done:
		return true, r.err
	default:
		return false, nil
	}
}

// start runs runner until the test ends.
//
// ROOT CAUSE:
//
// start returned a channel that received the one Run result, and its
// cleanup received from it again. A spec that read the result to report an
// unexpected end of the run, then failed, left the cleanup waiting for a
// second result forever, so the failure became a package timeout.
//
// The result is now a closed channel and a stored error, which the cleanup
// and the spec can both read.
func start(t *testing.T, runner *module.Runner) *runResult {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	result := &runResult{done: make(chan struct{})}

	go func() {
		defer close(result.done)

		result.err = runner.Run(ctx)
	}()

	t.Cleanup(func() {
		cancel()
		<-result.done
	})

	return result
}

func (p *dockerPod) pids() []int {
	data, _ := os.ReadFile(p.starts)

	return lo.FilterMap(strings.Fields(string(data)), func(field string, _ int) (int, bool) {
		pid, err := strconv.Atoi(field)

		return pid, err == nil
	})
}

func dockerStatus(runner *module.Runner) podmanifest.ModuleStatus {
	return runner.Report().Modules[0]
}

// echo writes a line to socket and returns what comes back.
func echo(t *testing.T, socket string) string {
	t.Helper()

	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	require.NoError(t, err)

	defer func() { _ = conn.Close() }()

	require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))

	_, err = fmt.Fprintln(conn, "ping")
	require.NoError(t, err)

	line, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)

	return strings.TrimSpace(line)
}

const settle = 10 * time.Second

func TestModule(t *testing.T) {
	t.Parallel()

	t.Run("starts dockerd at once without lazy mode", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		runner := p.runner("serve")
		start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		assert.Len(t, p.pids(), 1)
		assert.Equal(t, "ping", echo(t, p.config.Socket))
	})

	t.Run("starts dockerd on the first connection in lazy mode", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModeUnsafePrivileged, true)
		runner := p.runner("serve")
		start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		assert.Empty(t, p.pids(), "dockerd started before a client connected")

		assert.Equal(t, "ping", echo(t, p.config.Socket))
		assert.Len(t, p.pids(), 1)
		assert.Equal(t, "ping", echo(t, p.config.Socket), "a second client reuses the running dockerd")
		assert.Len(t, p.pids(), 1)
	})

	// ROOT CAUSE:
	//
	// Lazy mode starts `docker-init -- dockerd` without dockerd-entrypoint.sh,
	// so nothing ran the cgroup v2 nesting step of the dind script. In a Kata
	// Containers guest the root of the container's cgroup namespace kept
	// its processes and lacked the io and memory controllers, and `docker
	// run --memory` failed.
	//
	// The Module now nests the cgroup before the first dockerd start, in
	// every mode, from its own process tree: processes that `kubectl exec`
	// starts live in another cgroup namespace there and cannot do it.
	for _, lazy := range []bool{true, false} {
		t.Run(fmt.Sprintf("nests the cgroup before the first dockerd start with lazy %t", lazy), func(t *testing.T) {
			t.Parallel()

			p := newDockerPod(t, runtimedef.DockerModePrivileged, lazy)
			cgroup := newFakeCgroupFS("cpuset cpu io memory pids", "cpuset cpu pids", "1")

			var startsAtNesting atomic.Int64

			startsAtNesting.Store(-1)

			cgroup.onWrite = func() { startsAtNesting.CompareAndSwap(-1, int64(len(p.pids()))) }
			p.cgroup = cgroup

			runner := p.runner("serve")
			start(t, runner)

			require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
			assert.Equal(t, "ping", echo(t, p.config.Socket))
			assert.Equal(t, int64(0), startsAtNesting.Load(), "dockerd started before the cgroup was nested")
			assert.Equal(t, enables(controllerIO, controllerMemory), cgroup.written(subtree))
		})
	}

	// ROOT CAUSE:
	//
	// Eager mode ran dockerd through dockerd-entrypoint.sh, whose dind
	// script retries the cgroup v2 nesting step forever while a controller
	// cannot be enabled, so dockerd never started. Eager mode now starts
	// dockerd directly, and the Module's own nesting step must give up on
	// such a controller and start dockerd anyway.
	t.Run("starts dockerd without lazy mode when a controller never enables", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		cgroup := newFakeCgroupFS("cpu io memory", "cpu", "1")

		// Far more refusals than the Module retries: the controller never
		// enables.
		for range 100 * maxNestAttempts {
			cgroup.failNext(subtree, "+"+controllerMemory, syscall.EBUSY)
		}

		p.cgroup = cgroup

		runner := p.runner("serve")
		start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		assert.Equal(t, "ping", echo(t, p.config.Socket))
		assert.Len(t, p.pids(), 1)
		assert.Equal(t, maxNestAttempts, lo.Count(cgroup.written(subtree), "+"+controllerMemory), "the Module retried the controller without bound")
		assert.Contains(t, cgroup.written(subtree), "+"+controllerIO, "one refused controller blocked the others")
	})

	t.Run("restarts a crashed dockerd and keeps the run going", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		runner := p.runner("serve")
		run := start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		require.NoError(t, syscall.Kill(p.pids()[0], syscall.SIGKILL))

		require.Eventually(t, func() bool { return len(p.pids()) == 2 && runner.Ready() }, settle, 10*time.Millisecond)
		assert.Equal(t, podmanifest.ModuleRunning, dockerStatus(runner).State)
		assert.Equal(t, "ping", echo(t, p.config.Socket))

		if ended, err := run.ended(); ended {
			t.Fatalf("a dockerd crash ended the run: %v", err)
		}
	})

	t.Run("marks the Module Failed while dockerd is down", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, true)
		runner := p.runner("fail")
		run := start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)

		// The first client starts dockerd, which keeps failing.
		go func() {
			conn, err := net.Dial("unix", p.config.Socket)
			if err == nil {
				_ = conn.Close()
			}
		}()

		require.Eventually(t, func() bool { return len(p.pids()) >= 3 }, settle, 10*time.Millisecond)

		status := dockerStatus(runner)
		assert.Equal(t, podmanifest.ModuleFailed, status.State)
		assert.Equal(t, podmanifest.ReasonExited, status.Reason)
		assert.Contains(t, status.Message, "dockerd did not start")
		assert.Contains(t, status.Message, "restarting in")

		if ended, err := run.ended(); ended {
			t.Fatalf("a dockerd failure after Running ended the run: %v", err)
		}
	})

	t.Run("serves the waiting client once a restarted dockerd is up", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, true)
		runner := p.runner("fail-first")
		start(t, runner)

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		assert.Equal(t, "ping", echo(t, p.config.Socket))
		assert.Len(t, p.pids(), 2)
		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
	})

	t.Run("ends the run when the first dockerd start fails without lazy mode", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		runner := p.runner("fail")

		err := runner.Run(t.Context())

		var required *module.RequiredModuleError
		require.ErrorAs(t, err, &required)
		assert.Equal(t, podmanifest.ReasonStartFailed, required.Reason)
		assert.Contains(t, required.Message, "exited before it listened")
		assert.Len(t, p.pids(), 1, "a failed first start is not retried inside the Module")
	})

	t.Run("stops dockerd when the container stops", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		runner := p.runner("serve")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- runner.Run(ctx) }()

		require.Eventually(t, runner.Ready, settle, 10*time.Millisecond)
		cancel()
		require.NoError(t, <-done)

		require.Error(t, syscall.Kill(p.pids()[0], 0), "dockerd still runs")
		assert.NoFileExists(t, p.config.Socket)
	})
}

func TestModuleRunDaemon(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The manager renders `docker-init -- dockerd`, so the Module's child is
	// docker-init. stopDaemon sent SIGKILL after the stop timeout to
	// docker-init only, which cannot pass SIGKILL on, so a dockerd that
	// did not stop on SIGTERM kept running while the Module started another
	// dockerd on the same data root and socket.
	//
	// The Module now runs the command line in its own process group and
	// kills the whole group.
	t.Run("kills the children of the command line after the stop timeout", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)

		// Every process of the command line inherits the write end, so the
		// read end reports EOF only once all of them exited.
		output, outputWriter, err := os.Pipe()
		require.NoError(t, err)

		t.Cleanup(func() { _ = output.Close() })

		m, err := NewModule()(NewModuleParams{
			Config:       &p.config,
			Daemon:       []string{os.Args[0], fakeDockerdCommand, p.config.Socket, p.starts, "wrap"},
			Stdout:       outputWriter,
			Stderr:       outputWriter,
			ReadyTimeout: guard,
			StopTimeout:  10 * time.Millisecond,
		})
		require.NoError(t, err)

		t.Cleanup(func() {
			for _, pid := range p.pids() {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		})

		ctx, cancel := context.WithCancel(t.Context())
		returned := make(chan struct{})

		go func() {
			defer close(returned)

			_, _ = m.runDaemon(ctx)
		}()

		<-m.upChannel()
		cancel()
		<-returned
		require.NoError(t, outputWriter.Close())

		read := make(chan error, 1)

		go func() {
			_, err := io.Copy(io.Discard, output)
			read <- err
		}()

		select {
		case err := <-read:
			require.NoError(t, err)
		case <-time.After(guard):
			t.Fatalf("dockerd %v still runs after its docker-init was killed", p.pids())
		}
	})
}

func TestModuleProbe(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mode   runtimedef.DockerMode
		mutate func(p *dockerPod)
		want   string
	}{
		{
			name: "needs a user namespace for unprivileged Docker",
			mode: runtimedef.DockerModeUnprivileged,
			mutate: func(p *dockerPod) {
				p.pod.Kernel.UserNamespaceErr = fmt.Errorf("%w: operation not permitted", module.ErrDenied)
			},
			want: "capabilities.docker.unprivileged: cannot create a user namespace",
		},
		{
			name:   "needs cgroup v2 for unprivileged Docker",
			mode:   runtimedef.DockerModeUnprivileged,
			mutate: func(p *dockerPod) { p.pod.Kernel.Magic = 0x01021994 },
			want:   "capabilities.docker.unprivileged: /sys/fs/cgroup is not cgroup v2",
		},
		{
			name:   "needs CAP_SYS_ADMIN for privileged Docker",
			mode:   runtimedef.DockerModePrivileged,
			mutate: func(p *dockerPod) { p.pod.Capabilities(moduletest.DefaultCapabilities) },
			want:   "capabilities.docker.privileged: CapEff 00000000a80425fb lacks CAP_SYS_ADMIN",
		},
		{
			name:   "needs CAP_SYS_ADMIN for unsafe privileged Docker",
			mode:   runtimedef.DockerModeUnsafePrivileged,
			mutate: func(p *dockerPod) { p.pod.Capabilities(moduletest.DefaultCapabilities) },
			want:   "capabilities.docker.unsafePrivileged: CapEff 00000000a80425fb lacks CAP_SYS_ADMIN",
		},
		{
			name:   "needs cgroup v2 for privileged Docker",
			mode:   runtimedef.DockerModePrivileged,
			mutate: func(p *dockerPod) { p.pod.Kernel.Magic = 0x01021994 },
			want:   "capabilities.docker.privileged: /sys/fs/cgroup is not cgroup v2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := newDockerPod(t, tc.mode, false)
			tc.mutate(p)

			path := filepath.Join(t.TempDir(), "termination-log")
			require.NoError(t, os.WriteFile(path, nil, 0o600))

			runner := p.runner("serve", module.WithTerminationMessagePath(path))
			err := runner.Run(t.Context())

			var required *module.RequiredModuleError
			require.ErrorAs(t, err, &required)
			assert.Equal(t, podmanifest.ModuleUnavailable, required.State)
			assert.Equal(t, podmanifest.ReasonCapabilityMissing, required.Reason)
			assert.True(t, strings.HasPrefix(required.Message, tc.want), "message %q", required.Message)
			assert.Empty(t, p.pids(), "dockerd started although its Probe failed")

			data, err := os.ReadFile(path)
			require.NoError(t, err)

			report, err := podmanifest.DecodeTerminationMessage(string(data))
			require.NoError(t, err)
			assert.Equal(t, string(ModuleName), report.Cause)
		})
	}

	t.Run("confirms unprivileged Docker", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModeUnprivileged, false)
		p.pod.Capabilities(moduletest.DefaultCapabilities)

		m, err := NewModule()(NewModuleParams{Config: &p.config, Daemon: []string{"dockerd"}})
		require.NoError(t, err)

		_, err = m.Probe(t.Context(), p.pod.Host())
		require.NoError(t, err)
	})

	t.Run("reports a Probe that could not run", func(t *testing.T) {
		t.Parallel()

		p := newDockerPod(t, runtimedef.DockerModePrivileged, false)
		require.NoError(t, os.Remove(filepath.Join(p.pod.Root, "proc", "self", "status")))

		m, err := NewModule()(NewModuleParams{Config: &p.config, Daemon: []string{"dockerd"}})
		require.NoError(t, err)

		_, err = m.Probe(t.Context(), p.pod.Host())

		var missingErr *module.CapabilityMissingError

		require.Error(t, err)
		assert.NotErrorAs(t, err, &missingErr)
	})
}
