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

package main

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/nettest"
)

// WORKAROUND: Run TestServeDeviceAutoStart subtests serially (no t.Parallel).
// Root cause: On Linux, writing a temporary executable script with os.WriteFile
// while a sibling parallel test concurrently calls fork() can trigger ETXTBSY.
// Reference: https://github.com/golang/go/issues/22315
// Remove when: serve-device tests stop writing executable scripts to disk.
func TestServeDeviceAutoStart(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
	t.Run("auto-starts guest and links assets when --auto-start is set", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dir := t.TempDir()
		internalTokenPath := filepath.Join(dir, "internal-token")
		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))

		assetSrc := filepath.Join(dir, "mnt-applesim")
		assetDst := filepath.Join(dir, "target-applesim")

		require.NoError(t, os.MkdirAll(assetSrc, 0o755))

		fakeBin := filepath.Join(dir, "fake-x86sim.sh")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"ctl\" ] && [ \"$2\" = \"boot\" ] && [ \"$3\" != \"--stop\" ]; then\n" +
			"  trap 'exit 0' TERM INT\n" +
			"  sleep 30 &\n" +
			"  wait $!\n" +
			"fi\n" +
			"exit 0\n"
		require.NoError(t, os.WriteFile(fakeBin, []byte(script), 0o700))

		listeners := nettest.New(t)
		internalAddr := listeners.Bind(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := newServeDeviceCommandFor(&serveDeviceOptions{listen: listeners.Listen})
		cmd.SetArgs([]string{
			flagInternalListen, internalAddr,
			flagInternalTokenFile, internalTokenPath,
			flagHardwareListen, "",
			"--x86sim-bin", fakeBin,
			"--model", "iphone-17",
			"--asset-link", assetSrc + "=" + assetDst,
			"--auto-start",
		})

		errCh := make(chan error, 1)
		go func() {
			errCh <- cmd.ExecuteContext(ctx)
		}()

		lifecycleConn, err := grpc.NewClient(internalAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = lifecycleConn.Close() })

		lifecycleClient := devicev1alpha1.NewDeviceLifecycleServiceClient(lifecycleConn)
		internalCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer internal-secret")

		require.Eventually(t, func() bool {
			callCtx, callCancel := context.WithTimeout(internalCtx, 200*time.Millisecond)
			defer callCancel()

			resp, callErr := lifecycleClient.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})

			return callErr == nil && resp.GetState() == devicev1alpha1.GuestState_GUEST_STATE_RUNNING
		}, 3*time.Second, 25*time.Millisecond)

		resolved, err := os.Readlink(assetDst)
		require.NoError(t, err)
		assert.Equal(t, assetSrc, resolved)

		cancel()

		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(3 * time.Second):
			t.Fatal("serve-device did not shut down within timeout")
		}
	})

	t.Run("reports display stream connections in GetStatus via wired ActivityTracker", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dir := t.TempDir()
		internalTokenPath := filepath.Join(dir, "internal-token")
		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))

		serveAddrFile := filepath.Join(dir, "serve-addr.txt")
		fakeBin := filepath.Join(dir, "fake-x86sim.sh")
		script := "#!/bin/sh\n" +
			"case \"$1\" in\n" +
			"  ctl)\n" +
			"    if [ \"$2\" = \"boot\" ] && [ \"$3\" != \"--stop\" ]; then\n" +
			"      trap 'exit 0' TERM INT\n" +
			"      sleep 30 &\n" +
			"      wait $!\n" +
			"    fi\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"  serve)\n" +
			"    echo \"$4\" > \"" + serveAddrFile + "\"\n" +
			"    trap 'exit 0' TERM INT\n" +
			"    sleep 30 &\n" +
			"    wait $!\n" +
			"    ;;\n" +
			"  *)\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"esac\n"
		require.NoError(t, os.WriteFile(fakeBin, []byte(script), 0o700))

		listeners := nettest.New(t)
		internalAddr := listeners.Bind(t)
		// The display proxy binds 0.0.0.0:<port>; the lease is keyed by it.
		displaySocket := listeners.Bind(t)
		_, displayPortStr, err := net.SplitHostPort(displaySocket)
		require.NoError(t, err)
		listeners.Alias(net.JoinHostPort("0.0.0.0", displayPortStr), displaySocket)
		upstreamSocket := listeners.BindEphemeral(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := newServeDeviceCommandFor(&serveDeviceOptions{listen: listeners.Listen})
		cmd.SetArgs([]string{
			flagInternalListen,
			internalAddr,
			flagInternalTokenFile,
			internalTokenPath,
			flagHardwareListen,
			"",
			"--x86sim-bin",
			fakeBin,
			"--model",
			"iphone-17",
			"--display-port",
			displayPortStr,
			"--auto-start",
		})

		errCh := make(chan error, 1)
		go func() {
			errCh <- cmd.ExecuteContext(ctx)
		}()

		lifecycleConn, err := grpc.NewClient(internalAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = lifecycleConn.Close() })

		lifecycleClient := devicev1alpha1.NewDeviceLifecycleServiceClient(lifecycleConn)
		internalCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer internal-secret")

		require.Eventually(t, func() bool {
			callCtx, callCancel := context.WithTimeout(internalCtx, 200*time.Millisecond)
			defer callCancel()

			resp, callErr := lifecycleClient.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})

			return callErr == nil && resp.GetState() == devicev1alpha1.GuestState_GUEST_STATE_RUNNING
		}, 3*time.Second, 25*time.Millisecond)

		var upstreamAddr string
		require.Eventually(t, func() bool {
			raw, readErr := os.ReadFile(serveAddrFile)
			if readErr != nil {
				return false
			}

			upstreamAddr = strings.TrimSpace(string(raw))

			return upstreamAddr != ""
		}, 3*time.Second, 15*time.Millisecond)

		assert.True(t, strings.HasPrefix(upstreamAddr, "127.0.0.1:"))

		require.Equal(t, upstreamSocket, upstreamAddr, "x86sim serve gets the loopback port the driver allocated")

		upstreamLn, err := listeners.Listen(ctx, "tcp", upstreamAddr)
		require.NoError(t, err)

		var upstreamWG sync.WaitGroup
		upstreamWG.Go(func() {
			for {
				conn, acceptErr := upstreamLn.Accept()
				if acceptErr != nil {
					return
				}

				upstreamWG.Go(func() {
					defer func() { _ = conn.Close() }()

					_, _ = io.Copy(conn, conn)
				})
			}
		})
		t.Cleanup(func() {
			_ = upstreamLn.Close()

			upstreamWG.Wait()
		})

		displayPortNum, err := strconv.Atoi(displayPortStr)
		require.NoError(t, err)

		streamConn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(displayPortNum)), 2*time.Second)
		require.NoError(t, err)

		_, err = streamConn.Write([]byte("frame"))
		require.NoError(t, err)

		echoed := make([]byte, len("frame"))
		_, err = io.ReadFull(streamConn, echoed)
		require.NoError(t, err)
		assert.Equal(t, []byte("frame"), echoed)

		var activeResp *devicev1alpha1.GetStatusResponse
		require.Eventually(t, func() bool {
			callCtx, callCancel := context.WithTimeout(internalCtx, 200*time.Millisecond)
			defer callCancel()

			resp, callErr := lifecycleClient.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})
			if callErr != nil || resp.GetActiveStreams() != 1 {
				return false
			}

			activeResp = resp

			return true
		}, 2*time.Second, 20*time.Millisecond)

		require.NotNil(t, activeResp)
		assert.Equal(t, int32(1), activeResp.GetActiveStreams())
		assert.NotNil(t, activeResp.GetLastStreamActivityTime())
		assert.NotNil(t, activeResp.GetLastActivityTime())

		require.NoError(t, streamConn.Close())

		require.Eventually(t, func() bool {
			callCtx, callCancel := context.WithTimeout(internalCtx, 200*time.Millisecond)
			defer callCancel()

			resp, callErr := lifecycleClient.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})

			return callErr == nil && resp.GetActiveStreams() == 0
		}, 2*time.Second, 20*time.Millisecond)

		cancel()

		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(3 * time.Second):
			t.Fatal("serve-device did not shut down within timeout")
		}
	})
}
