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
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

// ModuleName names the device Module, the core of a Device Pod.
const ModuleName module.Name = "device"

// shutdownTimeout bounds each step of the Module stop: the gRPC servers,
// then the guest.
const shutdownTimeout = 5 * time.Second

// NewModuleParams configures the device Module.
type NewModuleParams struct {
	// Config is the Device entry of the Pod Manifest.
	Config *podmanifest.Device
	// BinaryPath is the x86sim executable. Empty runs x86sim from PATH.
	BinaryPath string
	// Output receives the x86sim output and the auto-start errors; nil
	// means the rc-kube standard error.
	Output io.Writer
	// Listen binds the lifecycle, hardware, and display sockets. Nil uses
	// net.ListenConfig.Listen.
	Listen func(ctx context.Context, network, address string) (net.Listener, error)
}

// Module serves the controller-only DeviceLifecycleService and, when the
// manifest sets a hardware listener, DeviceHardwareService, both backed by
// the x86sim driver. It boots the guest when the manifest asks for
// auto-start.
type Module struct {
	config podmanifest.Device
	output io.Writer
	listen func(ctx context.Context, network, address string) (net.Listener, error)
	driver *X86SimDriver

	lifecycle         *grpc.Server
	lifecycleListener net.Listener
	// hardware and hardwareListener are nil without a hardware listener.
	hardware         *grpc.Server
	hardwareListener net.Listener
}

// NewModule returns the constructor of the device Module. It builds the
// driver and reads nothing from the Pod.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		if params.Config == nil || params.Config.X86Sim == nil {
			return nil, errors.New("device Module needs the Device entry of the Pod Manifest with its x86sim driver")
		}

		var fidelity x86sim.Fidelity

		if raw := params.Config.X86Sim.Fidelity; raw != "" {
			parsed, err := x86sim.ParseFidelity(string(raw))
			if err != nil {
				return nil, fmt.Errorf("device Module: %w", err)
			}

			fidelity = parsed
		}

		output := params.Output
		if output == nil {
			output = os.Stderr
		}

		listen := params.Listen
		if listen == nil {
			listen = (&net.ListenConfig{}).Listen
		}

		x86 := params.Config.X86Sim
		links := make([]x86sim.AssetLink, 0, len(x86.AssetLinks))

		for _, link := range x86.AssetLinks {
			links = append(links, x86sim.AssetLink{SourcePath: link.Source, TargetPath: link.Target})
		}

		return &Module{
			config: *params.Config,
			output: output,
			listen: listen,
			driver: NewX86SimDriver(X86SimDriverConfig{
				Model:           x86.Model,
				BinaryPath:      params.BinaryPath,
				RuntimeBuild:    x86.RuntimeBuild,
				Fidelity:        fidelity,
				DisplayPort:     x86.DisplayPort,
				ActivityTracker: NewActivityTracker(),
				AssetLinks:      links,
				Output:          output,
				Foldable:        x86.Foldable,
				Listen:          listen,
			}),
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Start reads the bearer tokens, builds the gRPC servers, and binds both
// listeners. The Module is Running only once both accept connections, so a
// client that sees DeviceLifecycleService answer can dial the hardware
// listener at once.
func (m *Module) Start(ctx context.Context) error {
	tracker := m.driver.cfg.ActivityTracker

	internalToken, err := readTokenFile(m.config.InternalTokenFile)
	if err != nil {
		return fmt.Errorf("read lifecycle token file: %w", err)
	}

	m.lifecycle, err = NewLifecycleServer(m.driver, WithBearerToken(internalToken), WithActivityTracker(tracker))
	if err != nil {
		return fmt.Errorf("create lifecycle gRPC server: %w", err)
	}

	if m.config.HardwareListen != "" {
		hardwareToken, err := readTokenFile(m.config.HardwareTokenFile)
		if err != nil {
			return fmt.Errorf("read hardware token file: %w", err)
		}

		m.hardware, err = NewHardwareServer(m.driver, WithBearerToken(hardwareToken), WithActivityTracker(tracker))
		if err != nil {
			return fmt.Errorf("create hardware gRPC server: %w", err)
		}
	}

	m.lifecycleListener, err = m.listen(ctx, "tcp", m.config.InternalListen)
	if err != nil {
		return fmt.Errorf("listen lifecycle gRPC %s: %w", m.config.InternalListen, err)
	}

	if m.hardware == nil {
		return nil
	}

	m.hardwareListener, err = m.listen(ctx, "tcp", m.config.HardwareListen)
	if err != nil {
		// The Runner stops only a Module whose Start succeeded.
		_ = m.lifecycleListener.Close()

		return fmt.Errorf("listen hardware gRPC %s: %w", m.config.HardwareListen, err)
	}

	return nil
}

// Serve serves the gRPC servers and runs the auto-start until ctx ends or a
// server fails.
func (m *Module) Serve(ctx context.Context) error {
	served := make(chan error, 2)

	go func() { served <- m.lifecycle.Serve(m.lifecycleListener) }()

	if m.hardware != nil {
		go func() { served <- m.hardware.Serve(m.hardwareListener) }()
	}

	if m.config.AutoStart {
		go m.runAutoStart(ctx)
	}

	select {
	case <-ctx.Done():
		return nil
	case err := <-served:
		return fmt.Errorf("serve device gRPC: %w", describeServeError(err))
	}
}

// Stop stops the gRPC servers first, so no Start or hardware RPC races the
// guest teardown, then stops the guest. Each step is bounded by the device
// shutdown timeout; a gRPC server that does not stop gracefully gets one
// more timeout to stop by force.
func (m *Module) Stop(ctx context.Context) error {
	stopGRPCServer(m.hardware, shutdownTimeout)
	stopGRPCServer(m.lifecycle, shutdownTimeout)

	// A server that never served leaves its listener open.
	for _, listener := range []net.Listener{m.hardwareListener, m.lifecycleListener} {
		if listener != nil {
			_ = listener.Close()
		}
	}

	stopCtx, cancel := context.WithTimeout(ctx, shutdownTimeout)
	defer cancel()

	_, err := m.driver.Stop(stopCtx)
	if err != nil {
		return fmt.Errorf("stop device guest: %w", err)
	}

	return nil
}

// runAutoStart boots the guest and, with PauseWhenReady, pauses it once its
// home screen is ready. A failure is written to the output and leaves the
// guest state to DeviceLifecycleService: the controller can start it again,
// so a failed boot does not end the container run.
func (m *Module) runAutoStart(ctx context.Context) {
	_, err := m.driver.Start(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(m.output, "device Module: auto-start failed: %v\n", err)

		return
	}

	if !m.config.PauseWhenReady {
		return
	}

	err = m.driver.WaitReady(ctx, x86sim.DefaultWaitHomeTimeout)
	if err != nil {
		_, _ = fmt.Fprintf(m.output, "device Module: wait home before pause failed: %v\n", err)

		return
	}

	_, err = m.driver.PauseIfUnclaimed(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(m.output, "device Module: pause-when-ready failed: %v\n", err)
	}
}

// readTokenFile reads a bearer token file. A missing or empty file is an
// error: the device servers never run without authentication.
func readTokenFile(path string) (string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the manager renders the mounted Secret path
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}

	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", errors.New("token file " + path + " is empty")
	}

	return token, nil
}

func describeServeError(err error) error {
	if err == nil {
		return errors.New("server stopped")
	}

	return err
}

// stopGRPCServer stops srv gracefully, forces it to stop after timeout, and
// returns after at most a second timeout.
//
// NOTICE: grpc-go's Stop and GracefulStop both wait for every accepted
// connection to finish its HTTP/2 handshake, which only the server's
// connection timeout bounds (120 seconds by default). A client that connects
// and sends nothing would hold the Module stop past the Runner deadline, so
// Stop runs in the background and this function stops waiting for it.
// Reference: `Server.stop` waits on `serveWG`, and `handleRawConn` holds it
// while `NewServerTransport` reads the client preface, in
// https://github.com/grpc/grpc-go/blob/v1.86.0/server.go#L1003-L1030 and
// https://github.com/grpc/grpc-go/blob/v1.86.0/server.go#L1690-L1700
func stopGRPCServer(srv *grpc.Server, timeout time.Duration) {
	if srv == nil {
		return
	}

	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-done:
		return
	case <-timer.C:
	}

	go srv.Stop()

	timer.Reset(timeout)

	select {
	case <-done:
	case <-timer.C:
	}
}
