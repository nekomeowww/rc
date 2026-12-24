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

// Package dockerlazy socket-activates dockerd in a DinD sidecar: it binds the
// public Docker socket at once and starts dockerd, after preparing its
// optional ext4 Block volume, on the first client connection.
package dockerlazy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/nekomeowww/rc/pkg/blockdev"
	cdidindnvidia "github.com/nekomeowww/rc/pkg/cdi/dind/nvidia"
)

const (
	// DefaultReadyTimeout bounds the wait for dockerd to accept connections.
	DefaultReadyTimeout              = 60 * time.Second
	defaultDockerLazyShutdownTimeout = 15 * time.Second
	// DefaultPollInterval is how often Run polls for the dockerd socket.
	DefaultPollInterval = 100 * time.Millisecond
)

// Options configures the socket-activation proxy run by Run.
type Options struct {
	Listen       string
	Upstream     string
	Group        int
	BlockDevice  string
	MountPath    string
	ReadyTimeout time.Duration
}

type dockerLazyProxy struct {
	opts       Options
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

// Run binds the public socket and serves until ctx is canceled, starting
// dockerd with daemonArgs on the first client connection.
func Run(ctx context.Context, opts Options, daemonArgs []string) error {
	if opts.Listen == "" || opts.Upstream == "" {
		return errors.New("--listen and --upstream must be set")
	}

	if opts.Listen == opts.Upstream {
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
	err := os.MkdirAll(filepath.Dir(p.opts.Listen), 0o755)
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}

	_ = os.Remove(p.opts.Listen)

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "unix", p.opts.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", p.opts.Listen, err)
	}

	defer func() {
		_ = listener.Close()
		_ = os.Remove(p.opts.Listen)
	}()

	if p.opts.Group >= 0 {
		// Best-effort chown when running as non-root in tests; root inside the
		// DinD container always succeeds so the agent user can reach the socket.
		chownErr := os.Chown(p.opts.Listen, -1, p.opts.Group)
		if chownErr != nil && os.Geteuid() == 0 {
			return fmt.Errorf("chown %s to group %d: %w", p.opts.Listen, p.opts.Group, chownErr)
		}
	}

	err = os.Chmod(p.opts.Listen, 0o660)
	if err != nil {
		return fmt.Errorf("chmod %s: %w", p.opts.Listen, err)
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

	upstream, err := dialer.DialContext(ctx, "unix", p.opts.Upstream)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "rc-kube docker-lazy: dial upstream %s: %v\n", p.opts.Upstream, err)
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

	if p.opts.BlockDevice != "" && p.opts.MountPath != "" && !p.mounted {
		err := p.prepareBlock(ctx, p.opts.BlockDevice, p.opts.MountPath)
		if err != nil {
			return fmt.Errorf("prepare block device %s: %w", p.opts.BlockDevice, err)
		}

		p.mounted = true
	}

	_ = os.Remove(p.opts.Upstream)

	_, cdiErr := cdidindnvidia.EnsureSpec("/", cdidindnvidia.DefaultOutputPath, os.Environ())
	if cdiErr != nil {
		fmt.Fprintf(os.Stderr, "docker-lazy: generate GPU CDI spec: %v\n", cdiErr)
	}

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

	readyCtx, cancel := context.WithTimeout(ctx, p.opts.ReadyTimeout)
	defer cancel()

	err = waitForUnixSocket(readyCtx, p.opts.Upstream, exitCh)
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
	mountPath := p.opts.MountPath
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

	ticker := time.NewTicker(DefaultPollInterval)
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

func prepareExt4BlockDevice(ctx context.Context, devicePath, mountPath string) error {
	return blockdev.PrepareExt4(ctx, blockdev.Ext4Options{
		DevicePath: devicePath,
		MountPath:  mountPath,
		UID:        -1,
		GID:        -1,
	})
}

func unmountPath(mountPath string) error {
	return blockdev.UnmountExt4(mountPath, defaultDockerLazyShutdownTimeout)
}
