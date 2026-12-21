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

// Package x86sim provides typed CLI command builders, state/cache helpers, and
// a process-boundary client for driving the rootless x86sim Apple simulator CLI.
package x86sim

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
)

const (
	// DefaultExecutable is the default x86sim AppRun path inside device-x86sim images.
	DefaultExecutable = "/opt/x86sim/AppRun"
	// DefaultDisplayPort is the default interactive display/input stream port served by `x86sim serve`.
	DefaultDisplayPort int32 = 7380
	// DefaultHingeAnimation is the default fold/unfold animation duration so SpringBoard completes relayout.
	DefaultHingeAnimation = 300 * time.Millisecond
)

// Fidelity selects rendering quality for `x86sim fidelity`.
type Fidelity string

const (
	FidelityFast Fidelity = "fast"
	FidelityHigh Fidelity = "high"
)

// ParseFidelity normalizes a case-insensitive fidelity value ("Fast"/"fast", "High"/"high").
func ParseFidelity(raw string) (Fidelity, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(FidelityFast):
		return FidelityFast, nil
	case string(FidelityHigh):
		return FidelityHigh, nil
	default:
		return "", fmt.Errorf("unsupported x86sim fidelity %q: %w", raw, ErrInvalidArgument)
	}
}

// Button identifies a physical chassis button accepted by `x86sim ctl simtouch button`.
type Button string

const (
	ButtonSide       Button = "side"
	ButtonLock       Button = "lock"
	ButtonHome       Button = "home"
	ButtonVolumeUp   Button = "volup"
	ButtonVolumeDown Button = "voldown"
	ButtonAction     Button = "action"
)

// Orientation identifies a screen orientation accepted by `x86sim ctl simtouch orientation`.
type Orientation string

const (
	OrientationPortrait           Orientation = "portrait"
	OrientationPortraitUpsideDown Orientation = "portraitUpsideDown"
	OrientationLandscapeLeft      Orientation = "landscapeLeft"
	OrientationLandscapeRight     Orientation = "landscapeRight"
)

// Platform selects an Apple OS runtime catalog in `x86sim runtime list`.
type Platform string

const (
	PlatformIOS      Platform = "ios"
	PlatformTVOS     Platform = "tvos"
	PlatformWatchOS  Platform = "watchos"
	PlatformVisionOS Platform = "xros"
	PlatformAll      Platform = "all"
)

// Command represents an x86sim executable invocation with optional environment overrides.
type Command struct {
	bin  string
	args []string
	env  map[string]string
}

// NewCommand constructs a Command for bin and args.
func NewCommand(bin string, args ...string) *Command {
	return &Command{
		bin:  bin,
		args: slices.Clone(args),
	}
}

// WithEnv returns a copy of Command with additional environment variable overrides applied.
func (c *Command) WithEnv(overrides map[string]string) *Command {
	if c == nil {
		return nil
	}

	merged := make(map[string]string, len(c.env)+len(overrides))
	maps.Copy(merged, c.env)
	maps.Copy(merged, overrides)

	return &Command{
		bin:  c.bin,
		args: slices.Clone(c.args),
		env:  merged,
	}
}

// Args returns a freshly allocated [bin, args...] slice.
func (c *Command) Args() []string {
	if c == nil || c.bin == "" {
		return nil
	}

	argv := make([]string, 0, 1+len(c.args))
	argv = append(argv, c.bin)
	argv = append(argv, c.args...)

	return argv
}

// Env returns a freshly cloned copy of the command's environment overrides.
func (c *Command) Env() map[string]string {
	if c == nil || len(c.env) == 0 {
		return nil
	}

	return maps.Clone(c.env)
}

// String returns the POSIX shell-escaped command line.
func (c *Command) String() string {
	return shellescape.QuoteCommand(c.Args())
}

// ToExecCommand converts the Command into an *exec.Cmd bound to ctx.
func (c *Command) ToExecCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.bin, c.args...) //nolint:gosec // executable path resolved by caller
	if len(c.env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), c.env)
	}

	return cmd
}

// ToDetachedCommand converts the Command into a long-lived *exec.Cmd not bound to an RPC context.
func (c *Command) ToDetachedCommand() *exec.Cmd {
	cmd := exec.Command(c.bin, c.args...) //nolint:gosec,noctx // long-lived process intentionally decoupled from RPC ctx
	if len(c.env) > 0 {
		cmd.Env = mergeEnv(os.Environ(), c.env)
	}

	return cmd
}

// CLI builds command lines for the x86sim binary with shared environment paths.
type CLI struct {
	executable string
	dataDir    string
	cacheDir   string
	deviceDir  string
	extraEnv   map[string]string
}

// CLIOption configures a CLI builder.
type CLIOption func(*CLI)

// WithExecutable overrides the x86sim executable path (defaults to DefaultExecutable).
func WithExecutable(bin string) CLIOption {
	return func(cli *CLI) {
		if trimmed := strings.TrimSpace(bin); trimmed != "" {
			cli.executable = trimmed
		}
	}
}

// WithCLIDataDir sets X86SIM_DATA on built commands.
func WithCLIDataDir(dir string) CLIOption {
	return func(cli *CLI) {
		cli.dataDir = strings.TrimSpace(dir)
	}
}

// WithCLICacheDir sets X86SIM_CACHE on built commands.
func WithCLICacheDir(dir string) CLIOption {
	return func(cli *CLI) {
		cli.cacheDir = strings.TrimSpace(dir)
	}
}

// WithCLIDeviceDir sets A64_DEVICE and X86SIM_DEVICE on built commands.
func WithCLIDeviceDir(dir string) CLIOption {
	return func(cli *CLI) {
		cli.deviceDir = strings.TrimSpace(dir)
	}
}

// WithExtraEnv merges additional environment variables into every built command.
func WithExtraEnv(env map[string]string) CLIOption {
	return func(cli *CLI) {
		if len(env) == 0 {
			return
		}

		if cli.extraEnv == nil {
			cli.extraEnv = make(map[string]string, len(env))
		}

		maps.Copy(cli.extraEnv, env)
	}
}

// NewCLI creates an x86sim CLI command builder.
func NewCLI(opts ...CLIOption) *CLI {
	cli := &CLI{
		executable: DefaultExecutable,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(cli)
		}
	}

	return cli
}

// Version builds `x86sim version`.
func (cli *CLI) Version() *Command {
	return cli.cmd("version")
}

// Check builds `x86sim check`.
func (cli *CLI) Check() *Command {
	return cli.cmd("check")
}

// RuntimeList builds `x86sim runtime list [platform]`.
func (cli *CLI) RuntimeList(platform Platform) *Command {
	args := []string{
		"runtime",
		"list",
	}
	if platform != "" {
		args = append(args, string(platform))
	}

	return cli.cmd(args...)
}

// RuntimeFetch builds `x86sim runtime fetch <build>`.
func (cli *CLI) RuntimeFetch(build string) *Command {
	return cli.cmd("runtime", "fetch", build)
}

// DeviceModels builds `x86sim device models`.
func (cli *CLI) DeviceModels() *Command {
	return cli.cmd("device", "models")
}

// DeviceList builds `x86sim device list`.
func (cli *CLI) DeviceList() *Command {
	return cli.cmd("device", "list")
}

// DeviceCreate builds `x86sim device create --model <model> [name]`.
func (cli *CLI) DeviceCreate(model, name string) *Command {
	args := []string{
		"device",
		"create",
		"--model",
		model,
	}
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		args = append(args, trimmed)
	}

	return cli.cmd(args...)
}

// DeviceDelete builds `x86sim device delete <name> [--stop]`.
func (cli *CLI) DeviceDelete(name string, stop bool) *Command {
	args := []string{
		"device",
		"delete",
		name,
	}
	if stop {
		args = append(args, "--stop")
	}

	return cli.cmd(args...)
}

// SetFidelity builds `x86sim fidelity <fast|high>`.
func (cli *CLI) SetFidelity(fidelity Fidelity) *Command {
	return cli.cmd("fidelity", string(fidelity))
}

// Boot builds a long-lived `x86sim ctl boot` command.
//
// NOTICE: `x86sim ctl boot` defaults to a timed diagnostic boot that exits once
// SECS elapses unless A64_KEEP=1 and SECS=0 are set in the environment.
func (cli *CLI) Boot() *Command {
	return cli.cmd("ctl", "boot").WithEnv(map[string]string{
		"A64_KEEP": "1",
		"SECS":     "0",
	})
}

// BootStop builds `x86sim ctl boot --stop`.
func (cli *CLI) BootStop() *Command {
	return cli.cmd("ctl", "boot", "--stop")
}

// ServeRun builds `x86sim serve run --listen <listenAddr>`.
func (cli *CLI) ServeRun(listenAddr string) *Command {
	return cli.cmd("serve", "run", "--listen", listenAddr)
}

// WaitHome builds `x86sim wait home <seconds>`.
func (cli *CLI) WaitHome(timeout time.Duration) *Command {
	seconds := max(int(timeout.Seconds()), 1)

	return cli.cmd("wait", "home", strconv.Itoa(seconds))
}

// PressButton builds `x86sim ctl simtouch button <button> [hold_ms]`.
func (cli *CLI) PressButton(button Button, hold time.Duration) *Command {
	args := []string{
		"ctl",
		"simtouch",
		"button",
		string(button),
	}
	if hold > 0 {
		args = append(args, strconv.FormatInt(hold.Milliseconds(), 10))
	}

	return cli.cmd(args...)
}

// SetHingeAngle builds `x86sim ctl simtouch raw "hinge <degrees> <duration_ms>"`.
func (cli *CLI) SetHingeAngle(degrees int32, duration time.Duration) *Command {
	if duration <= 0 {
		duration = DefaultHingeAnimation
	}

	return cli.cmd("ctl", "simtouch", "raw", fmt.Sprintf("hinge %d %d", degrees, duration.Milliseconds()))
}

// SetOrientation builds `x86sim ctl simtouch orientation <orientation>`.
func (cli *CLI) SetOrientation(orientation Orientation) *Command {
	return cli.cmd("ctl", "simtouch", "orientation", string(orientation))
}

// AOTStatus builds `x86sim aot status`.
func (cli *CLI) AOTStatus() *Command {
	return cli.cmd("aot", "status")
}

// AOTUpdate builds `x86sim aot update`.
func (cli *CLI) AOTUpdate() *Command {
	return cli.cmd("aot", "update")
}

// Recover builds `x86sim recover <device> [--service <service>] [--wait <seconds>]`.
func (cli *CLI) Recover(device, service string, wait time.Duration) *Command {
	args := []string{
		"recover",
		device,
	}
	if trimmed := strings.TrimSpace(service); trimmed != "" {
		args = append(args, "--service", trimmed)
	}

	if wait > 0 {
		args = append(args, "--wait", strconv.Itoa(max(int(wait.Seconds()), 1)))
	}

	return cli.cmd(args...)
}

func (cli *CLI) baseEnv() map[string]string {
	env := make(map[string]string, len(cli.extraEnv)+4)
	maps.Copy(env, cli.extraEnv)

	if cli.dataDir != "" {
		env["X86SIM_DATA"] = cli.dataDir
	}

	if cli.cacheDir != "" {
		env["X86SIM_CACHE"] = cli.cacheDir
	}

	if cli.deviceDir != "" {
		env["A64_DEVICE"] = cli.deviceDir
		env["X86SIM_DEVICE"] = cli.deviceDir
	}

	return env
}

func (cli *CLI) cmd(args ...string) *Command {
	return NewCommand(cli.executable, args...).WithEnv(cli.baseEnv())
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}

	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok {
			if _, replaced := overrides[k]; replaced {
				continue
			}
		}

		out = append(out, kv)
	}

	for k, v := range overrides {
		out = append(out, k+"="+v)
	}

	return out
}
