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
	"net"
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

func reserveFreeTCPAddress(t *testing.T) string {
	t.Helper()

	const ephemeralLoopback = "127.0.0.1:0"

	lis, err := net.Listen("tcp", ephemeralLoopback)
	require.NoError(t, err)

	addr := lis.Addr().String()
	require.NoError(t, lis.Close())

	return addr
}

const (
	flagInternalListen    = "--internal-listen"
	flagInternalTokenFile = "--internal-token-file"
	flagHardwareListen    = "--hardware-listen"
	testLoopbackAddr      = "127.0.0.1:0"
)

func TestServeDeviceCommand(t *testing.T) {
	t.Parallel()

	t.Run("fails closed when internal token file is missing or empty", func(t *testing.T) {
		t.Parallel()

		missingPath := filepath.Join(t.TempDir(), "missing-token")

		cmd := newServeDeviceCommand()
		cmd.SetArgs([]string{
			flagInternalListen, testLoopbackAddr,
			flagInternalTokenFile, missingPath,
			flagHardwareListen, "",
		})

		err := cmd.ExecuteContext(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read internal token file")

		emptyPath := filepath.Join(t.TempDir(), "empty-token")
		require.NoError(t, os.WriteFile(emptyPath, []byte("   \n"), 0o600))

		cmd = newServeDeviceCommand()
		cmd.SetArgs([]string{
			flagInternalListen, testLoopbackAddr,
			flagInternalTokenFile, emptyPath,
			flagHardwareListen, "",
		})

		err = cmd.ExecuteContext(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty")
	})

	t.Run("fails closed when explicit hardware-listen is set without token file", func(t *testing.T) {
		t.Parallel()

		internalTokenPath := filepath.Join(t.TempDir(), "internal-token")
		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))

		cmd := newServeDeviceCommand()
		cmd.SetArgs([]string{
			flagInternalListen, testLoopbackAddr,
			flagInternalTokenFile, internalTokenPath,
			flagHardwareListen, testLoopbackAddr,
		})

		err := cmd.ExecuteContext(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read hardware token file")
	})

	// ROOT CAUSE:
	//
	// Warm Pods and controller-managed Pods only mount the internal lifecycle
	// token (/run/rc-internal/token) and omit --token-file. Because
	// --hardware-listen defaulted to 0.0.0.0:44775, serve-device crashed on
	// startup trying to read an empty hardware token file path.
	//
	// When --hardware-listen is not explicitly set and no hardware token file
	// is configured, serve-device now disables the optional hardware listener
	// with an info log and serves DeviceLifecycleService cleanly.
	t.Run("disables default hardware listener when token file is omitted", func(t *testing.T) {
		t.Parallel()

		internalTokenPath := filepath.Join(t.TempDir(), "internal-token")
		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))

		internalAddr := reserveFreeTCPAddress(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var errBuf bytes.Buffer

		cmd := newServeDeviceCommand()
		cmd.SetErr(&errBuf)
		cmd.SetArgs([]string{
			flagInternalListen, internalAddr,
			flagInternalTokenFile, internalTokenPath,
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

			return callErr == nil && resp.GetState() == devicev1alpha1.GuestState_GUEST_STATE_STOPPED
		}, 3*time.Second, 25*time.Millisecond)

		cancel()

		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(3 * time.Second):
			t.Fatal("serve-device did not shut down within timeout")
		}

		assert.Contains(t, errBuf.String(), "hardware listener disabled")

		// Verify --fidelity rejects invalid presets up front without binding listeners.
		badCtx, badCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer badCancel()

		badCmd := newServeDeviceCommand()
		badCmd.SetArgs([]string{
			flagInternalListen, testLoopbackAddr,
			flagInternalTokenFile, internalTokenPath,
			flagHardwareListen, "",
			"--fidelity", "ultra",
		})
		badErr := badCmd.ExecuteContext(badCtx)
		require.Error(t, badErr)
		assert.Contains(t, badErr.Error(), "unsupported x86sim fidelity")
	})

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

func TestServeDeviceEnvFallbacks(t *testing.T) {
	t.Run("serves lifecycle and hardware gRPC endpoints with env fallbacks and shuts down cleanly", func(t *testing.T) {
		dir := t.TempDir()
		internalTokenPath := filepath.Join(dir, "internal-token")
		hardwareTokenPath := filepath.Join(dir, "hardware-token")

		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))
		require.NoError(t, os.WriteFile(hardwareTokenPath, []byte("hardware-secret\n"), 0o600))

		t.Setenv("RC_DEVICE_MODEL", "iphone-16-pro")
		t.Setenv("RC_DEVICE_INTERNAL_TOKEN_FILE", internalTokenPath)
		t.Setenv("RC_DEVICE_TOKEN_FILE", hardwareTokenPath)

		internalAddr := reserveFreeTCPAddress(t)
		hardwareAddr := reserveFreeTCPAddress(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := newServeDeviceCommand()
		cmd.SetArgs([]string{
			flagInternalListen, internalAddr,
			flagHardwareListen, hardwareAddr,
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

		var statusResp *devicev1alpha1.GetStatusResponse
		require.Eventually(t, func() bool {
			callCtx, callCancel := context.WithTimeout(internalCtx, 200*time.Millisecond)
			defer callCancel()

			resp, callErr := lifecycleClient.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})
			if callErr != nil {
				return false
			}

			statusResp = resp

			return true
		}, 3*time.Second, 25*time.Millisecond)

		assert.Equal(t, devicev1alpha1.GuestState_GUEST_STATE_STOPPED, statusResp.GetState())

		hardwareConn, err := grpc.NewClient(hardwareAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = hardwareConn.Close() })

		hardwareClient := devicev1alpha1.NewDeviceHardwareServiceClient(hardwareConn)
		hwCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer hardware-secret")

		infoResp, err := hardwareClient.GetHardwareInfo(hwCtx, &devicev1alpha1.GetHardwareInfoRequest{})
		require.NoError(t, err)
		assert.Equal(t, "iphone-16-pro", infoResp.GetModel())
		assert.False(t, infoResp.GetFoldable())
		assert.Equal(t, int32(0), infoResp.GetHingeMinAngle())
		assert.Equal(t, int32(0), infoResp.GetHingeMaxAngle())
		assert.Contains(t, infoResp.GetSupportedButtons(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE)
		assert.Contains(t, infoResp.GetSupportedButtons(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK)

		cancel()

		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(3 * time.Second):
			t.Fatal("serve-device did not shut down within timeout")
		}
	})
}
