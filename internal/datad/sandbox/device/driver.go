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
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
)

const (
	maxCLIOutputBytes   = 64 * 1024
	gracefulStopTimeout = 2 * time.Second
)

var (
	// ErrInvalidArgument indicates a caller supplied an unsupported or out-of-range parameter.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrFailedPrecondition indicates the guest or host environment is not in a valid state for the operation.
	ErrFailedPrecondition = errors.New("failed precondition")
	// ErrUnimplemented indicates the hardware capability or operation is not supported by this driver.
	ErrUnimplemented = errors.New("unimplemented")
	// ErrGuestNotRunning indicates no live guest process is available for the requested operation.
	ErrGuestNotRunning = errors.New("guest process is not running")
)

// Driver abstracts in-Pod guest lifecycle and physical chassis hardware actions.
// It intentionally excludes guest UI automation (tap, swipe, type, accessibility).
type Driver interface {
	State() (devicev1alpha1.GuestState, string)
	Start(ctx context.Context) (devicev1alpha1.GuestState, error)
	Stop(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error)
	Reboot(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error)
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
	// opMu serializes lifecycle and hardware CLI operations so Reboot, SetOrientation,
	// and SetFoldState cannot interleave, while mu protects fast state reads (State, HardwareInfo).
	opMu sync.Mutex
	mu   sync.Mutex

	cfg         X86SimDriverConfig
	state       devicev1alpha1.GuestState
	message     string
	cmd         *exec.Cmd
	done        chan struct{}
	stopping    bool
	posture     devicev1alpha1.FoldPosture
	hingeAngle  int32
	orientation devicev1alpha1.Orientation
}

var _ Driver = (*X86SimDriver)(nil)

// NewX86SimDriver creates an X86SimDriver from explicit configuration.
func NewX86SimDriver(cfg X86SimDriverConfig) *X86SimDriver {
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.BinaryPath = strings.TrimSpace(cfg.BinaryPath)
	cfg.SupportedButtons = append([]devicev1alpha1.HardwareButton(nil), cfg.SupportedButtons...)

	posture := devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED
	hingeAngle := int32(0)

	if cfg.Foldable {
		posture = devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED
		hingeAngle = cfg.HingeMaxAngle
	} else {
		cfg.HingeMinAngle = 0
		cfg.HingeMaxAngle = 0
	}

	return &X86SimDriver{
		cfg:         cfg,
		state:       devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
		posture:     posture,
		hingeAngle:  hingeAngle,
		orientation: devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
	}
}

func (d *X86SimDriver) State() (devicev1alpha1.GuestState, string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.state, d.message
}

func (d *X86SimDriver) Start(ctx context.Context) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	return d.startLocked(ctx)
}

func (d *X86SimDriver) Stop(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	return d.stopLocked(ctx, opts...)
}

func (d *X86SimDriver) Reboot(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	_, err := d.stopLocked(ctx, opts...)
	if err != nil {
		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, err
	}

	return d.startLocked(ctx)
}

func (d *X86SimDriver) Pause(_ context.Context) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	d.mu.Lock()
	if d.state == devicev1alpha1.GuestState_GUEST_STATE_PAUSED && d.cmd != nil {
		state := d.state
		d.mu.Unlock()

		return state, nil
	}

	if d.state != devicev1alpha1.GuestState_GUEST_STATE_RUNNING || d.cmd == nil || d.cmd.Process == nil {
		state := d.state
		d.mu.Unlock()

		return state, fmt.Errorf("cannot pause guest in state %s: %w", state, ErrFailedPrecondition)
	}

	pid := d.cmd.Process.Pid
	d.mu.Unlock()

	err := pauseProcessGroup(pid)
	if err != nil {
		return d.currentState(), err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.cmd == nil || d.cmd.Process == nil || d.cmd.Process.Pid != pid || d.state != devicev1alpha1.GuestState_GUEST_STATE_RUNNING {
		return d.state, fmt.Errorf("guest process exited during pause: %w", ErrGuestNotRunning)
	}

	d.state = devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	return d.state, nil
}

func (d *X86SimDriver) Resume(_ context.Context) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	d.mu.Lock()
	if d.state == devicev1alpha1.GuestState_GUEST_STATE_RUNNING && d.cmd != nil && d.cmd.Process != nil {
		state := d.state
		d.mu.Unlock()

		return state, nil
	}

	if d.state != devicev1alpha1.GuestState_GUEST_STATE_PAUSED || d.cmd == nil || d.cmd.Process == nil {
		state := d.state
		d.mu.Unlock()

		return state, fmt.Errorf("cannot resume guest in state %s: %w", state, ErrFailedPrecondition)
	}

	pid := d.cmd.Process.Pid
	d.mu.Unlock()

	err := resumeProcessGroup(pid)
	if err != nil {
		return d.currentState(), err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.cmd == nil || d.cmd.Process == nil || d.cmd.Process.Pid != pid || d.state != devicev1alpha1.GuestState_GUEST_STATE_PAUSED {
		return d.state, fmt.Errorf("guest process exited during resume: %w", ErrGuestNotRunning)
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

func (d *X86SimDriver) PressButton(ctx context.Context, button devicev1alpha1.HardwareButton, hold time.Duration) error {
	if hold < 0 {
		return fmt.Errorf("hold duration must be non-negative: %w", ErrInvalidArgument)
	}

	name, ok := buttonToCLIArg(button)
	if !ok {
		return fmt.Errorf("unsupported hardware button %v: %w", button, ErrInvalidArgument)
	}

	args := []string{
		"ctl",
		"simtouch",
		"button",
		name,
	}
	if hold > 0 {
		args = append(args, strconv.FormatInt(hold.Milliseconds(), 10))
	}

	d.opMu.Lock()
	defer d.opMu.Unlock()

	return d.runCLI(ctx, args...)
}

func (d *X86SimDriver) SetFoldState(ctx context.Context, posture devicev1alpha1.FoldPosture, angle *int32) (*devicev1alpha1.SetFoldStateResponse, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	d.mu.Lock()
	foldable := d.cfg.Foldable
	minAngle := d.cfg.HingeMinAngle
	maxAngle := d.cfg.HingeMaxAngle
	d.mu.Unlock()

	if !foldable {
		return nil, fmt.Errorf("device is not foldable: %w", ErrUnimplemented)
	}

	var targetAngle int32

	targetPosture := posture

	if angle != nil {
		if *angle < minAngle || *angle > maxAngle {
			return nil, fmt.Errorf("hinge_angle %d out of range [%d, %d]: %w", *angle, minAngle, maxAngle, ErrInvalidArgument)
		}

		targetAngle = *angle
		if targetAngle == minAngle {
			targetPosture = devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED
		} else {
			targetPosture = devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED
		}
	} else {
		switch posture {
		case devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED:
			targetAngle = minAngle
		case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED:
			targetAngle = maxAngle
		case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED:
			return nil, fmt.Errorf("posture or hinge_angle is required: %w", ErrInvalidArgument)
		default:
			return nil, fmt.Errorf("unsupported fold posture %v: %w", posture, ErrInvalidArgument)
		}
	}

	// NOTICE: x86sim 0.13.1 X86SimHinge.framework accepts continuous hinge angles via
	// `x86sim ctl simtouch raw "hinge <degrees> <duration_ms>"`. 300ms matches the
	// standard fold/unfold animation duration so SpringBoard completes display relayout.
	const defaultHingeAnimationMillis = 300

	err := d.runCLI(ctx, "ctl", "simtouch", "raw", fmt.Sprintf("hinge %d %d", targetAngle, defaultHingeAnimationMillis))
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.posture = targetPosture
	d.hingeAngle = targetAngle
	d.mu.Unlock()

	return &devicev1alpha1.SetFoldStateResponse{
		Posture:           targetPosture,
		CurrentHingeAngle: targetAngle,
	}, nil
}

func (d *X86SimDriver) SetOrientation(ctx context.Context, orientation devicev1alpha1.Orientation) (*devicev1alpha1.SetOrientationResponse, error) {
	arg, ok := orientationToCLIArg(orientation)
	if !ok {
		return nil, fmt.Errorf("unsupported orientation %v: %w", orientation, ErrInvalidArgument)
	}

	d.opMu.Lock()
	defer d.opMu.Unlock()

	err := d.runCLI(ctx, "ctl", "simtouch", "orientation", arg)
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

func (d *X86SimDriver) startLocked(ctx context.Context) (devicev1alpha1.GuestState, error) {
	err := ctx.Err()
	if err != nil {
		return d.currentState(), err
	}

	d.mu.Lock()
	if d.state == devicev1alpha1.GuestState_GUEST_STATE_RUNNING && d.cmd != nil {
		state := d.state
		d.mu.Unlock()

		return state, nil
	}

	if d.state == devicev1alpha1.GuestState_GUEST_STATE_PAUSED && d.cmd != nil {
		state := d.state
		d.mu.Unlock()

		return state, fmt.Errorf("cannot start guest while paused; resume or stop first: %w", ErrFailedPrecondition)
	}
	d.mu.Unlock()

	bin := d.resolveBinary()
	if bin == "" {
		d.mu.Lock()
		d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
		d.message = "x86sim binary not found"
		state := d.state
		d.mu.Unlock()

		return state, fmt.Errorf("x86sim binary not found: %w", ErrFailedPrecondition)
	}

	args := []string{"boot"}
	if d.cfg.Model != "" {
		args = append(args, "--device", d.cfg.Model)
	}

	// Do NOT bind the long-lived guest process to the Start RPC context; the guest
	// must outlive the RPC call and be terminated explicitly by Stop or process exit.
	cmd := exec.Command(bin, args...) //nolint:gosec,noctx // long-lived guest process intentionally decoupled from RPC ctx
	prepareGuestCommand(cmd)

	err = cmd.Start()
	if err != nil {
		d.mu.Lock()
		d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
		d.message = "failed to start guest process"
		state := d.state
		d.mu.Unlock()

		return state, fmt.Errorf("start guest process: %w", err)
	}

	done := make(chan struct{})

	d.mu.Lock()
	d.cmd = cmd
	d.done = done
	d.stopping = false
	d.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING
	d.message = ""
	d.mu.Unlock()

	go d.reapGuest(cmd, done)

	return devicev1alpha1.GuestState_GUEST_STATE_RUNNING, nil
}

func (d *X86SimDriver) reapGuest(watched *exec.Cmd, watchedDone chan struct{}) {
	waitErr := watched.Wait()

	d.mu.Lock()
	if d.cmd == watched {
		d.cmd = nil
		d.done = nil

		if d.stopping {
			d.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED
			d.message = ""
		} else {
			d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
			if waitErr != nil {
				d.message = fmt.Sprintf("guest process exited: %v", waitErr)
			} else {
				d.message = "guest process exited unexpectedly"
			}
		}

		d.stopping = false
	}
	d.mu.Unlock()

	close(watchedDone)
}

func (d *X86SimDriver) stopLocked(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error) {
	stopCfg := applyStopOptions(opts)

	d.mu.Lock()
	cmd := d.cmd
	done := d.done
	wasPaused := d.state == devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	if cmd == nil || cmd.Process == nil {
		d.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED
		d.message = ""
		d.stopping = false
		d.mu.Unlock()

		return devicev1alpha1.GuestState_GUEST_STATE_STOPPED, nil
	}

	d.stopping = true
	d.mu.Unlock()

	// Skip graceful CLI shutdown when force-stopping or when the guest is SIGSTOP'd
	// (a paused guest cannot handle CLI shutdown commands and would hang until timeout).
	if !stopCfg.force && !wasPaused {
		_ = d.runCLI(ctx, "shutdown")
	}

	select {
	case <-done:
		return d.currentState(), nil
	default:
	}

	if stopCfg.force || wasPaused {
		err := terminateProcessGroup(cmd.Process, true)
		if err != nil {
			return d.currentState(), err
		}
	} else {
		err := terminateProcessGroup(cmd.Process, false)
		if err != nil {
			return d.currentState(), err
		}

		timer := time.NewTimer(gracefulStopTimeout)
		select {
		case <-done:
			timer.Stop()

			return d.currentState(), nil
		case <-ctx.Done():
			timer.Stop()

			return d.currentState(), ctx.Err()
		case <-timer.C:
			killErr := terminateProcessGroup(cmd.Process, true)
			if killErr != nil {
				return d.currentState(), killErr
			}
		}
	}

	select {
	case <-done:
		return d.currentState(), nil
	case <-ctx.Done():
		return d.currentState(), ctx.Err()
	}
}

func (d *X86SimDriver) currentState() devicev1alpha1.GuestState {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.state
}

func (d *X86SimDriver) resolveBinary() string {
	if d.cfg.BinaryPath != "" {
		resolved, err := exec.LookPath(d.cfg.BinaryPath)
		if err == nil {
			return resolved
		}

		return ""
	}

	if envBin := strings.TrimSpace(os.Getenv("X86SIM_BIN")); envBin != "" {
		resolved, err := exec.LookPath(envBin)
		if err == nil {
			return resolved
		}
	}

	candidates := []string{
		"/var/lib/rc-device/x86sim-extract/squashfs-root/AppRun",
		"/opt/x86sim/AppRun",
		"/opt/x86sim/usr/bin/x86sim-bin",
		"/usr/local/bin/x86sim",
		"/usr/local/bin/x86sim-bin",
		"x86sim",
		"x86sim-bin",
	}

	for _, candidate := range candidates {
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
		return fmt.Errorf("x86sim binary not found: %w", ErrFailedPrecondition)
	}

	out := limitedBuffer{
		limit: maxCLIOutputBytes,
	}

	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // binary path comes from explicit driver configuration
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := cmd.Run()
	if err != nil {
		action := "command"
		if len(args) > 0 {
			action = args[0]
		}

		output := strings.TrimSpace(out.String())
		if output != "" {
			return fmt.Errorf("x86sim %s failed: %w (%s)", action, err, output)
		}

		return fmt.Errorf("x86sim %s failed: %w", action, err)
	}

	return nil
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}

	// Always report full write so noisy child processes never fail on EPIPE.
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func buttonToCLIArg(button devicev1alpha1.HardwareButton) (string, bool) {
	switch button {
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE:
		return string(devicedef.HardwareButtonSide), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK:
		return string(devicedef.HardwareButtonLock), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME:
		return string(devicedef.HardwareButtonHome), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP:
		return string(devicedef.HardwareButtonVolumeUp), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN:
		return string(devicedef.HardwareButtonVolumeDown), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION:
		return string(devicedef.HardwareButtonAction), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE:
		return string(devicedef.HardwareButtonMute), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK:
		return string(devicedef.HardwareButtonBack), true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_UNSPECIFIED:
		return "", false
	default:
		return "", false
	}
}

// x86simOrientation is the closed set of orientation names accepted by
// x86sim 0.13.1 `x86sim ctl simtouch orientation <name>`.
type x86simOrientation string

const (
	x86simOrientationPortrait           x86simOrientation = "portrait"
	x86simOrientationLandscapeLeft      x86simOrientation = "landscapeLeft"
	x86simOrientationLandscapeRight     x86simOrientation = "landscapeRight"
	x86simOrientationPortraitUpsideDown x86simOrientation = "portraitUpsideDown"
)

func orientationToCLIArg(orientation devicev1alpha1.Orientation) (string, bool) {
	switch orientation {
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT:
		return string(x86simOrientationPortrait), true
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT:
		return string(x86simOrientationLandscapeLeft), true
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT:
		return string(x86simOrientationLandscapeRight), true
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN:
		return string(x86simOrientationPortraitUpsideDown), true
	case devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED:
		return "", false
	default:
		return "", false
	}
}
