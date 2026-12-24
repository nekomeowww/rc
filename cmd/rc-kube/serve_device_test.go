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
	"github.com/nekomeowww/rc/internal/testutil/nettest"
)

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

		listeners := nettest.New(t)
		internalAddr := listeners.Bind(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var errBuf bytes.Buffer

		cmd := newServeDeviceCommandFor(&serveDeviceOptions{listen: listeners.Listen})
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

	// ROOT CAUSE:
	//
	// runServeDevice previously started lifecycleSrv.Serve before constructing
	// and binding the hardware gRPC listener. Clients that polled lifecycle
	// GetStatus and immediately dialed the hardware endpoint could hit
	// ECONNREFUSED during startup.
	//
	// runServeDevice now binds both listeners before starting either gRPC
	// server so the hardware listener is already accepting connections by the
	// time DeviceLifecycleService responds.
	t.Run("binds hardware listener before serving lifecycle endpoint", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		internalTokenPath := filepath.Join(dir, "internal-token")
		hardwareTokenPath := filepath.Join(dir, "hardware-token")

		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))
		require.NoError(t, os.WriteFile(hardwareTokenPath, []byte("hardware-secret\n"), 0o600))

		listeners := nettest.New(t)
		internalAddr := listeners.Bind(t)
		hardwareAddr := listeners.Bind(t)

		hwBindEntered := make(chan struct{})
		releaseHWBind := make(chan struct{})

		opts := &serveDeviceOptions{
			internalListen:    internalAddr,
			internalTokenFile: internalTokenPath,
			hardwareListen:    hardwareAddr,
			hardwareTokenFile: hardwareTokenPath,
			model:             "iphone-16-pro",
			listen: func(ctx context.Context, network, address string) (net.Listener, error) {
				if address == hardwareAddr {
					close(hwBindEntered)
					<-releaseHWBind
				}

				return listeners.Listen(ctx, network, address)
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := newServeDeviceCommand()
		cmd.SetContext(ctx)

		errCh := make(chan error, 1)
		go func() {
			errCh <- runServeDevice(cmd, opts)
		}()

		select {
		case <-hwBindEntered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for hardware listener bind")
		}

		// While hardware listener has not finished binding, DeviceLifecycleService
		// must NOT yet be serving GetStatus requests.
		lifecycleConn, err := grpc.NewClient(internalAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = lifecycleConn.Close() })

		lifecycleClient := devicev1alpha1.NewDeviceLifecycleServiceClient(lifecycleConn)
		internalCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer internal-secret")

		probeCtx, probeCancel := context.WithTimeout(internalCtx, 150*time.Millisecond)
		_, probeErr := lifecycleClient.GetStatus(probeCtx, &devicev1alpha1.GetStatusRequest{})

		probeCancel()
		close(releaseHWBind)

		require.Error(t, probeErr, "lifecycle gRPC must not serve before hardware listener is bound")

		// Once hardware bind completes, both lifecycle and hardware RPCs succeed.
		require.Eventually(t, func() bool {
			callCtx, callCancel := context.WithTimeout(internalCtx, 200*time.Millisecond)
			defer callCancel()

			resp, callErr := lifecycleClient.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})

			return callErr == nil && resp.GetState() == devicev1alpha1.GuestState_GUEST_STATE_STOPPED
		}, 3*time.Second, 15*time.Millisecond)

		hardwareConn, err := grpc.NewClient(hardwareAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = hardwareConn.Close() })

		hardwareClient := devicev1alpha1.NewDeviceHardwareServiceClient(hardwareConn)
		hwCtx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer hardware-secret")

		infoResp, err := hardwareClient.GetHardwareInfo(hwCtx, &devicev1alpha1.GetHardwareInfoRequest{})
		require.NoError(t, err)
		assert.Equal(t, "iphone-16-pro", infoResp.GetModel())

		cancel()

		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(3 * time.Second):
			t.Fatal("serve-device did not shut down within timeout")
		}
	})

	// ROOT CAUSE:
	//
	// These tests reserved a port by listening on 127.0.0.1:0, closing it,
	// and passing the address to serve-device, which bound it again; this
	// subtest also bound the address a third time to prove it was closed.
	// Another test package running at the same time could take the port in
	// either gap, so serve-device or the check failed with "bind: address
	// already in use" (2 of 3 full `make test` runs).
	//
	// The tests now pass serve-device a listen hook (nettest.Listeners) that
	// leases sockets bound for the whole test, and check the release through
	// the lease instead of binding again.
	t.Run("closes lifecycle listener cleanly when hardware listener fails to bind", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		internalTokenPath := filepath.Join(dir, "internal-token")
		hardwareTokenPath := filepath.Join(dir, "hardware-token")

		require.NoError(t, os.WriteFile(internalTokenPath, []byte("internal-secret\n"), 0o600))
		require.NoError(t, os.WriteFile(hardwareTokenPath, []byte("hardware-secret\n"), 0o600))

		// Occupy a TCP port so hardware listen fails deterministically.
		occupied, err := net.Listen("tcp", testLoopbackAddr)
		require.NoError(t, err)
		t.Cleanup(func() { _ = occupied.Close() })

		listeners := nettest.New(t)
		internalAddr := listeners.Bind(t)

		cmd := newServeDeviceCommandFor(&serveDeviceOptions{listen: listeners.Listen})
		cmd.SetArgs([]string{
			flagInternalListen, internalAddr,
			flagInternalTokenFile, internalTokenPath,
			flagHardwareListen, occupied.Addr().String(),
			"--token-file", hardwareTokenPath,
		})

		err = cmd.ExecuteContext(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "listen hardware gRPC")

		assert.True(t, listeners.Released(internalAddr), "lifecycle listener must be closed when hardware bind fails")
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

		listeners := nettest.New(t)
		internalAddr := listeners.Bind(t)
		hardwareAddr := listeners.Bind(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cmd := newServeDeviceCommandFor(&serveDeviceOptions{listen: listeners.Listen})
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
