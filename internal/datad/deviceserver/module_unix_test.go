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

package deviceserver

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

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
)

// WORKAROUND: Run TestModuleAutoStart subtests serially (no t.Parallel).
// Root cause: On Linux, writing a temporary executable script with os.WriteFile
// while a sibling parallel test concurrently calls fork() can trigger ETXTBSY.
// Reference: https://github.com/golang/go/issues/22315
// Remove when: the device Module tests stop writing executable scripts to disk.
func TestModuleAutoStart(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
	t.Run("auto-starts the guest and links assets", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dir := t.TempDir()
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

		p := newDevicePod(t)
		p.binary = fakeBin
		p.config.AutoStart = true
		p.config.X86Sim.Model = "iphone-17"
		p.config.X86Sim.AssetLinks = []podmanifest.DeviceAssetLink{
			{
				Source: assetSrc,
				Target: assetDst,
			},
		}

		stop := startDevice(t, p.runner())

		client, ctx := lifecycleClient(t, p.config.InternalListen)
		require.Eventually(t, func() bool {
			return guestState(client, ctx) == devicev1alpha1.GuestState_GUEST_STATE_RUNNING
		}, moduleSettle, 25*time.Millisecond)

		resolved, err := os.Readlink(assetDst)
		require.NoError(t, err)
		assert.Equal(t, assetSrc, resolved)

		require.NoError(t, stop())
	})

	t.Run("reports display stream connections in GetStatus", func(t *testing.T) { //nolint:paralleltest // serial: temp script write+exec (golang/go#22315)
		dir := t.TempDir()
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

		p := newDevicePod(t)
		p.binary = fakeBin
		p.config.AutoStart = true
		p.config.X86Sim.Model = "iphone-17"

		// The display proxy binds 0.0.0.0:<port>; the lease is keyed by it.
		displaySocket := p.listeners.Bind(t)
		_, displayPortStr, err := net.SplitHostPort(displaySocket)
		require.NoError(t, err)
		p.listeners.Alias(net.JoinHostPort("0.0.0.0", displayPortStr), displaySocket)
		upstreamSocket := p.listeners.BindEphemeral(t)

		displayPort, err := strconv.ParseInt(displayPortStr, 10, 32)
		require.NoError(t, err)

		p.config.X86Sim.DisplayPort = int32(displayPort)

		stop := startDevice(t, p.runner())

		client, ctx := lifecycleClient(t, p.config.InternalListen)
		require.Eventually(t, func() bool {
			return guestState(client, ctx) == devicev1alpha1.GuestState_GUEST_STATE_RUNNING
		}, moduleSettle, 25*time.Millisecond)

		var upstreamAddr string
		require.Eventually(t, func() bool {
			raw, readErr := os.ReadFile(serveAddrFile)
			if readErr != nil {
				return false
			}

			upstreamAddr = strings.TrimSpace(string(raw))

			return upstreamAddr != ""
		}, moduleSettle, 15*time.Millisecond)

		require.Equal(t, upstreamSocket, upstreamAddr, "x86sim serve gets the loopback port the driver allocated")

		upstreamLn, err := p.listeners.Listen(context.Background(), "tcp", upstreamAddr)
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

		streamConn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", displayPortStr), 2*time.Second)
		require.NoError(t, err)

		_, err = streamConn.Write([]byte("frame"))
		require.NoError(t, err)

		echoed := make([]byte, len("frame"))
		_, err = io.ReadFull(streamConn, echoed)
		require.NoError(t, err)
		assert.Equal(t, []byte("frame"), echoed)

		var active *devicev1alpha1.GetStatusResponse
		require.Eventually(t, func() bool {
			callCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel()

			resp, callErr := client.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})
			if callErr != nil || resp.GetActiveStreams() != 1 {
				return false
			}

			active = resp

			return true
		}, 2*time.Second, 20*time.Millisecond)

		assert.NotNil(t, active.GetLastStreamActivityTime())
		assert.NotNil(t, active.GetLastActivityTime())

		require.NoError(t, streamConn.Close())

		require.Eventually(t, func() bool {
			callCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel()

			resp, callErr := client.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})

			return callErr == nil && resp.GetActiveStreams() == 0
		}, 2*time.Second, 20*time.Millisecond)

		require.NoError(t, stop())
	})
}
