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
	"log/slog"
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
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/internal/testutil/nettest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

const (
	testInternalToken = "internal-secret"
	testHardwareToken = "hardware-secret"
	testModel         = "iphone-16-pro"
	// moduleSettle bounds the wait for the Module to serve or stop.
	moduleSettle = 3 * time.Second
)

// devicePod is a fake Device Pod: the Device entry of its manifest, the
// token files it mounts, and the sockets the Module binds.
type devicePod struct {
	t         *testing.T
	config    podmanifest.Device
	listeners *nettest.Listeners
	binary    string
	listen    func(ctx context.Context, network, address string) (net.Listener, error)
}

// newDevicePod returns a Device Pod whose manifest serves only
// DeviceLifecycleService, on a leased loopback socket.
func newDevicePod(t *testing.T) *devicePod {
	t.Helper()

	dir := t.TempDir()
	internalToken := filepath.Join(dir, "internal-token")
	require.NoError(t, os.WriteFile(internalToken, []byte(testInternalToken+"\n"), 0o600))

	listeners := nettest.New(t)

	return &devicePod{
		t:         t,
		listeners: listeners,
		listen:    listeners.Listen,
		config: podmanifest.Device{
			InternalListen:    listeners.Bind(t),
			InternalTokenFile: internalToken,
			X86Sim:            &podmanifest.DeviceX86Sim{Model: testModel},
		},
	}
}

// withHardware adds a DeviceHardwareService listener and its token file.
func (p *devicePod) withHardware() *devicePod {
	p.t.Helper()

	hardwareToken := filepath.Join(p.t.TempDir(), "hardware-token")
	require.NoError(p.t, os.WriteFile(hardwareToken, []byte(testHardwareToken+"\n"), 0o600))

	p.config.HardwareListen = p.listeners.Bind(p.t)
	p.config.HardwareTokenFile = hardwareToken

	return p
}

// runner returns a Runner with the device Module registered as the Device
// container does.
func (p *devicePod) runner() *module.Runner {
	p.t.Helper()

	table := []module.Registration{{
		Name:      ModuleName,
		Container: podmanifest.DeviceContainerName,
		Core:      true,
		Required:  true,
		New: func(env module.Env) (module.Module, error) {
			return NewModule()(NewModuleParams{
				Config:     env.Manifest.Device,
				BinaryPath: p.binary,
				Output:     io.Discard,
				Listen:     p.listen,
			})
		},
	}}

	manifest := &podmanifest.Manifest{APIVersion: podmanifest.APIVersion, Device: &p.config}
	runner, err := module.NewRunner(podmanifest.DeviceContainerName, manifest, table, module.WithLogger(slog.New(slog.DiscardHandler)))
	require.NoError(p.t, err)

	return runner
}

// startDevice runs runner until the returned function is called or the test
// ends. The function cancels the run and returns its result.
func startDevice(t *testing.T, runner *module.Runner) func() error {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- runner.Run(ctx) }()

	var result error

	stopped := false
	stop := func() error {
		if stopped {
			return result
		}

		stopped = true

		cancel()

		select {
		case result = <-done:
		case <-time.After(moduleSettle):
			t.Fatal("the device Module did not stop within the timeout")
		}

		return result
	}

	t.Cleanup(func() { _ = stop() })

	return stop
}

func lifecycleClient(t *testing.T, address string) (devicev1alpha1.DeviceLifecycleServiceClient, context.Context) {
	t.Helper()

	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return devicev1alpha1.NewDeviceLifecycleServiceClient(conn),
		metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testInternalToken)
}

func hardwareClient(t *testing.T, address string) (devicev1alpha1.DeviceHardwareServiceClient, context.Context) {
	t.Helper()

	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return devicev1alpha1.NewDeviceHardwareServiceClient(conn),
		metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+testHardwareToken)
}

// guestState returns the guest state DeviceLifecycleService reports, or
// GUEST_STATE_UNSPECIFIED while it does not answer.
func guestState(client devicev1alpha1.DeviceLifecycleServiceClient, ctx context.Context) devicev1alpha1.GuestState {
	callCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	resp, err := client.GetStatus(callCtx, &devicev1alpha1.GetStatusRequest{})
	if err != nil {
		return devicev1alpha1.GuestState_GUEST_STATE_UNSPECIFIED
	}

	return resp.GetState()
}

func deviceStatus(runner *module.Runner) podmanifest.ModuleStatus {
	return runner.Report().Modules[0]
}

func TestNewModule(t *testing.T) {
	t.Parallel()

	t.Run("needs the Device entry with its x86sim driver", func(t *testing.T) {
		t.Parallel()

		_, err := NewModule()(NewModuleParams{})
		require.ErrorContains(t, err, "Device entry")

		_, err = NewModule()(NewModuleParams{Config: &podmanifest.Device{}})
		require.ErrorContains(t, err, "x86sim driver")
	})

	t.Run("rejects an unknown fidelity", func(t *testing.T) {
		t.Parallel()

		_, err := NewModule()(NewModuleParams{Config: &podmanifest.Device{
			X86Sim: &podmanifest.DeviceX86Sim{Model: testModel, Fidelity: "Ultra"},
		}})
		require.ErrorContains(t, err, "unsupported x86sim fidelity")
	})

	t.Run("passes the decided fidelity to the driver", func(t *testing.T) {
		t.Parallel()

		m, err := NewModule()(NewModuleParams{Config: &podmanifest.Device{
			X86Sim: &podmanifest.DeviceX86Sim{Model: testModel, Fidelity: devicedef.FidelityHigh},
		}})
		require.NoError(t, err)
		assert.Equal(t, "high", string(m.driver.cfg.Fidelity))
	})
}

func TestModule(t *testing.T) {
	t.Parallel()

	t.Run("ends the run when the lifecycle token file is missing or empty", func(t *testing.T) {
		t.Parallel()

		for name, content := range map[string]*string{
			"missing": nil,
			"empty":   new("   \n"),
		} {
			p := newDevicePod(t)
			p.config.InternalTokenFile = filepath.Join(t.TempDir(), "token")

			if content != nil {
				require.NoError(t, os.WriteFile(p.config.InternalTokenFile, []byte(*content), 0o600))
			}

			runner := p.runner()

			var required *module.RequiredModuleError
			require.ErrorAs(t, runner.Run(t.Context()), &required, name)
			assert.Equal(t, ModuleName, required.Name, name)
			assert.Equal(t, podmanifest.ReasonStartFailed, required.Reason, name)
			assert.Contains(t, required.Message, "read lifecycle token file", name)
		}
	})

	t.Run("ends the run when the hardware token file is missing", func(t *testing.T) {
		t.Parallel()

		p := newDevicePod(t).withHardware()
		p.config.HardwareTokenFile = filepath.Join(t.TempDir(), "missing-token")

		var required *module.RequiredModuleError
		require.ErrorAs(t, p.runner().Run(t.Context()), &required)
		assert.Contains(t, required.Message, "read hardware token file")
	})

	// ROOT CAUSE:
	//
	// Warm Pods and controller-managed Pods only mount the internal lifecycle
	// token (/run/rc-internal/token). serve-device defaulted
	// --hardware-listen to 0.0.0.0:44775 and crashed on startup trying to
	// read an empty hardware token file path.
	//
	// The hardware listener is now part of the Device entry of the Pod
	// Manifest. A Pod without an access token gets no hardwareListen, and the
	// Module serves only DeviceLifecycleService.
	t.Run("serves only DeviceLifecycleService without a hardware listener", func(t *testing.T) {
		t.Parallel()

		p := newDevicePod(t)
		runner := p.runner()
		stop := startDevice(t, runner)

		client, ctx := lifecycleClient(t, p.config.InternalListen)
		require.Eventually(t, func() bool {
			return guestState(client, ctx) == devicev1alpha1.GuestState_GUEST_STATE_STOPPED
		}, moduleSettle, 25*time.Millisecond)
		assert.Equal(t, podmanifest.ModuleRunning, deviceStatus(runner).State)

		require.NoError(t, stop())
		assert.True(t, p.listeners.Released(p.config.InternalListen), "the lifecycle listener is open after the Module stopped")
	})

	// ROOT CAUSE:
	//
	// runServeDevice previously started lifecycleSrv.Serve before constructing
	// and binding the hardware gRPC listener. Clients that polled lifecycle
	// GetStatus and immediately dialed the hardware endpoint could hit
	// ECONNREFUSED during startup.
	//
	// The device Module binds both listeners in Start and serves them only
	// in Serve, so the hardware listener already accepts connections by the
	// time DeviceLifecycleService responds.
	t.Run("binds the hardware listener before serving the lifecycle endpoint", func(t *testing.T) {
		t.Parallel()

		p := newDevicePod(t).withHardware()
		p.config.X86Sim.Model = testModel

		hardwareBindEntered := make(chan struct{})
		releaseHardwareBind := make(chan struct{})
		p.listen = func(ctx context.Context, network, address string) (net.Listener, error) {
			if address == p.config.HardwareListen {
				close(hardwareBindEntered)
				<-releaseHardwareBind
			}

			return p.listeners.Listen(ctx, network, address)
		}

		runner := p.runner()
		stop := startDevice(t, runner)

		select {
		case <-hardwareBindEntered:
		case <-time.After(moduleSettle):
			t.Fatal("timed out waiting for the hardware listener bind")
		}

		// While the hardware listener has not finished binding,
		// DeviceLifecycleService must not serve GetStatus yet.
		client, ctx := lifecycleClient(t, p.config.InternalListen)
		probeCtx, probeCancel := context.WithTimeout(ctx, 150*time.Millisecond)
		_, probeErr := client.GetStatus(probeCtx, &devicev1alpha1.GetStatusRequest{})

		probeCancel()
		close(releaseHardwareBind)

		require.Error(t, probeErr, "the lifecycle gRPC served before the hardware listener was bound")

		require.Eventually(t, func() bool {
			return guestState(client, ctx) == devicev1alpha1.GuestState_GUEST_STATE_STOPPED
		}, moduleSettle, 15*time.Millisecond)

		hardware, hardwareCtx := hardwareClient(t, p.config.HardwareListen)
		info, err := hardware.GetHardwareInfo(hardwareCtx, &devicev1alpha1.GetHardwareInfoRequest{})
		require.NoError(t, err)
		assert.Equal(t, testModel, info.GetModel())
		assert.False(t, info.GetFoldable())
		assert.Contains(t, info.GetSupportedButtons(), devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE)

		require.NoError(t, stop())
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
	// The tests now pass the Module a listen hook (nettest.Listeners) that
	// leases sockets bound for the whole test, and check the release through
	// the lease instead of binding again.
	t.Run("closes the lifecycle listener when the hardware listener fails to bind", func(t *testing.T) {
		t.Parallel()

		p := newDevicePod(t).withHardware()

		// Occupy a TCP port so the hardware listen fails deterministically.
		occupied, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = occupied.Close() })

		p.config.HardwareListen = occupied.Addr().String()

		var required *module.RequiredModuleError
		require.ErrorAs(t, p.runner().Run(t.Context()), &required)
		assert.Contains(t, required.Message, "listen hardware gRPC")
		assert.True(t, p.listeners.Released(p.config.InternalListen), "the lifecycle listener must be closed when the hardware bind fails")
	})
}

func TestStopGRPCServer(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// stopGRPCServer called srv.Stop() after the timeout and then waited for
	// GracefulStop without a bound. Both wait for every accepted connection
	// to finish its HTTP/2 handshake, which grpc-go bounds only by its
	// connection timeout (120 seconds by default). A TCP client that
	// connected and sent nothing held the device Module stop past its
	// timeout and the Runner deadline.
	//
	// stopGRPCServer now runs Stop in the background and waits for it at
	// most one more timeout.
	t.Run("returns within its timeouts while a connection has not finished the HTTP/2 handshake", func(t *testing.T) {
		t.Parallel()

		const timeout = 50 * time.Millisecond

		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		require.NoError(t, err)

		srv := grpc.NewServer()

		go func() { _ = srv.Serve(listener) }()

		conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", listener.Addr().String())
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })

		// The server sends its SETTINGS frame and then waits for the client
		// preface, which this client never sends.
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(moduleSettle)))
		_, err = conn.Read(make([]byte, 1))
		require.NoError(t, err, "the gRPC server did not start the HTTP/2 handshake")

		stopped := make(chan struct{})

		go func() {
			stopGRPCServer(srv, timeout)
			close(stopped)
		}()

		select {
		case <-stopped:
		case <-time.After(moduleSettle):
			t.Fatal("stopGRPCServer did not return within its timeouts")
		}
	})
}
