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
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDockerLazyHelperProcess(t *testing.T) {
	t.Parallel()

	socketPath := os.Getenv("RC_TEST_DOCKER_LAZY_UPSTREAM")
	if socketPath == "" {
		return
	}

	_ = os.Remove(socketPath)

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		os.Exit(2)
	}

	defer func() {
		_ = listener.Close()
		_ = os.Remove(socketPath)
	}()

	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}

		go func(c net.Conn) {
			defer func() { _ = c.Close() }()

			_, _ = io.Copy(c, c)
		}(conn)
	}
}

func TestDockerLazyProxyStartsOnFirstConnectionAndProxies(t *testing.T) {
	//nolint:usetesting // macOS t.TempDir() paths can exceed the 104-byte Unix socket sun_path limit.
	dir, err := os.MkdirTemp("", "rc-dl-*")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	listenPath := filepath.Join(dir, "docker.sock")
	upstreamPath := filepath.Join(dir, "dockerd.sock")

	var (
		prepared  atomic.Int32
		unmounted atomic.Int32
	)

	p := &dockerLazyProxy{
		opts: dockerLazyOptions{
			listen:       listenPath,
			upstream:     upstreamPath,
			group:        -1,
			blockDevice:  "/dev/fake-block",
			mountPath:    "/tmp/fake-docker",
			readyTimeout: 10 * time.Second,
		},
		daemonArgs: []string{
			os.Args[0],
			"-test.run=^TestDockerLazyHelperProcess$",
		},
		prepareBlock: func(_ context.Context, devicePath, mountPath string) error {
			assert.Equal(t, "/dev/fake-block", devicePath)
			assert.Equal(t, "/tmp/fake-docker", mountPath)
			prepared.Add(1)

			return nil
		},
		unmountBlock: func(mountPath string) error {
			assert.Equal(t, "/tmp/fake-docker", mountPath)
			unmounted.Add(1)

			return nil
		},
		daemonDied: make(chan struct{}),
	}

	t.Setenv("RC_TEST_DOCKER_LAZY_UPSTREAM", upstreamPath)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)

	go func() {
		errCh <- p.serve(ctx)
	}()

	// Wait for public socket to appear; daemon must NOT have started yet.
	require.Eventually(t, func() bool {
		_, err := os.Stat(listenPath)
		return err == nil
	}, 3*time.Second, 20*time.Millisecond, "public socket should be created immediately")

	assert.Equal(t, int32(0), prepared.Load(), "block device must not be prepared before first client connects")

	_, upstreamStatErr := os.Stat(upstreamPath)
	require.Error(t, upstreamStatErr, "upstream daemon must not be started before first client connects")

	// First connection triggers block prepare + daemon start + transparent proxy.
	for i := range 2 {
		conn, err := net.DialTimeout("unix", listenPath, 5*time.Second)
		require.NoError(t, err, "connect attempt %d", i)

		_, err = conn.Write([]byte("ping-docker"))
		require.NoError(t, err)

		uc, ok := conn.(*net.UnixConn)
		require.True(t, ok)
		require.NoError(t, uc.CloseWrite())

		reply, err := io.ReadAll(conn)
		require.NoError(t, err)
		assert.Equal(t, "ping-docker", string(reply))
		require.NoError(t, conn.Close())
	}

	assert.Equal(t, int32(1), prepared.Load(), "block device must be prepared exactly once")

	cancel()
	require.NoError(t, <-errCh)
	assert.Equal(t, int32(1), unmounted.Load(), "mounted block device must be unmounted on shutdown")
}
