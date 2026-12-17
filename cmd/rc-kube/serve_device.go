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
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	sandboxdevice "github.com/nekomeowww/rc/internal/datad/sandbox/device"
)

func newServeDeviceCommand() *cobra.Command {
	var (
		internalListen    string
		internalTokenFile string
		hardwareListen    string
		hardwareTokenFile string
		model             string
		foldable          bool
	)

	cmd := &cobra.Command{
		Use:   "serve-device",
		Short: "Serve internal DeviceLifecycleService and optional DeviceHardwareService gRPC endpoints",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			internalToken, err := readOptionalTokenFile(internalTokenFile)
			if err != nil {
				return fmt.Errorf("read internal token file: %w", err)
			}

			hardwareToken, err := readOptionalTokenFile(hardwareTokenFile)
			if err != nil {
				return fmt.Errorf("read hardware token file: %w", err)
			}

			tracker := sandboxdevice.NewActivityTracker()
			drv := sandboxdevice.NewX86SimDriver(sandboxdevice.X86SimDriverConfig{
				Model:         model,
				Foldable:      foldable,
				HingeMinAngle: 0,
				HingeMaxAngle: 180,
				SupportedButtons: []devicev1alpha1.HardwareButton{
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN,
					devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION,
				},
			})

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			lifecycleSrv := sandboxdevice.NewLifecycleGRPCServer(internalToken, drv, tracker)

			lifecycleLis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", internalListen)
			if err != nil {
				return fmt.Errorf("listen internal lifecycle gRPC %s: %w", internalListen, err)
			}

			defer func() { _ = lifecycleLis.Close() }()

			errCh := make(chan error, 2)

			go func() {
				errCh <- lifecycleSrv.Serve(lifecycleLis)
			}()

			var hardwareSrv interface{ GracefulStop() }

			if hardwareListen != "" {
				srv := sandboxdevice.NewHardwareGRPCServer(hardwareToken, drv, tracker)

				hwLis, listenErr := (&net.ListenConfig{}).Listen(ctx, "tcp", hardwareListen)
				if listenErr != nil {
					lifecycleSrv.GracefulStop()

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
				lifecycleSrv.GracefulStop()
				if hardwareSrv != nil {
					hardwareSrv.GracefulStop()
				}

				return nil
			case serveErr := <-errCh:
				lifecycleSrv.GracefulStop()
				if hardwareSrv != nil {
					hardwareSrv.GracefulStop()
				}

				return serveErr
			}
		},
	}

	cmd.Flags().StringVar(&internalListen, "internal-listen", "0.0.0.0:44774", "Listen address for controller-only DeviceLifecycleService gRPC")
	cmd.Flags().StringVar(&internalTokenFile, "internal-token-file", "/run/rc-internal/token", "Bearer token file for DeviceLifecycleService")
	cmd.Flags().StringVar(&hardwareListen, "hardware-listen", "0.0.0.0:44775", "Listen address for DeviceHardwareService gRPC (empty to disable)")
	cmd.Flags().StringVar(&hardwareTokenFile, "token-file", "", "Bearer token file for DeviceHardwareService")
	cmd.Flags().StringVar(&model, "model", "", "Device model identifier (defaults to RC_DEVICE_MODEL)")
	cmd.Flags().BoolVar(&foldable, "foldable", false, "Enable foldable hinge hardware controls")

	return cmd
}

func readOptionalTokenFile(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}

	data, err := os.ReadFile(path) //nolint:gosec // operator-configured token path
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}

		return "", fmt.Errorf("read %s: %w", path, err)
	}

	return strings.TrimSpace(string(data)), nil
}

var _ = context.Background
