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
	"bytes"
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
)

const (
	// MaxCLIOutputBytes caps captured CLI error output so noisy commands cannot blow up RPC responses.
	MaxCLIOutputBytes = 64 * 1024
)

var (
	// ErrBinaryNotFound indicates no executable x86sim binary could be located.
	ErrBinaryNotFound = errors.New("x86sim binary not found")
	// ErrInvalidArgument indicates a caller supplied an unsupported or out-of-range parameter.
	ErrInvalidArgument = errors.New("invalid x86sim argument")
)

var defaultBinaryCandidates = []string{
	"/var/lib/rc-device/x86sim-extract/squashfs-root/AppRun",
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
			return "", fmt.Errorf("resolve configured x86sim binary: %w", ErrBinaryNotFound)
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

// CLI constructs a CLI command builder bound to the resolved executable and
// current data, cache, and device directories.
func (c *Client) CLI() (*CLI, error) {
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

// Version queries `x86sim version` and returns the trimmed version banner.
func (c *Client) Version(ctx context.Context) (string, error) {
	cli, err := c.CLI()
	if err != nil {
		return "", err
	}

	return c.runOutput(ctx, cli.Version())
}

// ReconcileCacheVersion probes `x86sim version` (best-effort) and clears stale
// Darling prefix caches if the version stamp in CacheDir is missing or changed.
func (c *Client) ReconcileCacheVersion(ctx context.Context) error {
	cacheDir := c.CacheDir()
	if cacheDir == "" {
		return nil
	}

	ver := c.probeVersion(ctx)
	if ver == "" {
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

	cli, err := c.CLI()
	if err != nil {
		return err
	}

	return c.runStreaming(ctx, cli.RuntimeFetch(trimmed))
}

// CreateDevice runs `x86sim device create --model <model> [name]` and returns
// the created device directory printed by x86sim (when absolute).
func (c *Client) CreateDevice(ctx context.Context, model, name string) (string, error) {
	trimmedModel := strings.TrimSpace(model)
	if trimmedModel == "" {
		return "", fmt.Errorf("device model is required: %w", ErrInvalidArgument)
	}

	cli, err := c.CLI()
	if err != nil {
		return "", err
	}

	out, err := c.runOutput(ctx, cli.DeviceCreate(trimmedModel, name))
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

	cli, err := c.CLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.SetFidelity(parsed))

	return err
}

// BootCommand constructs a detached *exec.Cmd for `A64_KEEP=1 SECS=0 x86sim ctl boot`.
func (c *Client) BootCommand() (*exec.Cmd, error) {
	cli, err := c.CLI()
	if err != nil {
		return nil, err
	}

	cmd := cli.Boot().ToDetachedCommand()
	c.attachOutput(cmd)

	return cmd, nil
}

// ServeCommand constructs a detached *exec.Cmd for `x86sim serve run --listen <listenAddr>`.
func (c *Client) ServeCommand(listenAddr string) (*exec.Cmd, error) {
	trimmed := strings.TrimSpace(listenAddr)
	if trimmed == "" {
		return nil, fmt.Errorf("serve listen address is required: %w", ErrInvalidArgument)
	}

	cli, err := c.CLI()
	if err != nil {
		return nil, err
	}

	cmd := cli.ServeRun(trimmed).ToDetachedCommand()
	c.attachOutput(cmd)

	return cmd, nil
}

// StopBoot runs `x86sim ctl boot --stop`.
func (c *Client) StopBoot(ctx context.Context) error {
	cli, err := c.CLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.BootStop())

	return err
}

// WaitHome blocks until the simulator renders its home screen or ctx expires.
func (c *Client) WaitHome(ctx context.Context, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 180 * time.Second
	}

	cli, err := c.CLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.WaitHome(timeout))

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

	cli, err := c.CLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.PressButton(button, hold))

	return err
}

// SetHingeAngle sets a foldable simulator's hinge angle in degrees.
func (c *Client) SetHingeAngle(ctx context.Context, degrees int32, duration time.Duration) error {
	cli, err := c.CLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.SetHingeAngle(degrees, duration))

	return err
}

// SetOrientation rotates the simulator display via `x86sim ctl simtouch orientation`.
func (c *Client) SetOrientation(ctx context.Context, orientation Orientation) error {
	if orientation == "" {
		return fmt.Errorf("orientation is required: %w", ErrInvalidArgument)
	}

	cli, err := c.CLI()
	if err != nil {
		return err
	}

	_, err = c.runOutput(ctx, cli.SetOrientation(orientation))

	return err
}

// AOTStatus queries `x86sim aot status`.
func (c *Client) AOTStatus(ctx context.Context) (string, error) {
	cli, err := c.CLI()
	if err != nil {
		return "", err
	}

	return c.runOutput(ctx, cli.AOTStatus())
}

// AOTUpdate rebuilds stale AOT chunks via `x86sim aot update`.
func (c *Client) AOTUpdate(ctx context.Context) error {
	cli, err := c.CLI()
	if err != nil {
		return err
	}

	return c.runStreaming(ctx, cli.AOTUpdate())
}

func (c *Client) probeVersion(ctx context.Context) string {
	ver, err := c.Version(ctx)
	if err != nil {
		return ""
	}

	return strings.TrimSpace(ver)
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
	cmd := command.ToExecCommand(ctx)

	out := limitedBuffer{
		limit: MaxCLIOutputBytes,
	}
	cmd.Stdout = &out
	cmd.Stderr = &out

	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(out.String())
		if msg != "" {
			return "", fmt.Errorf("x86sim %s failed: %w: %s", firstArg(command), err, msg)
		}

		return "", fmt.Errorf("x86sim %s failed: %w", firstArg(command), err)
	}

	return out.String(), nil
}

func (c *Client) runStreaming(ctx context.Context, command *Command) error {
	cmd := command.ToExecCommand(ctx)

	tail := limitedBuffer{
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
			return fmt.Errorf("x86sim %s failed: %w: %s", firstArg(command), err, msg)
		}

		return fmt.Errorf("x86sim %s failed: %w", firstArg(command), err)
	}

	return nil
}

func firstArg(command *Command) string {
	if command == nil || len(command.args) == 0 {
		return "command"
	}

	return command.args[0]
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}

	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
