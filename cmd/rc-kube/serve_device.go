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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/grpc"

	sandboxdevice "github.com/nekomeowww/rc/internal/datad/sandbox/device"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

const (
	defaultInternalTokenFile = "/run/rc-internal/token"
	defaultHardwareListen    = "0.0.0.0:44775"
	deviceShutdownTimeout    = 5 * time.Second
)

type fidelityFlag x86sim.Fidelity

func (f *fidelityFlag) String() string {
	return string(*f)
}

func (f *fidelityFlag) Set(value string) error {
	if strings.TrimSpace(value) == "" {
		*f = ""

		return nil
	}

	parsed, err := x86sim.ParseFidelity(value)
	if err != nil {
		return fmt.Errorf("parse --fidelity: %w", err)
	}

	*f = fidelityFlag(parsed)

	return nil
}

func (*fidelityFlag) Type() string {
	return "fidelity"
}

type serveDeviceOptions struct {
	internalListen       string
	internalTokenFile    string
	hardwareListen       string
	hardwareTokenFile    string
	model                string
	x86simBin            string
	runtimeBuild         string
	fidelity             fidelityFlag
	displayPort          int32
	assetLinksRaw        []string
	foldable             bool
	autoStart            bool
	pauseWhenReady       bool
	allowUnauthenticated bool
	// listen binds the lifecycle, hardware, and display sockets. Nil uses
	// net.ListenConfig.Listen.
	listen func(ctx context.Context, network, address string) (net.Listener, error)
}

func (o *serveDeviceOptions) AddFlags(fs *pflag.FlagSet) {
	defaultInternalListen := fmt.Sprintf("0.0.0.0:%d", sandboxdevice.DefaultInternalLifecyclePort)

	fs.StringVar(&o.internalListen, "internal-listen", defaultInternalListen, "Listen address for controller-only DeviceLifecycleService gRPC")
	fs.StringVar(&o.internalTokenFile, "internal-token-file", defaultInternalTokenFile, "Bearer token file for DeviceLifecycleService")
	fs.StringVar(&o.hardwareListen, "hardware-listen", defaultHardwareListen, "Listen address for DeviceHardwareService gRPC (empty to disable)")
	fs.StringVar(&o.hardwareTokenFile, "token-file", "", "Bearer token file for DeviceHardwareService (defaults to RC_DEVICE_TOKEN_FILE)")
	fs.StringVar(&o.model, "model", "", "Device model identifier (defaults to RC_DEVICE_MODEL)")
	fs.StringVar(&o.x86simBin, "x86sim-bin", "", "Path to x86sim binary (defaults to RC_X86SIM_BIN)")
	fs.StringVar(&o.runtimeBuild, "runtime-build", "", "Optional simulator runtime build for x86sim runtime fetch (defaults to RC_DEVICE_RUNTIME_BUILD)")
	fs.Var(&o.fidelity, "fidelity", "Optional graphics rendering quality: Fast or High (defaults to RC_DEVICE_FIDELITY)")
	fs.Int32Var(&o.displayPort, "display-port", 0, "TCP port for x86sim interactive display stream server (0 disables x86sim serve)")
	fs.StringArrayVar(&o.assetLinksRaw, "asset-link", nil, "Repeatable <source>=<target> symlink prepared before guest boot")
	fs.BoolVar(&o.foldable, "foldable", false, "Enable foldable hinge hardware controls")
	fs.BoolVar(&o.autoStart, "auto-start", false, "Automatically boot the guest emulator on startup")
	fs.BoolVar(&o.pauseWhenReady, "pause-when-ready", false, "Pause the guest emulator once home screen is ready (WarmPool standby)")
	fs.BoolVar(&o.allowUnauthenticated, "allow-unauthenticated", false, "Allow serving without bearer token authentication")
}

func (o *serveDeviceOptions) applyEnvDefaults(cmd *cobra.Command) error {
	flags := cmd.Flags()

	if !flags.Changed("internal-listen") {
		if port := strings.TrimSpace(os.Getenv("RC_DEVICE_INTERNAL_PORT")); port != "" {
			o.internalListen = net.JoinHostPort("0.0.0.0", port)
		}
	}

	if !flags.Changed("internal-token-file") {
		if envPath := strings.TrimSpace(os.Getenv("RC_DEVICE_INTERNAL_TOKEN_FILE")); envPath != "" {
			o.internalTokenFile = envPath
		}
	}

	if !flags.Changed("token-file") {
		if envPath := strings.TrimSpace(os.Getenv("RC_DEVICE_TOKEN_FILE")); envPath != "" {
			o.hardwareTokenFile = envPath
		}
	}

	o.model = cmp.Or(strings.TrimSpace(o.model), strings.TrimSpace(os.Getenv("RC_DEVICE_MODEL")))
	o.x86simBin = cmp.Or(strings.TrimSpace(o.x86simBin), strings.TrimSpace(os.Getenv("RC_X86SIM_BIN")))
	o.runtimeBuild = cmp.Or(strings.TrimSpace(o.runtimeBuild), strings.TrimSpace(os.Getenv("RC_DEVICE_RUNTIME_BUILD")))

	if o.fidelity == "" {
		if envFidelity := strings.TrimSpace(os.Getenv("RC_DEVICE_FIDELITY")); envFidelity != "" {
			err := o.fidelity.Set(envFidelity)
			if err != nil {
				return fmt.Errorf("invalid RC_DEVICE_FIDELITY: %w", err)
			}
		}
	}

	if !flags.Changed("pause-when-ready") {
		o.pauseWhenReady = strings.EqualFold(strings.TrimSpace(os.Getenv("RC_DEVICE_PAUSE_WHEN_READY")), "true")
	}

	return nil
}

func newServeDeviceCommand() *cobra.Command {
	return newServeDeviceCommandFor(new(serveDeviceOptions))
}

// newServeDeviceCommandFor binds the command's flags to opts. Fields that are
// not flags, such as the listen hook, keep the values opts already has.
func newServeDeviceCommandFor(opts *serveDeviceOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve-device",
		Short: "Serve internal DeviceLifecycleService and optional DeviceHardwareService gRPC endpoints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runServeDevice(cmd, opts)
		},
	}

	opts.AddFlags(cmd.Flags())

	return cmd
}

func runServeDevice(cmd *cobra.Command, opts *serveDeviceOptions) error {
	err := ensureContainerInit()
	if err != nil {
		return err
	}

	err = opts.applyEnvDefaults(cmd)
	if err != nil {
		return err
	}

	assetLinks, err := parseAssetLinks(opts.assetLinksRaw)
	if err != nil {
		return err
	}

	internalToken, err := readTokenFile(opts.internalTokenFile, opts.allowUnauthenticated)
	if err != nil {
		return fmt.Errorf("read internal token file: %w", err)
	}

	hardwareListen := opts.hardwareListen

	var hardwareToken string
	if hardwareListen != "" {
		if strings.TrimSpace(opts.hardwareTokenFile) == "" && !opts.allowUnauthenticated && !cmd.Flags().Changed("hardware-listen") {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "rc-kube serve-device: hardware listener disabled because --token-file / RC_DEVICE_TOKEN_FILE is not set\n")
			hardwareListen = ""
		} else {
			hardwareToken, err = readTokenFile(opts.hardwareTokenFile, opts.allowUnauthenticated)
			if err != nil {
				return fmt.Errorf("read hardware token file: %w", err)
			}
		}
	}

	tracker := sandboxdevice.NewActivityTracker()

	drvCfg := sandboxdevice.X86SimDriverConfig{
		Model:           opts.model,
		BinaryPath:      opts.x86simBin,
		RuntimeBuild:    opts.runtimeBuild,
		Fidelity:        x86sim.Fidelity(opts.fidelity),
		DisplayPort:     opts.displayPort,
		ActivityTracker: tracker,
		AssetLinks:      assetLinks,
		Output:          cmd.ErrOrStderr(),
		Foldable:        opts.foldable,
		Listen:          opts.listen,
	}

	drv := sandboxdevice.NewX86SimDriver(drvCfg)

	lifecycleOpts := buildDeviceServerOptions(internalToken, opts.allowUnauthenticated, tracker)
	lifecycleSrv, err := sandboxdevice.NewLifecycleServer(drv, lifecycleOpts...)
	if err != nil {
		return fmt.Errorf("create lifecycle gRPC server: %w", err)
	}

	var (
		hardwareSrv *grpc.Server
		hwLis       net.Listener
	)

	if hardwareListen != "" {
		hwOpts := buildDeviceServerOptions(hardwareToken, opts.allowUnauthenticated, tracker)

		srv, srvErr := sandboxdevice.NewHardwareServer(drv, hwOpts...)
		if srvErr != nil {
			return fmt.Errorf("create hardware gRPC server: %w", srvErr)
		}

		hardwareSrv = srv
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	listen := opts.listen
	if listen == nil {
		listen = (&net.ListenConfig{}).Listen
	}

	lifecycleLis, err := listen(ctx, "tcp", opts.internalListen)
	if err != nil {
		return fmt.Errorf("listen internal lifecycle gRPC %s: %w", opts.internalListen, err)
	}

	defer func() { _ = lifecycleLis.Close() }()

	if hardwareSrv != nil {
		lis, listenErr := listen(ctx, "tcp", hardwareListen)
		if listenErr != nil {
			return fmt.Errorf("listen hardware gRPC %s: %w", hardwareListen, listenErr)
		}

		hwLis = lis

		defer func() { _ = hwLis.Close() }()
	}

	errCh := make(chan error, 2)

	go func() {
		errCh <- lifecycleSrv.Serve(lifecycleLis)
	}()

	if hardwareSrv != nil {
		go func() {
			errCh <- hardwareSrv.Serve(hwLis)
		}()
	}

	autoCtx, cancelAuto := context.WithCancel(ctx)
	defer cancelAuto()

	if opts.autoStart {
		go runDeviceAutoStart(autoCtx, drv, opts.pauseWhenReady, cmd.ErrOrStderr())
	}

	select {
	case <-ctx.Done():
		cancelAuto()
		shutdownDeviceServer(drv, lifecycleSrv, hardwareSrv)

		return nil
	case serveErr := <-errCh:
		cancelAuto()
		shutdownDeviceServer(drv, lifecycleSrv, hardwareSrv)

		return serveErr
	}
}

func buildDeviceServerOptions(token string, allowUnauthenticated bool, tracker *sandboxdevice.ActivityTracker) []sandboxdevice.ServerOption {
	opts := []sandboxdevice.ServerOption{
		sandboxdevice.WithActivityTracker(tracker),
	}
	if token != "" {
		opts = append(opts, sandboxdevice.WithBearerToken(token))
	} else if allowUnauthenticated {
		opts = append(opts, sandboxdevice.WithAllowUnauthenticated())
	}

	return opts
}

func readTokenFile(path string, allowUnauthenticated bool) (string, error) {
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		if allowUnauthenticated {
			return "", nil
		}

		return "", errors.New("token file path is required unless --allow-unauthenticated is set")
	}

	data, err := os.ReadFile(trimmedPath) //nolint:gosec // operator-configured token path
	if err != nil {
		if os.IsNotExist(err) && allowUnauthenticated {
			return "", nil
		}

		return "", fmt.Errorf("read %s: %w", trimmedPath, err)
	}

	token := strings.TrimSpace(string(data))
	if token == "" && !allowUnauthenticated {
		return "", fmt.Errorf("token file %s is empty", trimmedPath)
	}

	return token, nil
}

func runDeviceAutoStart(ctx context.Context, drv *sandboxdevice.X86SimDriver, pauseWhenReady bool, errOut io.Writer) {
	_, startErr := drv.Start(ctx)
	if startErr != nil {
		_, _ = fmt.Fprintf(errOut, "rc-kube serve-device: auto-start failed: %v\n", startErr)

		return
	}

	if !pauseWhenReady {
		return
	}

	waitErr := drv.WaitReady(ctx, x86sim.DefaultWaitHomeTimeout)
	if waitErr != nil {
		_, _ = fmt.Fprintf(errOut, "rc-kube serve-device: wait home before pause failed: %v\n", waitErr)

		return
	}

	_, pauseErr := drv.PauseIfUnclaimed(ctx)
	if pauseErr != nil {
		_, _ = fmt.Fprintf(errOut, "rc-kube serve-device: pause-when-ready failed: %v\n", pauseErr)
	}
}

func parseAssetLinks(rawLinks []string) ([]x86sim.AssetLink, error) {
	links := make([]x86sim.AssetLink, 0, len(rawLinks))
	for _, raw := range rawLinks {
		link, err := x86sim.ParseAssetLink(raw)
		if err != nil {
			return nil, err
		}

		links = append(links, link)
	}

	return links, nil
}

func shutdownDeviceServer(drv *sandboxdevice.X86SimDriver, lifecycleSrv, hardwareSrv *grpc.Server) {
	// Stop gRPC servers first so no concurrent Start/hardware RPCs can race with guest teardown.
	stopGRPCServer(hardwareSrv)
	stopGRPCServer(lifecycleSrv)

	stopCtx, stopCancel := context.WithTimeout(context.Background(), deviceShutdownTimeout)
	defer stopCancel()

	_, _ = drv.Stop(stopCtx)
}

func stopGRPCServer(srv *grpc.Server) {
	if srv == nil {
		return
	}

	done := make(chan struct{})
	go func() {
		srv.GracefulStop()
		close(done)
	}()

	timer := time.NewTimer(deviceShutdownTimeout)
	defer timer.Stop()

	select {
	case <-done:
	case <-timer.C:
		srv.Stop()
		<-done
	}
}
