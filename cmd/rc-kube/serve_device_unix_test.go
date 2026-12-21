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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

func TestServeDeviceAutoStart(t *testing.T) {
	t.Parallel()

	t.Run("auto-starts guest and links assets when --auto-start is set", func(t *testing.T) {
		t.Parallel()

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

		internalAddr := reserveFreeTCPAddress(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := newServeDeviceCommand()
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
}
