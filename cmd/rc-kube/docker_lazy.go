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

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

const (
	defaultDockerLazyReadyTimeout    = 60 * time.Second
	defaultDockerLazyShutdownTimeout = 15 * time.Second
	defaultDockerLazyPollInterval    = 100 * time.Millisecond
)

type dockerLazyOptions struct {
	listen       string
	upstream     string
	group        int
	blockDevice  string
	mountPath    string
	readyTimeout time.Duration
}

// newDockerLazyCommand returns the `rc-kube docker-lazy` subcommand.
//
// Design:
//   - Implements user-space Unix socket activation for DinD sidecars running in
//     minimal containers (such as Alpine-based docker:27-dind) that have no
//     systemd init. Conceptually equivalent to systemd's docker.socket +
//     systemd-socket-proxyd, Podman's socket-activated API service, and
//     OrbStack's lazy Docker socket proxy:
//   - https://www.freedesktop.org/software/systemd/man/latest/systemd-socket-proxyd.html
//   - https://docs.docker.com/engine/daemon/systemd/
//   - https://docs.podman.io/en/latest/markdown/podman-system-service.1.html
//   - On container start, it binds the public socket (--listen) immediately so
//     the Pod passes its startupProbe without waiting for dockerd or formatting
//     any backing block device, keeping idle Workspaces at ~0 dockerd memory.
//   - On the first client connection, it serializes optional ext4 block-device
//     setup (--block-device -> --mount-path) and spawns dockerd on an internal
//     socket (--upstream), then transparently proxies every connection.
//   - Once started, dockerd stays alive until the sidecar receives SIGTERM
//     (Workspace suspension/shutdown) so long-running background containers
//     (such as `docker compose up -d` databases) are never killed while the
//     Workspace is active.
func newDockerLazyCommand() *cobra.Command {
	opts := dockerLazyOptions{
		group:        1000,
		mountPath:    "/var/lib/docker",
		readyTimeout: defaultDockerLazyReadyTimeout,
	}

	cmd := &cobra.Command{
		Use:   "docker-lazy [flags] -- <daemon-command> [args...]",
		Short: "Socket-activate dockerd on first client connection",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDockerLazy(cmd.Context(), opts, args)
		},
	}

	cmd.Flags().StringVar(&opts.listen, "listen", "", "Public Unix socket path to listen on")
	cmd.Flags().StringVar(&opts.upstream, "upstream", "", "Internal Unix socket path that dockerd listens on")
	cmd.Flags().IntVar(&opts.group, "group", opts.group, "Group ID owning the public Unix socket")
	cmd.Flags().StringVar(&opts.blockDevice, "block-device", "", "Optional raw block device to format (ext4) and mount before starting dockerd")
	cmd.Flags().StringVar(&opts.mountPath, "mount-path", opts.mountPath, "Mount point for --block-device")
	cmd.Flags().DurationVar(&opts.readyTimeout, "ready-timeout", opts.readyTimeout, "Maximum time to wait for dockerd to accept connections")

	_ = cmd.MarkFlagRequired("listen")
	_ = cmd.MarkFlagRequired("upstream")

	return cmd
}

type dockerLazyProxy struct {
	opts       dockerLazyOptions
	daemonArgs []string

	// prepareBlock overrides block device format/mount in unit tests.
	prepareBlock func(ctx context.Context, devicePath, mountPath string) error
	// unmountBlock overrides block device unmount in unit tests.
	unmountBlock func(mountPath string) error

	mu            sync.Mutex
	started       bool
	mounted       bool
	daemonCmd     *exec.Cmd
	daemonExit    chan error
	daemonDied    chan struct{}
	unexpectedErr error
}

func runDockerLazy(ctx context.Context, opts dockerLazyOptions, daemonArgs []string) error {
	if opts.listen == "" || opts.upstream == "" {
		return errors.New("--listen and --upstream must be set")
	}

	if opts.listen == opts.upstream {
		return errors.New("--listen and --upstream must be distinct paths")
	}

	p := &dockerLazyProxy{
		opts:         opts,
		daemonArgs:   daemonArgs,
		prepareBlock: prepareExt4BlockDevice,
		unmountBlock: unmountPath,
		daemonDied:   make(chan struct{}),
	}

	return p.serve(ctx)
}

func (p *dockerLazyProxy) serve(ctx context.Context) error {
	err := os.MkdirAll(filepath.Dir(p.opts.listen), 0o755)
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}

	_ = os.Remove(p.opts.listen)

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "unix", p.opts.listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", p.opts.listen, err)
	}

	defer func() {
		_ = listener.Close()
		_ = os.Remove(p.opts.listen)
	}()

	if p.opts.group >= 0 {
		// Best-effort chown when running as non-root in tests; root inside the
		// DinD container always succeeds so the agent user can reach the socket.
		chownErr := os.Chown(p.opts.listen, -1, p.opts.group)
		if chownErr != nil && os.Geteuid() == 0 {
			return fmt.Errorf("chown %s to group %d: %w", p.opts.listen, p.opts.group, chownErr)
		}
	}

	err = os.Chmod(p.opts.listen, 0o660)
	if err != nil {
		return fmt.Errorf("chmod %s: %w", p.opts.listen, err)
	}

	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		select {
		case <-serveCtx.Done():
		case <-p.daemonDied:
			cancel()
		}

		_ = listener.Close()
	}()

	var wg sync.WaitGroup

	for {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			break
		}

		wg.Add(1)

		go func(client net.Conn) {
			defer wg.Done()

			p.handleConnection(serveCtx, client)
		}(conn)
	}

	wg.Wait()
	p.shutdown()

	p.mu.Lock()
	daemonErr := p.unexpectedErr
	p.mu.Unlock()

	if daemonErr != nil {
		return fmt.Errorf("docker daemon exited unexpectedly: %w", daemonErr)
	}

	return nil
}

func (p *dockerLazyProxy) handleConnection(ctx context.Context, client net.Conn) {
	defer func() {
		_ = client.Close()
	}()

	err := p.ensureStarted(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "rc-kube docker-lazy: start daemon: %v\n", err)
		return
	}

	var dialer net.Dialer

	upstream, err := dialer.DialContext(ctx, "unix", p.opts.upstream)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "rc-kube docker-lazy: dial upstream %s: %v\n", p.opts.upstream, err)
		return
	}

	defer func() {
		_ = upstream.Close()
	}()

	proxyUnixPair(client, upstream)
}

func (p *dockerLazyProxy) ensureStarted(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.started {
		return nil
	}

	if p.opts.blockDevice != "" && p.opts.mountPath != "" && !p.mounted {
		err := p.prepareBlock(ctx, p.opts.blockDevice, p.opts.mountPath)
		if err != nil {
			return fmt.Errorf("prepare block device %s: %w", p.opts.blockDevice, err)
		}

		p.mounted = true
	}

	_ = os.Remove(p.opts.upstream)

	cmd := exec.CommandContext(context.Background(), p.daemonArgs[0], p.daemonArgs[1:]...) //nolint:contextcheck // daemon lifecycle is managed explicitly via SIGTERM in shutdown()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Start()
	if err != nil {
		return fmt.Errorf("start %s: %w", p.daemonArgs[0], err)
	}

	exitCh := make(chan error, 1)

	go func() {
		waitErr := cmd.Wait()
		exitCh <- waitErr

		if ctx.Err() == nil {
			p.mu.Lock()
			if waitErr == nil {
				p.unexpectedErr = errors.New("exit status 0")
			} else {
				p.unexpectedErr = waitErr
			}
			p.mu.Unlock()
			close(p.daemonDied)
		}
	}()

	readyCtx, cancel := context.WithTimeout(ctx, p.opts.readyTimeout)
	defer cancel()

	err = waitForUnixSocket(readyCtx, p.opts.upstream, exitCh)
	if err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}

		return err
	}

	p.daemonCmd = cmd
	p.daemonExit = exitCh
	p.started = true

	return nil
}

func (p *dockerLazyProxy) shutdown() {
	p.mu.Lock()
	cmd := p.daemonCmd
	exitCh := p.daemonExit
	mounted := p.mounted
	mountPath := p.opts.mountPath
	p.mu.Unlock()

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)

		select {
		case waitErr := <-exitCh:
			_ = waitErr
		case <-time.After(defaultDockerLazyShutdownTimeout):
			_ = cmd.Process.Kill()
			waitErr := <-exitCh
			_ = waitErr
		}
	}

	if mounted && mountPath != "" && p.unmountBlock != nil {
		_ = p.unmountBlock(mountPath)
	}
}

func waitForUnixSocket(ctx context.Context, socketPath string, exitCh <-chan error) error {
	var dialer net.Dialer

	ticker := time.NewTicker(defaultDockerLazyPollInterval)
	defer ticker.Stop()

	for {
		conn, err := dialer.DialContext(ctx, "unix", socketPath)
		if err == nil {
			_ = conn.Close()
			return nil
		}

		select {
		case exitErr := <-exitCh:
			if exitErr == nil {
				return errors.New("docker daemon exited before opening socket")
			}

			return fmt.Errorf("docker daemon exited before opening socket: %w", exitErr)
		case <-ctx.Done():
			return fmt.Errorf("wait for %s: %w", socketPath, ctx.Err())
		case <-ticker.C:
		}
	}
}

// proxyUnixPair copies bytes bidirectionally between the client and upstream
// Unix domain sockets. Calling CloseWrite on EOF propagates half-closed streams
// cleanly, which is required by Docker's HTTP connection hijacking (`docker
// exec -it`, `docker attach`, `docker build` streaming).
func proxyUnixPair(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)

	copyDir := func(dst, src net.Conn) {
		defer wg.Done()

		_, _ = io.Copy(dst, src)

		if uc, ok := dst.(*net.UnixConn); ok {
			_ = uc.CloseWrite()
		}
	}

	go copyDir(b, a)
	go copyDir(a, b)

	wg.Wait()
}

// prepareExt4BlockDevice formats devicePath as ext4 (if unformatted) and mounts
// it onto mountPath.
//
// Why Block volumeMode + in-guest mkfs.ext4 is required under Kata Containers:
//   - Kubernetes Filesystem PVCs are mounted on the host and shared into Kata
//     microVMs over virtiofs, where Docker's overlay2 driver fails and silently
//     falls back to vfs. Passing a Kubernetes Block PVC attaches the volume via
//     virtio-blk so the guest mounts native ext4 and runs overlay2 on disk.
//   - The stock docker:27-dind image declares `VOLUME /var/lib/docker`, so
//     containerd/Kata pre-mounts an anonymous virtiofs volume there; checking
//     specifically for an ext4 mount (isExt4MountPoint) ensures we shadow that
//     virtiofs mount with the real block device.
func prepareExt4BlockDevice(ctx context.Context, devicePath, mountPath string) error {
	if isExt4MountPoint(mountPath) {
		return nil
	}

	err := os.MkdirAll(mountPath, 0o755)
	if err != nil {
		return fmt.Errorf("mkdir %s: %w", mountPath, err)
	}

	// NOTICE: BusyBox blkid prints nothing (and exits 0) for unformatted block
	// devices, while formatted devices include TYPE="<fs>".
	// WORKAROUND: Passing -E nodiscard,lazy_itable_init=1,lazy_journal_init=1
	// skips full-device BLKDISCARD and upfront inode/journal zeroing on thin LVs,
	// cutting 20Gi ext4 format latency from ~0.5s+ down to ~50ms.
	blkidOut, _ := exec.CommandContext(ctx, "blkid", devicePath).CombinedOutput()
	if !bytes.Contains(blkidOut, []byte("TYPE=")) {
		mkfsOut, mkfsErr := exec.CommandContext(
			ctx,
			"mkfs.ext4",
			"-F",
			"-q",
			"-E",
			"nodiscard,lazy_itable_init=1,lazy_journal_init=1",
			devicePath,
		).CombinedOutput()
		if mkfsErr != nil {
			return fmt.Errorf("mkfs.ext4 %s: %w (%s)", devicePath, mkfsErr, strings.TrimSpace(string(mkfsOut)))
		}
	}

	mountOut, mountErr := exec.CommandContext(ctx, "mount", "-t", "ext4", devicePath, mountPath).CombinedOutput()
	if mountErr != nil {
		return fmt.Errorf("mount %s on %s: %w (%s)", devicePath, mountPath, mountErr, strings.TrimSpace(string(mountOut)))
	}

	return nil
}

func unmountPath(mountPath string) error {
	if !isExt4MountPoint(mountPath) {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), defaultDockerLazyShutdownTimeout)
	defer cancel()

	err := exec.CommandContext(ctx, "umount", mountPath).Run()
	if err != nil {
		return fmt.Errorf("umount %s: %w", mountPath, err)
	}

	return nil
}

// isExt4MountPoint reports whether mountPath already has an ext4 filesystem
// mounted on it. Checking the fstype (rather than any mount) avoids being
// fooled by the anonymous virtiofs VOLUME that docker:27-dind pre-mounts at
// /var/lib/docker under Kata.
func isExt4MountPoint(mountPath string) bool {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}

	clean := filepath.Clean(mountPath)

	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[4] != clean {
			continue
		}

		// In /proc/self/mountinfo, fields after the "-" separator are:
		// fstype, mount source, super options.
		for i := 6; i < len(fields)-1; i++ {
			if fields[i] == "-" {
				if fields[i+1] == "ext4" {
					return true
				}

				break
			}
		}
	}

	return false
}
