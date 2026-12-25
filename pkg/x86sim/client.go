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

package x86sim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	envautils "github.com/nekomeowww/rc/enva/pkg/utils"
)

const (
	// MaxCLIOutputBytes caps captured CLI error output so noisy commands cannot blow up RPC responses.
	MaxCLIOutputBytes = 64 * 1024

	// outputWaitDelay bounds the wait for the output pipes after an x86sim
	// process exits or is killed.
	outputWaitDelay = 5 * time.Second
)

var (
	// ErrBinaryNotFound indicates no executable x86sim binary could be located.
	ErrBinaryNotFound = errors.New("x86sim binary not found")
	// ErrInvalidArgument indicates a caller supplied an unsupported or out-of-range parameter.
	ErrInvalidArgument = errors.New("invalid x86sim argument")
)

var defaultBinaryCandidates = []string{
	DefaultExecutable,
	"/opt/x86sim/usr/bin/x86sim-bin",
	"/usr/local/bin/x86sim",
	"/usr/local/bin/x86sim-bin",
	"x86sim",
	"x86sim-bin",
}

// Client executes x86sim CLI operations across the process boundary.
type Client struct {
	mu         sync.RWMutex
	binaryPath string
	dataDir    string
	cacheDir   string
	deviceDir  string
	output     io.Writer
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithBinaryPath pins the x86sim executable path instead of searching default locations.
func WithBinaryPath(path string) ClientOption {
	return func(c *Client) {
		c.binaryPath = strings.TrimSpace(path)
	}
}

// WithDataDir sets the X86SIM_DATA directory used by Client operations.
func WithDataDir(dir string) ClientOption {
	return func(c *Client) {
		c.dataDir = strings.TrimSpace(dir)
	}
}

// WithCacheDir sets the X86SIM_CACHE directory used by Client operations.
func WithCacheDir(dir string) ClientOption {
	return func(c *Client) {
		c.cacheDir = strings.TrimSpace(dir)
	}
}

// WithDeviceDir sets the active device directory (A64_DEVICE / X86SIM_DEVICE).
func WithDeviceDir(dir string) ClientOption {
	return func(c *Client) {
		c.deviceDir = strings.TrimSpace(dir)
	}
}

// WithOutput directs streaming CLI and long-lived process output to w.
func WithOutput(w io.Writer) ClientOption {
	return func(c *Client) {
		c.output = w
	}
}

// NewClient constructs a Client from functional options.
func NewClient(opts ...ClientOption) *Client {
	c := &Client{}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}

	return c
}

// DataDir returns the resolved X86SIM_DATA directory.
func (c *Client) DataDir() string {
	c.mu.RLock()
	configured := c.dataDir
	c.mu.RUnlock()

	return ResolveDataDir(configured)
}

// CacheDir returns the resolved X86SIM_CACHE directory.
func (c *Client) CacheDir() string {
	c.mu.RLock()
	configured := c.cacheDir
	c.mu.RUnlock()

	return ResolveCacheDir(configured)
}

// DeviceDir returns the currently configured device directory.
func (c *Client) DeviceDir() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.deviceDir
}

// SetDeviceDir updates the active device directory for subsequent commands.
func (c *Client) SetDeviceDir(dir string) {
	c.mu.Lock()
	c.deviceDir = strings.TrimSpace(dir)
	c.mu.Unlock()
}

// ResolveBinary locates the x86sim binary using the configured path, X86SIM_BIN,
// or standard container paths.
func (c *Client) ResolveBinary() (string, error) {
	c.mu.RLock()
	configured := c.binaryPath
	c.mu.RUnlock()

	if configured != "" {
		resolved, err := exec.LookPath(configured)
		if err != nil {
			return "", fmt.Errorf("resolve configured x86sim binary: %w (%w)", ErrBinaryNotFound, err)
		}

		return resolved, nil
	}

	if envBin := strings.TrimSpace(os.Getenv("X86SIM_BIN")); envBin != "" {
		resolved, err := exec.LookPath(envBin)
		if err == nil {
			return resolved, nil
		}
	}

	for _, candidate := range defaultBinaryCandidates {
		resolved, err := exec.LookPath(candidate)
		if err == nil {
			return resolved, nil
		}
	}

	return "", ErrBinaryNotFound
}

// BuildCLI resolves the executable and constructs a CLI command builder bound
// to the client's current data, cache, and device directories.
func (c *Client) BuildCLI() (*CLI, error) {
	bin, err := c.ResolveBinary()
	if err != nil {
		return nil, err
	}

	c.mu.RLock()
	configuredCache := c.cacheDir
	deviceDir := c.deviceDir
	c.mu.RUnlock()

	opts := []CLIOption{
		WithExecutable(bin),
		WithCLIDataDir(c.DataDir()),
		WithCLIDeviceDir(deviceDir),
	}
	if cleanedCache := strings.TrimSpace(configuredCache); cleanedCache != "" {
		opts = append(opts, WithCLICacheDir(filepath.Clean(cleanedCache)))
	}

	return NewCLI(opts...), nil
}

// QueryVersion queries `x86sim version` and returns the trimmed stdout version banner.
func (c *Client) QueryVersion(ctx context.Context) (string, error) {
	cli, err := c.BuildCLI()
	if err != nil {
		return "", err
	}

	out, err := c.runOutput(ctx, cli.BuildVersionCommand())
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(out), nil
}

// ReconcileCacheVersion probes `x86sim version` and clears stale Darling prefix
// caches if the version stamp in CacheDir is missing or changed.
func (c *Client) ReconcileCacheVersion(ctx context.Context) error {
	cacheDir := c.CacheDir()
	if cacheDir == "" {
		return nil
	}

	ver, err := c.QueryVersion(ctx)
	if err != nil {
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return fmt.Errorf("query x86sim version: %w", ctxErr)
		}

		// Best-effort: older or minimal shims may not implement `version`.
		return nil
	}

	return ReconcileCacheVersion(cacheDir, ver)
}

// FetchRuntime runs `x86sim runtime fetch <build>` and streams progress to the configured output writer.
func (c *Client) FetchRuntime(ctx context.Context, build string) error {
	trimmed := strings.TrimSpace(build)
	if trimmed == "" {
		return fmt.Errorf("runtime build is required: %w", ErrInvalidArgument)
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	return c.runStreaming(ctx, cli.BuildRuntimeFetchCommand(trimmed))
}

// ListRuntimes runs `x86sim runtime list <platform> --json` and returns the
// decoded catalog, including whether each runtime is downloaded.
//
// It returns an error when the process fails (for example an x86sim release
// without `--json`) or when the output is not a supported catalog.
func (c *Client) ListRuntimes(ctx context.Context, platform Platform) ([]Runtime, error) {
	cli, err := c.BuildCLI()
	if err != nil {
		return nil, err
	}

	// NOTICE: runOutput keeps only the last MaxCLIOutputBytes of stdout. A
	// catalog larger than that is cut and fails to decode, so callers must
	// treat a decode error as "unknown", not as "not downloaded".
	out, err := c.runOutput(ctx, cli.BuildRuntimeListCommand(platform, WithRuntimeListJSON()))
	if err != nil {
		return nil, err
	}

	return ParseRuntimeList([]byte(out))
}

// CreateDevice runs `x86sim device create --model <model> [name]` and returns
// the created device directory printed on stdout (when absolute).
func (c *Client) CreateDevice(ctx context.Context, model, name string) (string, error) {
	trimmedModel := strings.TrimSpace(model)
	if trimmedModel == "" {
		return "", fmt.Errorf("device model is required: %w", ErrInvalidArgument)
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return "", err
	}

	out, err := c.runOutput(ctx, cli.BuildDeviceCreateCommand(trimmedModel, name))
	if err != nil {
		return "", err
	}

	created := strings.TrimSpace(out)
	if created != "" && filepath.IsAbs(created) {
		return created, nil
	}

	return "", nil
}

// SetFidelity applies the rendering fidelity preset (`fast` or `high`).
func (c *Client) SetFidelity(ctx context.Context, fidelity Fidelity) error {
	parsed, err := ParseFidelity(string(fidelity))
	if err != nil {
		return err
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BuildSetFidelityCommand(parsed))

	return err
}

// BuildBootCommand constructs a detached *exec.Cmd for `A64_KEEP=1 SECS=0 x86sim ctl boot`.
func (c *Client) BuildBootCommand() (*exec.Cmd, error) {
	cli, err := c.BuildCLI()
	if err != nil {
		return nil, err
	}

	cmd := toDetachedExecCmd(cli.BuildBootCommand())
	c.attachOutput(cmd)

	return cmd, nil
}

// BuildServeCommand constructs a detached *exec.Cmd for `x86sim serve run --listen <listenAddr>`.
func (c *Client) BuildServeCommand(listenAddr string) (*exec.Cmd, error) {
	trimmed := strings.TrimSpace(listenAddr)
	if trimmed == "" {
		return nil, fmt.Errorf("serve listen address is required: %w", ErrInvalidArgument)
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return nil, err
	}

	cmd := toDetachedExecCmd(cli.BuildServeRunCommand(trimmed))
	c.attachOutput(cmd)

	return cmd, nil
}

// StopBoot runs `x86sim ctl boot --stop`.
func (c *Client) StopBoot(ctx context.Context) error {
	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BuildStopBootCommand())

	return err
}

// WaitHome blocks until the simulator renders its home screen or ctx expires.
func (c *Client) WaitHome(ctx context.Context, timeout time.Duration) error {
	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BuildWaitHomeCommand(timeout))

	return err
}

// PressButton dispatches a physical chassis button press via `x86sim ctl simtouch button`.
func (c *Client) PressButton(ctx context.Context, button Button, hold time.Duration) error {
	if hold < 0 {
		return fmt.Errorf("hold duration must be non-negative: %w", ErrInvalidArgument)
	}

	if button == "" {
		return fmt.Errorf("button is required: %w", ErrInvalidArgument)
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BuildPressButtonCommand(button, hold))

	return err
}

// SetHingeAngle sets a foldable simulator's hinge angle in degrees.
func (c *Client) SetHingeAngle(ctx context.Context, degrees int32, duration time.Duration) error {
	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BuildSetHingeAngleCommand(degrees, duration))

	return err
}

// SetOrientation rotates the simulator display via `x86sim ctl simtouch orientation`.
func (c *Client) SetOrientation(ctx context.Context, orientation Orientation) error {
	if orientation == "" {
		return fmt.Errorf("orientation is required: %w", ErrInvalidArgument)
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BuildSetOrientationCommand(orientation))

	return err
}

// QueryAOTStatus queries `x86sim aot status`.
func (c *Client) QueryAOTStatus(ctx context.Context) (string, error) {
	cli, err := c.BuildCLI()
	if err != nil {
		return "", err
	}

	return c.runOutput(ctx, cli.BuildAOTStatusCommand())
}

// UpdateAOT rebuilds stale AOT chunks via `x86sim aot update`.
func (c *Client) UpdateAOT(ctx context.Context) error {
	cli, err := c.BuildCLI()
	if err != nil {
		return err
	}

	return c.runStreaming(ctx, cli.BuildAOTUpdateCommand())
}

// Spawn executes a simulator binary inside the booted device via `x86sim spawn`.
func (c *Client) Spawn(ctx context.Context, program string, args ...string) (string, error) {
	trimmed := strings.TrimSpace(program)
	if trimmed == "" {
		return "", fmt.Errorf("spawn program is required: %w", ErrInvalidArgument)
	}

	cli, err := c.BuildCLI()
	if err != nil {
		return "", err
	}

	return c.runOutput(ctx, cli.BuildSpawnCommand(trimmed, args...))
}

// EnsureSWCD ensures Apple's Shared Web Credentials daemon (com.apple.swcd) is
// registered in launchd_sim on the booted device.
//
// WORKAROUND: Upstream x86sim v0.18.0 omits com.apple.swcd from its LaunchDaemons
// allowlist and regenerates <deviceDir>/LaunchDaemons on every boot.
// Root cause: ASWebAuthenticationSession HTTPS callbacks require
// com.apple.SharedWebCredentials (swcd); without it, launchd_sim fails lookup
// with error 3 and SafariViewService aborts with WebAuthenticationSession Code=1.
// Reference: https://github.com/x86sim/x86sim (tools/launcher/core/src/boot/jobs.rs, v0.18.0).
// Remove when: upstream x86sim includes com.apple.swcd in its default iOS LaunchDaemons set.
func (c *Client) EnsureSWCD(ctx context.Context) error {
	deviceDir := c.DeviceDir()
	dataDir := c.DataDir()

	if deviceDir == "" || !HasRuntimeSWCD(deviceDir, dataDir) {
		return nil
	}

	plistPath, hasLaunchDaemons, err := EnsureSWCDLaunchDaemon(deviceDir)
	if err != nil {
		return err
	}

	if !hasLaunchDaemons {
		return nil
	}

	listOut, listErr := c.Spawn(ctx, "/bin/launchctl", "list")
	if listErr == nil && hasSWCDLaunchdService(listOut) {
		return nil
	}

	guestPlistPath := darlingSystemRootPrefix + filepath.ToSlash(plistPath)

	_, bootstrapErr := c.Spawn(ctx, "/bin/launchctl", "bootstrap", launchdUserDomain(), guestPlistPath)
	if bootstrapErr == nil {
		return nil
	}

	// Re-check launchctl list in case a concurrent bootstrap or upstream job loaded it.
	recheckOut, recheckErr := c.Spawn(ctx, "/bin/launchctl", "list")
	if recheckErr == nil && hasSWCDLaunchdService(recheckOut) {
		return nil
	}

	return fmt.Errorf("bootstrap %s: %w", SWCDLabel, bootstrapErr)
}

func (c *Client) attachOutput(cmd *exec.Cmd) {
	c.mu.RLock()
	out := c.output
	c.mu.RUnlock()

	if out != nil {
		cmd.Stdout = out
		cmd.Stderr = out
	}
}

func (c *Client) runOutput(ctx context.Context, command *Command) (string, error) {
	cmd := toContextExecCmd(ctx, command)
	// A canceled ctx kills only the x86sim process. Do not wait longer for a
	// child that still holds the output pipes.
	cmd.WaitDelay = outputWaitDelay

	stdout := tailBuffer{
		limit: MaxCLIOutputBytes,
	}
	stderr := tailBuffer{
		limit: MaxCLIOutputBytes,
	}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}

		if msg != "" {
			return "", fmt.Errorf("x86sim %s failed: %w: %s", command.Subcommand(), err, msg)
		}

		return "", fmt.Errorf("x86sim %s failed: %w", command.Subcommand(), err)
	}

	return stdout.String(), nil
}

func (c *Client) runStreaming(ctx context.Context, command *Command) error {
	cmd := toContextExecCmd(ctx, command)

	tail := tailBuffer{
		limit: MaxCLIOutputBytes,
	}

	c.mu.RLock()
	out := c.output
	c.mu.RUnlock()

	var writer io.Writer = &tail
	if out != nil {
		writer = io.MultiWriter(out, &tail)
	}

	cmd.Stdout = writer
	cmd.Stderr = writer

	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(tail.String())
		if msg != "" {
			return fmt.Errorf("x86sim %s failed: %w: %s", command.Subcommand(), err, msg)
		}

		return fmt.Errorf("x86sim %s failed: %w", command.Subcommand(), err)
	}

	return nil
}

func toContextExecCmd(ctx context.Context, command *Command) *exec.Cmd {
	cmd := exec.CommandContext(ctx, command.Executable(), command.RawArgs()...) //nolint:gosec // executable path resolved by Client
	if env := command.Env(); len(env) > 0 {
		cmd.Env = envautils.MergeEnv(os.Environ(), env)
	}

	return cmd
}

func toDetachedExecCmd(command *Command) *exec.Cmd {
	cmd := exec.Command(command.Executable(), command.RawArgs()...) //nolint:gosec,noctx // long-lived process intentionally decoupled from RPC ctx
	if env := command.Env(); len(env) > 0 {
		cmd.Env = envautils.MergeEnv(os.Environ(), env)
	}

	return cmd
}

// tailBuffer retains the most recent `limit` bytes written to it so failure
// diagnostics at the end of noisy CLI runs are preserved within bounded memory.
type tailBuffer struct {
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}

	if len(p) >= b.limit {
		b.data = append(b.data[:0], p[len(p)-b.limit:]...)

		return len(p), nil
	}

	if overflow := len(b.data) + len(p) - b.limit; overflow > 0 {
		copy(b.data, b.data[overflow:])
		b.data = b.data[:len(b.data)-overflow]
	}

	b.data = append(b.data, p...)

	return len(p), nil
}

func (b *tailBuffer) String() string {
	return string(b.data)
}
