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
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	sandboxdevice "github.com/nekomeowww/rc/internal/datad/sandbox/device"
)

const (
	defaultInternalTokenFile = "/run/rc-internal/token"
	defaultHardwareListen    = "0.0.0.0:44775"
	deviceShutdownTimeout    = 5 * time.Second
)

func newServeDeviceCommand() *cobra.Command {
	var (
		internalListen       string
		internalTokenFile    string
		hardwareListen       string
		hardwareTokenFile    string
		model                string
		x86simBin            string
		foldable             bool
		allowUnauthenticated bool
	)

	cmd := &cobra.Command{
		Use:   "serve-device",
		Short: "Serve internal DeviceLifecycleService and optional DeviceHardwareService gRPC endpoints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			err := ensureContainerInit()
			if err != nil {
				return err
			}

			if !cmd.Flags().Changed("internal-listen") {
				if port := strings.TrimSpace(os.Getenv("RC_DEVICE_INTERNAL_PORT")); port != "" {
					internalListen = net.JoinHostPort("0.0.0.0", port)
				}
			}

			if !cmd.Flags().Changed("internal-token-file") {
				if envPath := strings.TrimSpace(os.Getenv("RC_DEVICE_INTERNAL_TOKEN_FILE")); envPath != "" {
					internalTokenFile = envPath
				}
			}

			if !cmd.Flags().Changed("token-file") {
				if envPath := strings.TrimSpace(os.Getenv("RC_DEVICE_TOKEN_FILE")); envPath != "" {
					hardwareTokenFile = envPath
				}
			}

			if strings.TrimSpace(model) == "" {
				model = strings.TrimSpace(os.Getenv("RC_DEVICE_MODEL"))
			}

			if strings.TrimSpace(x86simBin) == "" {
				x86simBin = strings.TrimSpace(os.Getenv("RC_X86SIM_BIN"))
			}

			internalToken, err := readTokenFile(internalTokenFile, allowUnauthenticated)
			if err != nil {
				return fmt.Errorf("read internal token file: %w", err)
			}

			var hardwareToken string
			if hardwareListen != "" {
				if strings.TrimSpace(hardwareTokenFile) == "" && !allowUnauthenticated && !cmd.Flags().Changed("hardware-listen") {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "rc-kube serve-device: hardware listener disabled because --token-file / RC_DEVICE_TOKEN_FILE is not set\n")
					hardwareListen = ""
				} else {
					hardwareToken, err = readTokenFile(hardwareTokenFile, allowUnauthenticated)
					if err != nil {
						return fmt.Errorf("read hardware token file: %w", err)
					}
				}
			}

			drvCfg := sandboxdevice.X86SimDriverConfig{
				Model:      model,
				BinaryPath: x86simBin,
				Foldable:   foldable,
				SupportedButtons: []devicev1alpha1.HardwareButton{
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK,
				},
			}
			if foldable {
				drvCfg.HingeMinAngle = 0
				drvCfg.HingeMaxAngle = 180
			}

			tracker := sandboxdevice.NewActivityTracker()
			drv := sandboxdevice.NewX86SimDriver(drvCfg)

			lifecycleOpts := buildDeviceServerOptions(internalToken, allowUnauthenticated, tracker)
			lifecycleSrv, err := sandboxdevice.NewLifecycleServer(drv, lifecycleOpts...)
			if err != nil {
				return fmt.Errorf("create lifecycle gRPC server: %w", err)
			}

			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}

			lifecycleLis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", internalListen)
			if err != nil {
				return fmt.Errorf("listen internal lifecycle gRPC %s: %w", internalListen, err)
			}

			defer func() { _ = lifecycleLis.Close() }()

			errCh := make(chan error, 2)

			go func() {
				errCh <- lifecycleSrv.Serve(lifecycleLis)
			}()

			var hardwareSrv *grpc.Server

			if hardwareListen != "" {
				hwOpts := buildDeviceServerOptions(hardwareToken, allowUnauthenticated, tracker)
				srv, srvErr := sandboxdevice.NewHardwareServer(drv, hwOpts...)
				if srvErr != nil {
					stopGRPCServer(lifecycleSrv)

					return fmt.Errorf("create hardware gRPC server: %w", srvErr)
				}

				hwLis, listenErr := (&net.ListenConfig{}).Listen(ctx, "tcp", hardwareListen)
				if listenErr != nil {
					stopGRPCServer(lifecycleSrv)

					return fmt.Errorf("listen hardware gRPC %s: %w", hardwareListen, listenErr)
				}

				defer func() { _ = hwLis.Close() }()

				hardwareSrv = srv

				go func() {
					errCh <- srv.Serve(hwLis)
				}()
			}

			select {
			case <-ctx.Done():
				stopGRPCServer(lifecycleSrv)
				stopGRPCServer(hardwareSrv)

				return nil
			case serveErr := <-errCh:
				stopGRPCServer(lifecycleSrv)
				stopGRPCServer(hardwareSrv)

				return serveErr
			}
		},
	}

	defaultInternalListen := fmt.Sprintf("0.0.0.0:%d", sandboxdevice.DefaultInternalLifecyclePort)

	cmd.Flags().StringVar(&internalListen, "internal-listen", defaultInternalListen, "Listen address for controller-only DeviceLifecycleService gRPC")
	cmd.Flags().StringVar(&internalTokenFile, "internal-token-file", defaultInternalTokenFile, "Bearer token file for DeviceLifecycleService")
	cmd.Flags().StringVar(&hardwareListen, "hardware-listen", defaultHardwareListen, "Listen address for DeviceHardwareService gRPC (empty to disable)")
	cmd.Flags().StringVar(&hardwareTokenFile, "token-file", "", "Bearer token file for DeviceHardwareService (defaults to RC_DEVICE_TOKEN_FILE)")
	cmd.Flags().StringVar(&model, "model", "", "Device model identifier (defaults to RC_DEVICE_MODEL)")
	cmd.Flags().StringVar(&x86simBin, "x86sim-bin", "", "Path to x86sim binary (defaults to RC_X86SIM_BIN)")
	cmd.Flags().BoolVar(&foldable, "foldable", false, "Enable foldable hinge hardware controls")
	cmd.Flags().BoolVar(&allowUnauthenticated, "allow-unauthenticated", false, "Allow serving without bearer token authentication")

	return cmd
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
