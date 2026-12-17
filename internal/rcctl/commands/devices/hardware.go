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

package devices

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/durationpb"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
)

const defaultHardwareGRPCPort int32 = 44775

func newButtonCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		endpoint string
		hold     time.Duration
	)

	cmd := &cobra.Command{
		Use:   "button NAME BUTTON",
		Short: "Press a physical hardware button on a Device (side, lock, home, volup, voldown, action, mute, back)",
		Example: `  # Short press the Side button
  rcctl devices button ios-dev side

  # Long-press the Side button for 1.5s
  rcctl devices button ios-dev side --hold 1.5s`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			button, err := parseButtonArg(args[1])
			if err != nil {
				return err
			}

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, client devicev1alpha1.DeviceHardwareServiceClient) error {
				req := &devicev1alpha1.PressButtonRequest{
					Button: button,
				}
				if hold > 0 {
					req.HoldDuration = durationpb.New(hold)
				}

				_, err := client.PressButton(ctx, req)
				if err != nil {
					return fmt.Errorf("press button %q: %w", args[1], err)
				}

				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Pressed button %s on Device %s\n", args[1], args[0])

				return nil
			})
		},
	}

	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Explicit DeviceHardwareService gRPC address (defaults to ephemeral port-forward to Pod :44775)")
	cmd.Flags().DurationVar(&hold, "hold", 0, "Optional button hold duration (for example 1.5s)")

	return cmd
}

func newFoldCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		endpoint string
		angle    int32
	)

	cmd := &cobra.Command{
		Use:   "fold NAME [folded|unfolded]",
		Short: "Change foldable chassis posture or hinge angle on a foldable Device",
		Example: `  # Fold a foldable device
  rcctl devices fold ios-dev folded

  # Unfold to a specific hinge angle (degrees)
  rcctl devices fold ios-dev unfolded --angle 120`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var posture devicev1alpha1.FoldPosture

			if len(args) == 2 {
				parsed, err := parseFoldPostureArg(args[1])
				if err != nil {
					return err
				}

				posture = parsed
			}

			var anglePtr *int32
			if cmd.Flags().Changed("angle") {
				anglePtr = &angle
			}

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, client devicev1alpha1.DeviceHardwareServiceClient) error {
				resp, err := client.SetFoldState(ctx, &devicev1alpha1.SetFoldStateRequest{
					Posture:    posture,
					HingeAngle: anglePtr,
				})
				if err != nil {
					return fmt.Errorf("set fold state: %w", err)
				}

				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Set Device %s posture=%s angle=%d\n", args[0], resp.GetPosture().String(), resp.GetCurrentHingeAngle())

				return nil
			})
		},
	}

	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Explicit DeviceHardwareService gRPC address")
	cmd.Flags().Int32Var(&angle, "angle", 0, "Explicit hinge angle in degrees")

	return cmd
}

func newRotateCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var endpoint string

	cmd := &cobra.Command{
		Use:   "rotate NAME ORIENTATION",
		Short: "Rotate a Device chassis (portrait, landscape-left, landscape-right, upside-down)",
		Example: `  # Switch to landscape-left to test regular-width layout
  rcctl devices rotate ios-dev landscape-left

  # Return to portrait
  rcctl devices rotate ios-dev portrait`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			orientation, err := parseOrientationArg(args[1])
			if err != nil {
				return err
			}

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, client devicev1alpha1.DeviceHardwareServiceClient) error {
				resp, err := client.SetOrientation(ctx, &devicev1alpha1.SetOrientationRequest{
					Orientation: orientation,
				})
				if err != nil {
					return fmt.Errorf("set orientation %q: %w", args[1], err)
				}

				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Rotated Device %s to %s\n", args[0], resp.GetOrientation().String())

				return nil
			})
		},
	}

	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Explicit DeviceHardwareService gRPC address")

	return cmd
}

func withHardwareClient(
	ctx context.Context,
	kubeconfigFlags *kubeconfig.Flags,
	deviceName string,
	explicitEndpoint string,
	fn func(context.Context, devicev1alpha1.DeviceHardwareServiceClient) error,
) error {
	clusterClient, namespace, err := cluster.Connect(kubeconfigFlags)
	if err != nil {
		return err
	}

	var dev devicesv1alpha1.Device

	err = clusterClient.Kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: deviceName}, &dev)
	if err != nil {
		return fmt.Errorf("get Device %q: %w", deviceName, err)
	}

	var token string
	if dev.Status.AccessTokenSecretName != "" {
		var sec corev1.Secret

		getErr := clusterClient.Kube.Get(ctx, types.NamespacedName{Namespace: namespace, Name: dev.Status.AccessTokenSecretName}, &sec)
		if getErr == nil {
			token = strings.TrimSpace(string(sec.Data["token"]))
		}
	}

	target := explicitEndpoint
	if target == "" {
		if dev.Status.RuntimePodName == "" {
			return fmt.Errorf("device %q has no running Pod (phase=%s)", deviceName, dev.Status.Phase)
		}

		localAddr, stopPF, pfErr := startEphemeralPortForward(clusterClient, namespace, dev.Status.RuntimePodName, defaultHardwareGRPCPort)
		if pfErr != nil {
			return pfErr
		}

		defer stopPF()

		target = localAddr
	}

	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("connect hardware gRPC %s: %w", target, err)
	}

	defer func() { _ = conn.Close() }()

	callCtx := ctx
	if token != "" {
		callCtx = metadata.AppendToOutgoingContext(callCtx, "authorization", "Bearer "+token)
	}

	return fn(callCtx, devicev1alpha1.NewDeviceHardwareServiceClient(conn))
}

func startEphemeralPortForward(clusterClient *cluster.Client, namespace, podName string, remotePort int32) (string, func(), error) {
	transport, upgrader, err := spdy.RoundTripperFor(clusterClient.Config)
	if err != nil {
		return "", nil, fmt.Errorf("create SPDY transport: %w", err)
	}

	serverURL, err := url.Parse(clusterClient.Config.Host)
	if err != nil {
		return "", nil, fmt.Errorf("parse cluster host URL: %w", err)
	}

	serverURL.Path = fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/portforward", namespace, podName)
	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, serverURL)

	stopCh := make(chan struct{})
	readyCh := make(chan struct{})

	forwarder, err := portforward.New(dialer, []string{fmt.Sprintf("0:%d", remotePort)}, stopCh, readyCh, io.Discard, io.Discard)
	if err != nil {
		return "", nil, fmt.Errorf("create ephemeral port-forwarder: %w", err)
	}

	errCh := make(chan error, 1)

	go func() {
		errCh <- forwarder.ForwardPorts()
	}()

	select {
	case <-readyCh:
		ports, err := forwarder.GetPorts()
		if err != nil || len(ports) == 0 {
			close(stopCh)

			return "", nil, fmt.Errorf("resolve forwarded local port: %w", err)
		}

		return fmt.Sprintf("127.0.0.1:%d", ports[0].Local), func() { close(stopCh) }, nil
	case err := <-errCh:
		return "", nil, fmt.Errorf("port-forward to Pod %q:%d failed: %w", podName, remotePort, err)
	case <-time.After(15 * time.Second):
		close(stopCh)

		return "", nil, fmt.Errorf("timed out waiting for port-forward to Pod %q:%d", podName, remotePort)
	}
}

func parseButtonArg(raw string) (devicev1alpha1.HardwareButton, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "side":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE, nil
	case "lock":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK, nil
	case "home":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME, nil
	case "volup", "volume-up":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP, nil
	case "voldown", "volume-down":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN, nil
	case "action":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION, nil
	case "mute":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE, nil
	case "back":
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK, nil
	default:
		return devicev1alpha1.HardwareButton_HARDWARE_BUTTON_UNSPECIFIED, fmt.Errorf("unknown button %q (expected side, lock, home, volup, voldown, action, mute, or back)", raw)
	}
}

func parseFoldPostureArg(raw string) (devicev1alpha1.FoldPosture, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "folded", "closed":
		return devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, nil
	case "unfolded", "open":
		return devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED, nil
	default:
		return devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, fmt.Errorf("unknown fold posture %q (expected folded or unfolded)", raw)
	}
}

func parseOrientationArg(raw string) (devicev1alpha1.Orientation, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "portrait":
		return devicev1alpha1.Orientation_ORIENTATION_PORTRAIT, nil
	case "landscape-left", "left", "landscape":
		return devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT, nil
	case "landscape-right", "right":
		return devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT, nil
	case "upside-down", "portrait-upside-down":
		return devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN, nil
	default:
		return devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED, fmt.Errorf("unknown orientation %q (expected portrait, landscape-left, landscape-right, or upside-down)", raw)
	}
}
