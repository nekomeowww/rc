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

package device

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
)

// Driver abstracts in-Pod guest lifecycle and physical chassis hardware actions.
// It intentionally excludes guest UI automation (tap, swipe, type, accessibility).
type Driver interface {
	State() (devicev1alpha1.GuestState, string)
	Start(ctx context.Context) (devicev1alpha1.GuestState, error)
	Stop(ctx context.Context, force bool) (devicev1alpha1.GuestState, error)
	Reboot(ctx context.Context, force bool) (devicev1alpha1.GuestState, error)
	Pause(ctx context.Context) (devicev1alpha1.GuestState, error)
	Resume(ctx context.Context) (devicev1alpha1.GuestState, error)

	HardwareInfo(ctx context.Context) (*devicev1alpha1.GetHardwareInfoResponse, error)
	PressButton(ctx context.Context, button devicev1alpha1.HardwareButton, hold time.Duration) error
	SetFoldState(ctx context.Context, posture devicev1alpha1.FoldPosture, angle *int32) (*devicev1alpha1.SetFoldStateResponse, error)
	SetOrientation(ctx context.Context, orientation devicev1alpha1.Orientation) (*devicev1alpha1.SetOrientationResponse, error)
}

// X86SimDriverConfig configures X86SimDriver.
type X86SimDriverConfig struct {
	Model            string
	BinaryPath       string
	Foldable         bool
	HingeMinAngle    int32
	HingeMaxAngle    int32
	SupportedButtons []devicev1alpha1.HardwareButton
}

// X86SimDriver drives a rootless x86sim process inside a Device Pod.
type X86SimDriver struct {
	mu          sync.Mutex
	cfg         X86SimDriverConfig
	state       devicev1alpha1.GuestState
	message     string
	cmd         *exec.Cmd
	posture     devicev1alpha1.FoldPosture
	hingeAngle  int32
	orientation devicev1alpha1.Orientation
}

var _ Driver = (*X86SimDriver)(nil)

// NewX86SimDriver creates an X86SimDriver with lazy binary resolution.
func NewX86SimDriver(cfg X86SimDriverConfig) *X86SimDriver {
	if cfg.Model == "" {
		cfg.Model = strings.TrimSpace(os.Getenv("RC_DEVICE_MODEL"))
	}

	posture := devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED
	if cfg.Foldable {
		posture = devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED
	}

	return &X86SimDriver{
		cfg:         cfg,
		state:       devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
		posture:     posture,
		hingeAngle:  cfg.HingeMaxAngle,
		orientation: devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
	}
}

func (d *X86SimDriver) State() (devicev1alpha1.GuestState, string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.state, d.message
}

func (d *X86SimDriver) Start(ctx context.Context) (devicev1alpha1.GuestState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.state == devicev1alpha1.GuestState_GUEST_STATE_RUNNING {
		return d.state, nil
	}

	bin := d.resolveBinary()
	if bin == "" {
		d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
		d.message = "x86sim binary not found"

		return d.state, status.Error(codes.FailedPrecondition, d.message) //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	args := []string{"boot"}
	if d.cfg.Model != "" {
		args = append(args, "--device", d.cfg.Model)
	}

	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // binary path comes from trusted container config/env

	err := cmd.Start()
	if err != nil {
		d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
		d.message = err.Error()

		return d.state, fmt.Errorf("start x86sim: %w", err)
	}

	d.cmd = cmd
	d.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING
	d.message = ""

	return d.state, nil
}

func (d *X86SimDriver) Stop(ctx context.Context, force bool) (devicev1alpha1.GuestState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.cmd != nil && d.cmd.Process != nil {
		if !force {
			_ = d.runCLI(ctx, "shutdown")
		}

		_ = d.cmd.Process.Kill()
		_, _ = d.cmd.Process.Wait()
		d.cmd = nil
	}

	d.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED
	d.message = ""

	return d.state, nil
}

func (d *X86SimDriver) Reboot(ctx context.Context, force bool) (devicev1alpha1.GuestState, error) {
	_, err := d.Stop(ctx, force)
	if err != nil {
		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, err
	}

	return d.Start(ctx)
}

func (d *X86SimDriver) Pause(_ context.Context) (devicev1alpha1.GuestState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.state == devicev1alpha1.GuestState_GUEST_STATE_PAUSED {
		return d.state, nil
	}

	if d.cmd != nil && d.cmd.Process != nil {
		err := pausePID(d.cmd.Process.Pid)
		if err != nil {
			return d.state, err
		}
	}

	d.state = devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	return d.state, nil
}

func (d *X86SimDriver) Resume(_ context.Context) (devicev1alpha1.GuestState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.state != devicev1alpha1.GuestState_GUEST_STATE_PAUSED {
		return d.state, nil
	}

	if d.cmd != nil && d.cmd.Process != nil {
		err := resumePID(d.cmd.Process.Pid)
		if err != nil {
			return d.state, err
		}
	}

	d.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	return d.state, nil
}

func (d *X86SimDriver) HardwareInfo(_ context.Context) (*devicev1alpha1.GetHardwareInfoResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	buttons := append([]devicev1alpha1.HardwareButton(nil), d.cfg.SupportedButtons...)

	return &devicev1alpha1.GetHardwareInfoResponse{
		Model:             d.cfg.Model,
		Foldable:          d.cfg.Foldable,
		HingeMinAngle:     d.cfg.HingeMinAngle,
		HingeMaxAngle:     d.cfg.HingeMaxAngle,
		CurrentHingeAngle: d.hingeAngle,
		Posture:           d.posture,
		Orientation:       d.orientation,
		SupportedButtons:  buttons,
	}, nil
}

func (d *X86SimDriver) PressButton(ctx context.Context, button devicev1alpha1.HardwareButton, _ time.Duration) error {
	name, ok := buttonToCLIArg(button)
	if !ok {
		return status.Errorf(codes.InvalidArgument, "unsupported hardware button %v", button)
	}

	return d.runCLI(ctx, "button", name)
}

func (d *X86SimDriver) SetFoldState(ctx context.Context, posture devicev1alpha1.FoldPosture, angle *int32) (*devicev1alpha1.SetFoldStateResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.cfg.Foldable {
		return nil, status.Error(codes.Unimplemented, "device is not foldable") //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	targetAngle := d.hingeAngle
	targetPosture := posture

	if angle != nil {
		if *angle < d.cfg.HingeMinAngle || *angle > d.cfg.HingeMaxAngle {
			return nil, status.Errorf(codes.InvalidArgument, "hinge_angle %d out of range [%d, %d]", *angle, d.cfg.HingeMinAngle, d.cfg.HingeMaxAngle)
		}

		targetAngle = *angle
		if targetAngle == d.cfg.HingeMinAngle {
			targetPosture = devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED
		} else {
			targetPosture = devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED
		}
	} else {
		switch posture {
		case devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED:
			targetAngle = d.cfg.HingeMinAngle
		case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED:
			targetAngle = d.cfg.HingeMaxAngle
		case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED:
			return nil, status.Error(codes.InvalidArgument, "posture or hinge_angle is required") //nolint:wrapcheck // gRPC status error must not be wrapped
		}
	}

	arg := "unfold"
	if targetPosture == devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED {
		arg = "fold"
	}

	err := d.runCLI(ctx, arg)
	if err != nil {
		return nil, err
	}

	d.posture = targetPosture
	d.hingeAngle = targetAngle

	return &devicev1alpha1.SetFoldStateResponse{
		Posture:           d.posture,
		CurrentHingeAngle: d.hingeAngle,
	}, nil
}

func (d *X86SimDriver) SetOrientation(ctx context.Context, orientation devicev1alpha1.Orientation) (*devicev1alpha1.SetOrientationResponse, error) {
	arg, ok := orientationToCLIArg(orientation)
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "unsupported orientation %v", orientation)
	}

	err := d.runCLI(ctx, "rotate", arg)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.orientation = orientation
	d.mu.Unlock()

	return &devicev1alpha1.SetOrientationResponse{
		Orientation: orientation,
	}, nil
}

func (d *X86SimDriver) resolveBinary() string {
	if d.cfg.BinaryPath != "" {
		return d.cfg.BinaryPath
	}

	candidates := []string{
		os.Getenv("RC_X86SIM_BIN"),
		"/opt/x86sim/usr/bin/x86sim-bin",
		"/usr/local/bin/x86sim-bin",
		"x86sim-bin",
	}

	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}

		resolved, err := exec.LookPath(candidate)
		if err == nil {
			return resolved
		}
	}

	return ""
}

func (d *X86SimDriver) runCLI(ctx context.Context, args ...string) error {
	bin := d.resolveBinary()
	if bin == "" {
		return status.Error(codes.FailedPrecondition, "x86sim binary not found") //nolint:wrapcheck // gRPC status error must not be wrapped
	}

	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // binary path comes from trusted container config/env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run %s %v: %w (%s)", bin, args, err, strings.TrimSpace(string(out)))
	}

	return nil
}

func buttonToCLIArg(button devicev1alpha1.HardwareButton) (string, bool) {
	switch button {
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE:
		return "side", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK:
		return "lock", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME:
		return "home", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP:
		return "volup", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN:
		return "voldown", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION:
		return "action", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE:
		return "mute", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK:
		return "back", true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_UNSPECIFIED:
		return "", false
	default:
		return "", false
	}
}

func orientationToCLIArg(orientation devicev1alpha1.Orientation) (string, bool) {
	switch orientation {
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT:
		return "portrait", true
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT:
		return "landscape-left", true
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT:
		return "landscape-right", true
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN:
		return "portrait-upside-down", true
	case devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED:
		return "", false
	default:
		return "", false
	}
}
