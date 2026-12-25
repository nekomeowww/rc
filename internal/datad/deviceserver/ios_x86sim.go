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
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/samber/lo"

	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	"github.com/nekomeowww/rc/pkg/x86sim"
)

const (
	gracefulStopTimeout = 2 * time.Second

	// defaultSWCDBootstrapTimeout bounds one com.apple.swcd bootstrap attempt,
	// which runs up to three short launchctl commands in the guest.
	defaultSWCDBootstrapTimeout = time.Minute

	// DefaultHingeMinAngle is the folded hinge angle default for foldable x86sim devices.
	DefaultHingeMinAngle int32 = 0
	// DefaultHingeMaxAngle is the unfolded hinge angle default for foldable x86sim devices.
	DefaultHingeMaxAngle int32 = 180
)

// DefaultX86SimButtons returns the physical hardware buttons supported by X86SimDriver.
func DefaultX86SimButtons() []devicev1alpha1.HardwareButton {
	return []devicev1alpha1.HardwareButton{
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE,
		devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK,
	}
}

// X86SimDriverConfig configures X86SimDriver.
type X86SimDriverConfig struct {
	Model             string
	BinaryPath        string
	DataDir           string
	CacheDir          string
	DeviceDir         string
	RuntimeBuild      string
	Fidelity          x86sim.Fidelity
	DisplayPort       int32
	DisplayListenHost string
	ActivityTracker   *ActivityTracker
	AssetLinks        []x86sim.AssetLink
	Output            io.Writer
	Foldable          bool
	HingeMinAngle     int32
	HingeMaxAngle     int32
	SupportedButtons  []devicev1alpha1.HardwareButton
	// Listen binds the display proxy port and the loopback port handed to
	// x86sim serve. Nil uses net.ListenConfig.Listen.
	Listen func(ctx context.Context, network, address string) (net.Listener, error)
}

// X86SimDriver drives a rootless x86sim process inside a Device Pod using pkg/x86sim.
type X86SimDriver struct {
	// opMu serializes lifecycle and hardware CLI operations so Reboot, SetOrientation,
	// and SetFoldState cannot interleave, while mu protects fast state reads (State, HardwareInfo).
	opMu sync.Mutex
	mu   sync.Mutex

	cfg          X86SimDriverConfig
	client       *x86sim.Client
	state        devicev1alpha1.GuestState
	message      string
	cmd          *exec.Cmd
	done         chan struct{}
	serveCmd     *exec.Cmd
	serveDone    chan struct{}
	displayProxy *DisplayStreamProxy
	bootCancel   context.CancelFunc
	stopping     bool
	claimed      bool
	posture      devicev1alpha1.FoldPosture
	hingeAngle   int32
	orientation  devicev1alpha1.Orientation

	// swcd belongs to the current boot. mu protects the pointer.
	swcd        *swcdBootstrap
	swcdTimeout time.Duration
}

// swcdBootstrap tracks the com.apple.swcd bootstrap of one guest boot. Each boot
// has its own value, so an attempt that hangs never blocks the next boot.
type swcdBootstrap struct {
	// mu serializes attempts, so that a second attempt finds the loaded job.
	mu sync.Mutex
	// done is true after an attempt succeeded.
	done atomic.Bool
}

var _ Driver = (*X86SimDriver)(nil)

// NewX86SimDriver creates an X86SimDriver from explicit configuration.
func NewX86SimDriver(cfg X86SimDriverConfig) *X86SimDriver {
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.BinaryPath = strings.TrimSpace(cfg.BinaryPath)
	cfg.DataDir = strings.TrimSpace(cfg.DataDir)
	cfg.CacheDir = strings.TrimSpace(cfg.CacheDir)
	cfg.DeviceDir = strings.TrimSpace(cfg.DeviceDir)
	cfg.RuntimeBuild = strings.TrimSpace(cfg.RuntimeBuild)
	cfg.DisplayListenHost = strings.TrimSpace(cfg.DisplayListenHost)
	cfg.AssetLinks = append([]x86sim.AssetLink(nil), cfg.AssetLinks...)

	if cfg.Listen == nil {
		cfg.Listen = (&net.ListenConfig{}).Listen
	}

	if len(cfg.SupportedButtons) == 0 {
		cfg.SupportedButtons = DefaultX86SimButtons()
	} else {
		cfg.SupportedButtons = append([]devicev1alpha1.HardwareButton(nil), cfg.SupportedButtons...)
	}

	posture := devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED
	hingeAngle := int32(0)

	if cfg.Foldable {
		if cfg.HingeMaxAngle == 0 && cfg.HingeMinAngle == 0 {
			cfg.HingeMinAngle = DefaultHingeMinAngle
			cfg.HingeMaxAngle = DefaultHingeMaxAngle
		}

		posture = devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED
		hingeAngle = cfg.HingeMaxAngle
	} else {
		cfg.HingeMinAngle = 0
		cfg.HingeMaxAngle = 0
	}

	client := x86sim.NewClient(
		x86sim.WithBinaryPath(cfg.BinaryPath),
		x86sim.WithDataDir(cfg.DataDir),
		x86sim.WithCacheDir(cfg.CacheDir),
		x86sim.WithDeviceDir(cfg.DeviceDir),
		x86sim.WithOutput(cfg.Output),
	)

	return &X86SimDriver{
		cfg:         cfg,
		client:      client,
		state:       devicev1alpha1.GuestState_GUEST_STATE_STOPPED,
		posture:     posture,
		hingeAngle:  hingeAngle,
		orientation: devicev1alpha1.Orientation_ORIENTATION_PORTRAIT,
		swcd:        &swcdBootstrap{},
		swcdTimeout: defaultSWCDBootstrapTimeout,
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

	return d.pauseLocked(false)
}

// PauseIfUnclaimed freezes the guest for WarmPool standby unless Resume has
// already been called (indicating a Device claimed the warm Pod while WaitReady
// was still in flight).
func (d *X86SimDriver) PauseIfUnclaimed(_ context.Context) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	return d.pauseLocked(true)
}

func (d *X86SimDriver) Resume(_ context.Context) (devicev1alpha1.GuestState, error) {
	d.opMu.Lock()
	defer d.opMu.Unlock()

	d.mu.Lock()
	d.claimed = true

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
	servePID := processPID(d.serveCmd)
	d.mu.Unlock()

	err := resumeProcessGroup(pid)
	if err != nil {
		return d.currentState(), err
	}

	if servePID > 0 {
		_ = resumeProcessGroup(servePID)
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.cmd == nil || d.cmd.Process == nil || d.cmd.Process.Pid != pid || d.state != devicev1alpha1.GuestState_GUEST_STATE_PAUSED {
		return d.state, fmt.Errorf("guest process exited during resume: %w", ErrGuestNotRunning)
	}

	d.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING

	if !d.swcd.done.Load() {
		d.startPostBootBootstrapLocked()
	}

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

	mapped, ok := mapHardwareButton(button)
	if !ok {
		return fmt.Errorf("unsupported hardware button %v: %w", button, ErrInvalidArgument)
	}

	d.opMu.Lock()
	defer d.opMu.Unlock()

	return mapX86SimError(d.client.PressButton(ctx, mapped, hold))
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

	targetPosture, targetAngle, err := resolveFoldTarget(posture, angle, minAngle, maxAngle)
	if err != nil {
		return nil, err
	}

	err = mapX86SimError(d.client.SetHingeAngle(ctx, targetAngle, x86sim.DefaultHingeAnimation))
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
	mapped, ok := mapOrientation(orientation)
	if !ok {
		return nil, fmt.Errorf("unsupported orientation %v: %w", orientation, ErrInvalidArgument)
	}

	d.opMu.Lock()
	defer d.opMu.Unlock()

	err := mapX86SimError(d.client.SetOrientation(ctx, mapped))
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

// WaitReady blocks until the booted iOS simulator renders its home screen or
// ctx is canceled, and ensures post-boot system daemons (such as com.apple.swcd)
// are bootstrapped before WarmPool replicas freeze with Pause.
func (d *X86SimDriver) WaitReady(ctx context.Context, timeout time.Duration) error {
	d.mu.Lock()
	swcd := d.swcd
	d.mu.Unlock()

	err := mapX86SimError(d.client.WaitHome(ctx, timeout))
	if err != nil {
		return err
	}

	d.ensureSWCDWithWarning(ctx, swcd)

	return nil
}

// startPostBootBootstrapLocked bootstraps system daemons in the background once
// the home screen appears. Pause, Stop, and the guest exit cancel it with
// bootCancel. The caller holds mu.
func (d *X86SimDriver) startPostBootBootstrapLocked() {
	if d.bootCancel != nil {
		d.bootCancel()
	}

	ctx, cancel := context.WithCancel(context.Background())
	d.bootCancel = cancel

	go d.runPostBootBootstrap(ctx, d.swcd)
}

func (d *X86SimDriver) runPostBootBootstrap(ctx context.Context, swcd *swcdBootstrap) {
	err := d.client.WaitHome(ctx, x86sim.DefaultWaitHomeTimeout)
	if err != nil {
		return
	}

	d.ensureSWCDWithWarning(ctx, swcd)
}

func (d *X86SimDriver) ensureSWCDWithWarning(ctx context.Context, swcd *swcdBootstrap) {
	err := d.ensureSWCDOnce(ctx, swcd)
	if err != nil && ctx.Err() == nil && d.cfg.Output != nil {
		_, _ = fmt.Fprintf(d.cfg.Output, "device Module: warning: bootstrap %s failed: %v\n", x86sim.SWCDLabel, err)
	}
}

func (d *X86SimDriver) ensureSWCDOnce(ctx context.Context, swcd *swcdBootstrap) error {
	swcd.mu.Lock()
	defer swcd.mu.Unlock()

	d.mu.Lock()
	running := d.state == devicev1alpha1.GuestState_GUEST_STATE_RUNNING && d.swcd == swcd
	d.mu.Unlock()

	if !running {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, d.swcdTimeout)
	defer cancel()

	err := d.client.EnsureSWCD(ctx)
	if err != nil {
		return err
	}

	swcd.done.Store(true)

	return nil
}

func (d *X86SimDriver) pauseLocked(skipIfClaimed bool) (devicev1alpha1.GuestState, error) {
	d.mu.Lock()
	if skipIfClaimed && d.claimed {
		state := d.state
		d.mu.Unlock()

		return state, nil
	}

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
	servePID := processPID(d.serveCmd)
	proxy := d.displayProxy
	bootCancel := d.bootCancel
	d.bootCancel = nil
	d.mu.Unlock()

	if bootCancel != nil {
		bootCancel()
	}

	err := pauseProcessGroup(pid)
	if err != nil {
		return d.currentState(), err
	}

	if servePID > 0 {
		_ = pauseProcessGroup(servePID)
	}

	if proxy != nil {
		proxy.CloseConnections()
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if d.cmd == nil || d.cmd.Process == nil || d.cmd.Process.Pid != pid || d.state != devicev1alpha1.GuestState_GUEST_STATE_RUNNING {
		return d.state, fmt.Errorf("guest process exited during pause: %w", ErrGuestNotRunning)
	}

	d.state = devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	return d.state, nil
}

func (d *X86SimDriver) setStatus(state devicev1alpha1.GuestState, message string) {
	d.mu.Lock()
	d.state = state
	d.message = message
	d.mu.Unlock()
}

func (d *X86SimDriver) ensureProvisioned(ctx context.Context) error {
	cacheErr := d.client.ReconcileCacheVersion(ctx)
	if cacheErr != nil {
		return cacheErr
	}

	dataDir := d.client.DataDir()

	if len(d.cfg.AssetLinks) > 0 {
		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_BOOTING, "Linking device assets")

		err := x86sim.EnsureAssetLinks(d.cfg.AssetLinks, dataDir)
		if err != nil {
			return fmt.Errorf("prepare device assets: %w", err)
		}
	}

	deviceDir := x86sim.ResolveDeviceDir(d.cfg.DeviceDir, dataDir, d.cfg.Model)
	if deviceDir != "" {
		d.client.SetDeviceDir(deviceDir)
	}

	if dataDir == "" {
		return nil
	}

	if !x86sim.HasProvisionedDevice(deviceDir) && d.cfg.Model != "" {
		err := d.provisionDevice(ctx, dataDir)
		if err != nil {
			return err
		}
	}

	if d.cfg.Fidelity != "" {
		err := d.client.SetFidelity(ctx, d.cfg.Fidelity)
		if err != nil {
			return fmt.Errorf("set simulator fidelity %q: %w", d.cfg.Fidelity, mapX86SimError(err))
		}
	}

	return nil
}

func (d *X86SimDriver) provisionDevice(ctx context.Context, dataDir string) error {
	if !d.hasInstalledRuntime(ctx, dataDir) {
		if d.cfg.RuntimeBuild == "" {
			return fmt.Errorf(
				"no installed iOS simulator runtime in %s and no runtimeBuild configured on DeviceDefinition: %w",
				dataDir,
				ErrFailedPrecondition,
			)
		}

		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_BOOTING, "Fetching iOS simulator runtime "+d.cfg.RuntimeBuild)

		err := d.client.FetchRuntime(ctx, d.cfg.RuntimeBuild)
		if err != nil {
			return fmt.Errorf("fetch iOS runtime %s: %w", d.cfg.RuntimeBuild, mapX86SimError(err))
		}
	}

	d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_BOOTING, "Creating simulator device "+d.cfg.Model)

	createdDir, err := d.client.CreateDevice(ctx, d.cfg.Model, x86sim.SanitizeDeviceSlug(d.cfg.Model))
	if err != nil {
		return fmt.Errorf("create simulator device %q: %w", d.cfg.Model, mapX86SimError(err))
	}

	if createdDir != "" {
		d.client.SetDeviceDir(createdDir)
	}

	return nil
}

// hasInstalledRuntime reports whether the simulator runtime is ready for
// `x86sim device create`. With a configured runtimeBuild, the x86sim catalog
// decides, because an interrupted fetch leaves a runtime directory behind that
// the directory check cannot tell from an unpacked one. Without a build, or
// when the catalog cannot be read (for example an x86sim release without
// `runtime list --json`), it falls back to the runtimes directory.
func (d *X86SimDriver) hasInstalledRuntime(ctx context.Context, dataDir string) bool {
	if d.cfg.RuntimeBuild == "" {
		return x86sim.HasInstalledRuntime(dataDir)
	}

	// This driver only runs iOS simulators; DeviceDefinition has no platform field.
	runtimes, err := d.client.ListRuntimes(ctx, x86sim.PlatformIOS)
	if err != nil {
		if d.cfg.Output != nil {
			_, _ = fmt.Fprintf(d.cfg.Output, "device Module: warning: list iOS runtimes failed, checking %s/runtimes instead: %v\n", dataDir, err)
		}

		return x86sim.HasInstalledRuntime(dataDir)
	}

	found, ok := lo.Find(runtimes, func(entry x86sim.Runtime) bool {
		return entry.Build == d.cfg.RuntimeBuild
	})

	return ok && found.Downloaded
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

	staleServeCmd := d.serveCmd
	staleServeDone := d.serveDone
	staleProxy := d.displayProxy
	d.mu.Unlock()

	closeDisplayProxy(staleProxy)
	stopCompanion(ctx, staleServeCmd, staleServeDone, true)

	ctxErr := ctx.Err()
	if ctxErr != nil {
		return d.currentState(), ctxErr
	}

	_, binErr := d.client.ResolveBinary()
	if binErr != nil {
		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_FAILED, "x86sim binary not found")

		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, mapX86SimError(binErr)
	}

	d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_BOOTING, "Preparing device runtime")

	err = d.ensureProvisioned(ctx)
	if err != nil {
		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_FAILED, err.Error())

		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, err
	}

	d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_BOOTING, "Starting x86sim simulator")

	cmd, err := d.client.BuildBootCommand()
	if err != nil {
		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_FAILED, err.Error())

		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, mapX86SimError(err)
	}

	prepareGuestCommand(cmd)

	err = cmd.Start()
	if err != nil {
		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_FAILED, "failed to start guest process")

		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, fmt.Errorf("start guest process: %w", err)
	}

	done := make(chan struct{})

	serveCmd, serveDone, displayProxy, serveErr := d.startDisplayServer(cmd)
	if serveErr != nil {
		d.setStatus(devicev1alpha1.GuestState_GUEST_STATE_FAILED, "failed to start display server")

		return devicev1alpha1.GuestState_GUEST_STATE_FAILED, serveErr
	}

	d.mu.Lock()
	d.cmd = cmd
	d.done = done
	d.serveCmd = serveCmd
	d.serveDone = serveDone
	d.displayProxy = displayProxy
	d.swcd = &swcdBootstrap{}
	d.startPostBootBootstrapLocked()
	d.stopping = false
	d.state = devicev1alpha1.GuestState_GUEST_STATE_RUNNING
	d.message = ""
	d.orientation = devicev1alpha1.Orientation_ORIENTATION_PORTRAIT
	if d.cfg.Foldable {
		d.posture = devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED
		d.hingeAngle = d.cfg.HingeMaxAngle
	}
	d.mu.Unlock()

	go d.reapGuest(cmd, done)

	if serveCmd != nil {
		go d.reapCompanion(serveCmd, serveDone)
	}

	return devicev1alpha1.GuestState_GUEST_STATE_RUNNING, nil
}

func (d *X86SimDriver) startDisplayServer(guestCmd *exec.Cmd) (*exec.Cmd, chan struct{}, *DisplayStreamProxy, error) {
	if d.cfg.DisplayPort <= 0 {
		return nil, nil, nil, nil
	}

	listenHost := cmp.Or(d.cfg.DisplayListenHost, "0.0.0.0")
	publicAddr := net.JoinHostPort(listenHost, strconv.Itoa(int(d.cfg.DisplayPort)))

	if d.cfg.ActivityTracker == nil {
		serve, err := d.startServeProcess(publicAddr, guestCmd)
		if err != nil {
			return nil, nil, nil, err
		}

		return serve, make(chan struct{}), nil, nil
	}

	// Bind the external display port before allocating the ephemeral loopback
	// upstream port so the kernel never hands out DisplayPort as upstreamAddr.
	publicListener, err := d.cfg.Listen(context.Background(), "tcp", publicAddr)
	if err != nil {
		_ = terminateProcessGroup(guestCmd.Process, true)
		_ = guestCmd.Wait()

		return nil, nil, nil, fmt.Errorf("listen display stream proxy %s: %w", publicAddr, err)
	}

	upstreamAddr, err := d.allocateLoopbackAddr()
	if err != nil {
		_ = publicListener.Close()
		_ = terminateProcessGroup(guestCmd.Process, true)
		_ = guestCmd.Wait()

		return nil, nil, nil, err
	}

	serve, err := d.startServeProcess(upstreamAddr, guestCmd)
	if err != nil {
		_ = publicListener.Close()

		return nil, nil, nil, err
	}

	proxy, err := NewDisplayStreamProxy(
		"",
		upstreamAddr,
		d.cfg.ActivityTracker,
		WithStreamProxyListener(publicListener),
	)
	if err != nil {
		_ = publicListener.Close()
		_ = terminateProcessGroup(serve.Process, true)
		_ = serve.Wait()
		_ = terminateProcessGroup(guestCmd.Process, true)
		_ = guestCmd.Wait()

		return nil, nil, nil, fmt.Errorf("start display stream proxy: %w", err)
	}

	return serve, make(chan struct{}), proxy, nil
}

func (d *X86SimDriver) startServeProcess(listenAddr string, guestCmd *exec.Cmd) (*exec.Cmd, error) {
	serve, err := d.client.BuildServeCommand(listenAddr)
	if err != nil {
		_ = terminateProcessGroup(guestCmd.Process, true)
		_ = guestCmd.Wait()

		return nil, fmt.Errorf("build display server command: %w", mapX86SimError(err))
	}

	prepareGuestCommand(serve)

	err = serve.Start()
	if err != nil {
		_ = terminateProcessGroup(guestCmd.Process, true)
		_ = guestCmd.Wait()

		return nil, fmt.Errorf("start display server: %w", err)
	}

	return serve, nil
}

// allocateLoopbackAddr picks a free loopback port for x86sim serve, which
// binds it in its own process.
//
// NOTICE: the port is free between this close and the serve process's bind,
// so another process can take it first. x86sim serve accepts only an
// address, not an inherited socket, so the window cannot be closed here.
func (d *X86SimDriver) allocateLoopbackAddr() (string, error) {
	ln, err := d.cfg.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("allocate loopback display port: %w", err)
	}

	addr := ln.Addr().String()
	err = ln.Close()
	if err != nil {
		return "", fmt.Errorf("release loopback display port %s: %w", addr, err)
	}

	return addr, nil
}

func closeDisplayProxy(proxy *DisplayStreamProxy) {
	if proxy != nil {
		_ = proxy.Close()
	}
}

func (d *X86SimDriver) reapCompanion(watched *exec.Cmd, watchedDone chan struct{}) {
	waitErr := watched.Wait()

	var (
		killGuest  *exec.Cmd
		closeProxy *DisplayStreamProxy
	)

	d.mu.Lock()
	if d.serveCmd == watched {
		closeProxy = d.displayProxy
		if !d.stopping && (d.state == devicev1alpha1.GuestState_GUEST_STATE_RUNNING || d.state == devicev1alpha1.GuestState_GUEST_STATE_PAUSED) {
			d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
			if waitErr != nil {
				d.message = fmt.Sprintf("display server exited: %v", waitErr)
			} else {
				d.message = "display server exited unexpectedly"
			}

			killGuest = d.cmd
		}
	}
	d.mu.Unlock()

	closeDisplayProxy(closeProxy)

	d.mu.Lock()
	if d.serveCmd == watched {
		d.serveCmd = nil
		d.serveDone = nil
		if d.displayProxy == closeProxy {
			d.displayProxy = nil
		}
	}
	d.mu.Unlock()

	if killGuest != nil && killGuest.Process != nil {
		_ = terminateProcessGroup(killGuest.Process, true)
	}

	close(watchedDone)
}

func (d *X86SimDriver) reapGuest(watched *exec.Cmd, watchedDone chan struct{}) {
	waitErr := watched.Wait()

	var (
		killServe  *exec.Cmd
		closeProxy *DisplayStreamProxy
		bootCancel context.CancelFunc
	)

	d.mu.Lock()
	if d.cmd == watched {
		d.cmd = nil
		d.done = nil
		bootCancel = d.bootCancel
		d.bootCancel = nil

		if d.stopping {
			d.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED
			d.message = ""
		} else {
			killServe = d.serveCmd
			closeProxy = d.displayProxy
			if d.state != devicev1alpha1.GuestState_GUEST_STATE_FAILED {
				d.state = devicev1alpha1.GuestState_GUEST_STATE_FAILED
				d.message = formatUnexpectedExit("guest process", waitErr)
			}
		}

		d.stopping = false
	}
	d.mu.Unlock()

	if bootCancel != nil {
		bootCancel()
	}

	closeDisplayProxy(closeProxy)

	if killServe != nil && killServe.Process != nil {
		_ = terminateProcessGroup(killServe.Process, true)
	}

	close(watchedDone)
}

func formatUnexpectedExit(name string, waitErr error) string {
	if waitErr != nil {
		return fmt.Sprintf("%s exited: %v", name, waitErr)
	}

	return name + " exited unexpectedly"
}

func (d *X86SimDriver) stopLocked(ctx context.Context, opts ...StopOption) (devicev1alpha1.GuestState, error) {
	stopCfg := applyStopOptions(opts)

	d.mu.Lock()
	cmd := d.cmd
	done := d.done
	serveCmd := d.serveCmd
	serveDone := d.serveDone
	proxy := d.displayProxy
	bootCancel := d.bootCancel
	d.bootCancel = nil
	wasPaused := d.state == devicev1alpha1.GuestState_GUEST_STATE_PAUSED

	if cmd == nil || cmd.Process == nil {
		d.state = devicev1alpha1.GuestState_GUEST_STATE_STOPPED
		d.message = ""
		d.stopping = false
		d.displayProxy = nil
		d.mu.Unlock()

		if bootCancel != nil {
			bootCancel()
		}

		closeDisplayProxy(proxy)

		stopCompanion(ctx, serveCmd, serveDone, stopCfg.force || wasPaused)

		return devicev1alpha1.GuestState_GUEST_STATE_STOPPED, nil
	}

	d.stopping = true
	d.displayProxy = nil
	d.mu.Unlock()

	if bootCancel != nil {
		bootCancel()
	}

	closeDisplayProxy(proxy)

	stopCompanion(ctx, serveCmd, serveDone, stopCfg.force || wasPaused)

	// Skip graceful CLI shutdown when force-stopping or when the guest is SIGSTOP'd
	// (a paused guest cannot handle CLI shutdown commands and would hang until timeout).
	if !stopCfg.force && !wasPaused {
		cliCtx, cliCancel := context.WithTimeout(ctx, gracefulStopTimeout)
		_ = d.client.StopBoot(cliCtx)

		cliCancel()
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

			_ = terminateProcessGroup(cmd.Process, true)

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
		_ = terminateProcessGroup(cmd.Process, true)

		return d.currentState(), ctx.Err()
	}
}

func (d *X86SimDriver) currentState() devicev1alpha1.GuestState {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.state
}

func processPID(cmd *exec.Cmd) int {
	if cmd == nil || cmd.Process == nil {
		return 0
	}

	return cmd.Process.Pid
}

func resolveFoldTarget(
	posture devicev1alpha1.FoldPosture,
	angle *int32,
	minAngle int32,
	maxAngle int32,
) (devicev1alpha1.FoldPosture, int32, error) {
	if angle != nil {
		if *angle < minAngle || *angle > maxAngle {
			return devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED, 0, fmt.Errorf(
				"hinge_angle %d out of range [%d, %d]: %w",
				*angle,
				minAngle,
				maxAngle,
				ErrInvalidArgument,
			)
		}

		if *angle == minAngle {
			return devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED, *angle, nil
		}

		return devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED, *angle, nil
	}

	switch posture {
	case devicev1alpha1.FoldPosture_FOLD_POSTURE_FOLDED:
		return posture, minAngle, nil
	case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNFOLDED:
		return posture, maxAngle, nil
	case devicev1alpha1.FoldPosture_FOLD_POSTURE_UNSPECIFIED:
		return posture, 0, fmt.Errorf("posture or hinge_angle is required: %w", ErrInvalidArgument)
	default:
		return posture, 0, fmt.Errorf("unsupported fold posture %v: %w", posture, ErrInvalidArgument)
	}
}

func mapX86SimError(err error) error {
	if err == nil {
		return nil
	}

	switch {
	case errors.Is(err, x86sim.ErrBinaryNotFound):
		return fmt.Errorf("%w: %w", err, ErrFailedPrecondition)
	case errors.Is(err, x86sim.ErrInvalidArgument):
		return fmt.Errorf("%w: %w", err, ErrInvalidArgument)
	default:
		return err
	}
}

func stopCompanion(ctx context.Context, cmd *exec.Cmd, done chan struct{}, force bool) {
	if cmd == nil || cmd.Process == nil {
		return
	}

	_ = terminateProcessGroup(cmd.Process, force)
	if done == nil {
		return
	}

	timer := time.NewTimer(gracefulStopTimeout)
	defer timer.Stop()

	select {
	case <-done:
	case <-ctx.Done():
		_ = terminateProcessGroup(cmd.Process, true)
	case <-timer.C:
		_ = terminateProcessGroup(cmd.Process, true)

		select {
		case <-done:
		case <-ctx.Done():
		}
	}
}

func mapHardwareButton(b devicev1alpha1.HardwareButton) (x86sim.Button, bool) {
	switch b {
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_SIDE:
		return x86sim.ButtonSide, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_LOCK:
		return x86sim.ButtonLock, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_HOME:
		return x86sim.ButtonHome, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_UP:
		return x86sim.ButtonVolumeUp, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_VOLUME_DOWN:
		return x86sim.ButtonVolumeDown, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_ACTION:
		return x86sim.ButtonAction, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_MUTE:
		return x86sim.ButtonMute, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_BACK:
		return x86sim.ButtonBack, true
	case devicev1alpha1.HardwareButton_HARDWARE_BUTTON_UNSPECIFIED:
		return "", false
	default:
		return "", false
	}
}

func mapOrientation(o devicev1alpha1.Orientation) (x86sim.Orientation, bool) {
	switch o {
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT:
		return x86sim.OrientationPortrait, true
	case devicev1alpha1.Orientation_ORIENTATION_PORTRAIT_UPSIDE_DOWN:
		return x86sim.OrientationPortraitUpsideDown, true
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_LEFT:
		return x86sim.OrientationLandscapeLeft, true
	case devicev1alpha1.Orientation_ORIENTATION_LANDSCAPE_RIGHT:
		return x86sim.OrientationLandscapeRight, true
	case devicev1alpha1.Orientation_ORIENTATION_UNSPECIFIED:
		return "", false
	default:
		return "", false
	}
}
