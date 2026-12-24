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
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/durationpb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rcctl/cli"
	"github.com/nekomeowww/rc/internal/rcctl/cluster"
	"github.com/nekomeowww/rc/internal/rcctl/kubeconfig"
	"github.com/nekomeowww/rc/pkg/output"
)

const (
	defaultHardwareGRPCPort   int32 = podmanifest.DefaultHardwarePort
	defaultHardwareRPCTimeout       = 15 * time.Second
)

type hardwareInfoOutput struct {
	Model             string   `json:"model"`
	Foldable          bool     `json:"foldable"`
	HingeMinAngle     *int32   `json:"hingeMinAngle,omitempty"`
	HingeMaxAngle     *int32   `json:"hingeMaxAngle,omitempty"`
	CurrentHingeAngle *int32   `json:"currentHingeAngle,omitempty"`
	Posture           string   `json:"posture,omitempty"`
	Orientation       string   `json:"orientation"`
	SupportedButtons  []string `json:"supportedButtons"`
}

func newHardwareInfoCommand(kubeconfigFlags *kubeconfig.Flags) *cobra.Command {
	var (
		endpoint string
		outOpts  output.Options
	)

	cmd := &cobra.Command{
		Use:     "hardware-info NAME",
		Aliases: []string{"hw-info", "hwinfo"},
		Short:   "Show physical chassis capabilities and current hardware state of a Device",
		Example: `  # Show device hardware capabilities and posture
  rcctl devices hardware-info ios-dev

  # Emit structured JSON output
  rcctl devices hardware-info ios-dev -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := outOpts.Validate(false)
			if err != nil {
				return err
			}

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, hwClient devicev1alpha1.DeviceHardwareServiceClient) error {
				return runHardwareInfo(ctx, hwClient, outOpts, cmd.OutOrStdout())
			})
		},
	}

	cmd.Flags().StringVar(&endpoint, "endpoint", "", "Explicit DeviceHardwareService gRPC address (defaults to ephemeral port-forward to Pod :44775)")
	outOpts.AddFlags(cmd, false)

	return cmd
}

func runHardwareInfo(
	ctx context.Context,
	hwClient devicev1alpha1.DeviceHardwareServiceClient,
	outOpts output.Options,
	out io.Writer,
) error {
	resp, err := hwClient.GetHardwareInfo(ctx, new(devicev1alpha1.GetHardwareInfoRequest))
	if err != nil {
		return fmt.Errorf("get hardware info: %w", err)
	}

	buttons := make([]string, 0, len(resp.GetSupportedButtons()))
	for _, btn := range resp.GetSupportedButtons() {
		buttons = append(buttons, formatButtonName(btn))
	}

	info := hardwareInfoOutput{
		Model:            resp.GetModel(),
		Foldable:         resp.GetFoldable(),
		Orientation:      formatOrientationName(resp.GetOrientation()),
		SupportedButtons: buttons,
	}

	fields := []output.Field{
		{
			Name:  "Model",
			Value: output.ValueOrDash(info.Model),
		},
		{
			Name:  "Foldable",
			Value: strconv.FormatBool(info.Foldable),
		},
	}

	if resp.GetFoldable() {
		minAngle := resp.GetHingeMinAngle()
		maxAngle := resp.GetHingeMaxAngle()
		curAngle := resp.GetCurrentHingeAngle()

		info.HingeMinAngle = &minAngle
		info.HingeMaxAngle = &maxAngle
		info.CurrentHingeAngle = &curAngle
		info.Posture = formatFoldPostureName(resp.GetPosture())

		fields = append(fields,
			output.Field{
				Name:  "Posture",
				Value: output.ValueOrDash(info.Posture),
			},
			output.Field{
				Name:  "Hinge Angle",
				Value: fmt.Sprintf("%d (range %d..%d)", curAngle, minAngle, maxAngle),
			},
		)
	}

	fields = append(fields,
		output.Field{
			Name:  "Orientation",
			Value: output.ValueOrDash(info.Orientation),
		},
		output.Field{
			Name:  "Buttons",
			Value: output.ValueOrDash(strings.Join(info.SupportedButtons, ",")),
		},
	)

	return outOpts.PrintValueDetails(out, info, fields)
}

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
			if hold < 0 {
				return errors.New("--hold must not be negative")
			}

			button, err := parseButtonArg(args[1])
			if err != nil {
				return err
			}

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, hwClient devicev1alpha1.DeviceHardwareServiceClient) error {
				req := &devicev1alpha1.PressButtonRequest{
					Button: button,
				}
				if hold > 0 {
					req.HoldDuration = durationpb.New(hold)
				}

				_, err := hwClient.PressButton(ctx, req)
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
			req, err := resolveFoldRequest(args, cmd.Flags().Changed("angle"), angle)
			if err != nil {
				return err
			}

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, hwClient devicev1alpha1.DeviceHardwareServiceClient) error {
				resp, err := hwClient.SetFoldState(ctx, req)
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

func resolveFoldRequest(args []string, angleChanged bool, angle int32) (*devicev1alpha1.SetFoldStateRequest, error) {
	if len(args) < 2 && !angleChanged {
		return nil, errors.New("specify a fold posture (folded|unfolded) or --angle")
	}

	req := &devicev1alpha1.SetFoldStateRequest{}

	if len(args) == 2 {
		parsed, err := parseFoldPostureArg(args[1])
		if err != nil {
			return nil, err
		}

		req.Posture = parsed
	}

	if angleChanged {
		value := angle
		req.HingeAngle = &value
	}

	return req, nil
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

			return withHardwareClient(cmd.Context(), kubeconfigFlags, args[0], endpoint, func(ctx context.Context, hwClient devicev1alpha1.DeviceHardwareServiceClient) error {
				resp, err := hwClient.SetOrientation(ctx, &devicev1alpha1.SetOrientationRequest{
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

	err = clusterClient.Kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: deviceName}, &dev)
	if err != nil {
		return fmt.Errorf("get Device %q: %w", deviceName, err)
	}

	token, err := readDeviceAccessToken(ctx, clusterClient.Kube, namespace, deviceName, dev.Status.AccessTokenSecretName)
	if err != nil {
		return err
	}

	target := explicitEndpoint
	if target == "" {
		if dev.Status.RuntimePodName == "" {
			return fmt.Errorf("device %q has no running Pod (phase=%s)", deviceName, dev.Status.Phase)
		}

		localPort, stopPF, pfErr := cli.StartEphemeralPortForward(
			ctx,
			clusterClient,
			namespace,
			dev.Status.RuntimePodName,
			defaultHardwareGRPCPort,
		)
		if pfErr != nil {
			return pfErr
		}

		defer stopPF()

		target = fmt.Sprintf("127.0.0.1:%d", localPort)
	}

	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("connect hardware gRPC %s: %w", target, err)
	}

	defer func() { _ = conn.Close() }()

	callCtx := ctx
	if _, hasDeadline := callCtx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc

		callCtx, cancel = context.WithTimeout(callCtx, defaultHardwareRPCTimeout)
		defer cancel()
	}

	if token != "" {
		callCtx = metadata.AppendToOutgoingContext(callCtx, "authorization", "Bearer "+token)
	}

	return fn(callCtx, devicev1alpha1.NewDeviceHardwareServiceClient(conn))
}

func readDeviceAccessToken(
	ctx context.Context,
	kube client.Client,
	namespace string,
	deviceName string,
	secretName string,
) (string, error) {
	if secretName == "" {
		return "", nil
	}

	var sec corev1.Secret

	err := kube.Get(ctx, client.ObjectKey{Namespace: namespace, Name: secretName}, &sec)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("device %q access token Secret %q not found: %w", deviceName, secretName, err)
		}

		return "", fmt.Errorf("get Device %q access token Secret %q: %w", deviceName, secretName, err)
	}

	return strings.TrimSpace(string(sec.Data["token"])), nil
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

func formatButtonName(btn devicev1alpha1.HardwareButton) string {
	switch btn {
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE:
		return "side"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK:
		return "lock"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME:
		return "home"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP:
		return "volume-up"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN:
		return "volume-down"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION:
		return "action"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE:
		return "mute"
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK:
		return "back"
	default:
		return btn.String()
	}
}

func formatFoldPostureName(posture devicev1alpha1.FoldPosture) string {
	switch posture {
	case devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED:
		return "folded"
	case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED:
		return "unfolded"
	case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED:
		return ""
	default:
		return posture.String()
	}
}

func formatOrientationName(orientation devicev1alpha1.Orientation) string {
	switch orientation {
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT:
		return "portrait"
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT:
		return "landscape-left"
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT:
		return "landscape-right"
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN:
		return "upside-down"
	case devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED:
		return ""
	default:
		return orientation.String()
	}
}
