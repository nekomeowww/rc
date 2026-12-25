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
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
)

const (
	// DefaultExecutable is the extracted AppRun entrypoint packaged by
	// docker/images/device-x86sim/Dockerfile (upstream x86sim v0.18.0:
	// https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
	DefaultExecutable = "/opt/x86sim/AppRun"

	// DefaultRCodesignExecutable is the bundled rcodesign binary shipped inside
	// the extracted x86sim AppImage for ad-hoc Mach-O code signing and
	// entitlement injection.
	DefaultRCodesignExecutable = "/opt/x86sim/usr/share/x86sim/bin/rcodesign"

	// DefaultDisplayPort is the default TCP port for `x86sim serve run`
	// (upstream x86sim v0.18.0: https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
	DefaultDisplayPort int32 = 7380

	// DefaultHingeAnimation is the default fold/unfold animation duration so
	// SpringBoard completes display relayout.
	DefaultHingeAnimation = 300 * time.Millisecond

	// DefaultWaitHomeTimeout is the default timeout for `x86sim wait home`.
	DefaultWaitHomeTimeout = 180 * time.Second
)

// Fidelity selects rendering quality for `x86sim fidelity`
// (preset tokens from upstream x86sim v0.18.0:
// https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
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

// Button identifies a physical chassis button accepted by `x86sim ctl simtouch button`
// (token vocabulary from upstream x86sim v0.18.0:
// https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
type Button string

const (
	ButtonSide       Button = "side"
	ButtonLock       Button = "lock"
	ButtonHome       Button = "home"
	ButtonVolumeUp   Button = "volup"
	ButtonVolumeDown Button = "voldown"
	ButtonAction     Button = "action"
	ButtonMute       Button = "mute"
	ButtonBack       Button = "back"
)

// Orientation identifies a screen orientation accepted by `x86sim ctl simtouch orientation`
// (token vocabulary from upstream x86sim v0.18.0:
// https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
type Orientation string

const (
	OrientationPortrait           Orientation = "portrait"
	OrientationPortraitUpsideDown Orientation = "portraitUpsideDown"
	OrientationLandscapeLeft      Orientation = "landscapeLeft"
	OrientationLandscapeRight     Orientation = "landscapeRight"
)

// Platform selects an Apple OS runtime catalog in `x86sim runtime list`
// (catalog identifiers from upstream x86sim v0.18.0:
// https://github.com/x86sim/x86sim/releases/tag/v0.18.0).
type Platform string

const (
	PlatformIOS      Platform = "ios"
	PlatformTVOS     Platform = "tvos"
	PlatformWatchOS  Platform = "watchos"
	PlatformVisionOS Platform = "xros"
	PlatformAll      Platform = "all"
)

// Command is a pure representation of an x86sim executable invocation and its
// environment overrides. Process execution is owned by Client.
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
	merged := make(map[string]string, len(c.env)+len(overrides))
	maps.Copy(merged, c.env)
	maps.Copy(merged, overrides)

	return &Command{
		bin:  c.bin,
		args: slices.Clone(c.args),
		env:  merged,
	}
}

// Executable returns the command's binary path.
func (c *Command) Executable() string {
	return c.bin
}

// Subcommand returns the primary x86sim subcommand name (for example "ctl", "runtime"),
// or "command" when no arguments are present.
func (c *Command) Subcommand() string {
	if len(c.args) == 0 {
		return "command"
	}

	return c.args[0]
}

// Args returns a freshly allocated [bin, args...] slice.
func (c *Command) Args() []string {
	if c.bin == "" {
		return nil
	}

	argv := make([]string, 0, 1+len(c.args))
	argv = append(argv, c.bin)
	argv = append(argv, c.args...)

	return argv
}

// RawArgs returns a freshly allocated copy of the argument list excluding the executable.
func (c *Command) RawArgs() []string {
	return slices.Clone(c.args)
}

// Env returns a freshly cloned copy of the command's environment overrides.
func (c *Command) Env() map[string]string {
	if len(c.env) == 0 {
		return nil
	}

	return maps.Clone(c.env)
}

// String returns the POSIX shell-escaped command line.
func (c *Command) String() string {
	return shellescape.QuoteCommand(c.Args())
}

// CLI builds Command values for the x86sim binary with shared environment paths.
type CLI struct {
	executable string
	dataDir    string
	cacheDir   string
	deviceDir  string
	phone      string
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

// WithCLIPhone selects the device of app commands with the `--phone` flag. The
// flag is part of the arguments, so it also applies when a command runs without
// its environment, such as in a Pod exec session. x86sim fails when the device
// does not exist.
//
// Reference: https://github.com/x86sim/x86sim/blob/629d26c87fa292bdafedea2974c3fece9ad1e837/tools/launcher/core/src/bin/x86sim.rs#L118-L126
func WithCLIPhone(name string) CLIOption {
	return func(cli *CLI) {
		cli.phone = strings.TrimSpace(name)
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

// DeviceDeleteOption configures `x86sim device delete`.
type DeviceDeleteOption func(*deviceDeleteConfig)

type deviceDeleteConfig struct {
	stop bool
}

// WithStopBeforeDelete passes `--stop` to `x86sim device delete`.
func WithStopBeforeDelete() DeviceDeleteOption {
	return func(cfg *deviceDeleteConfig) {
		cfg.stop = true
	}
}

// BuildVersionCommand builds `x86sim version`.
func (cli *CLI) BuildVersionCommand() *Command {
	return cli.cmd("version")
}

// BuildCheckCommand builds `x86sim check`.
func (cli *CLI) BuildCheckCommand() *Command {
	return cli.cmd("check")
}

// RuntimeListOption configures `x86sim runtime list`.
type RuntimeListOption func(*runtimeListConfig)

type runtimeListConfig struct {
	json bool
}

// WithRuntimeListJSON passes `--json` to `x86sim runtime list`, which prints
// the catalog in the format ParseRuntimeList decodes.
func WithRuntimeListJSON() RuntimeListOption {
	return func(cfg *runtimeListConfig) {
		cfg.json = true
	}
}

// BuildRuntimeListCommand builds `x86sim runtime list [platform] [--json]`.
func (cli *CLI) BuildRuntimeListCommand(platform Platform, opts ...RuntimeListOption) *Command {
	var cfg runtimeListConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	args := []string{
		"runtime",
		"list",
	}
	if platform != "" {
		args = append(args, string(platform))
	}

	if cfg.json {
		args = append(args, "--json")
	}

	return cli.cmd(args...)
}

// BuildRuntimeFetchCommand builds `x86sim runtime fetch <build>`.
func (cli *CLI) BuildRuntimeFetchCommand(build string) *Command {
	return cli.cmd("runtime", "fetch", build)
}

// BuildDeviceModelsCommand builds `x86sim device models`.
func (cli *CLI) BuildDeviceModelsCommand() *Command {
	return cli.cmd("device", "models")
}

// BuildDeviceListCommand builds `x86sim device list`.
func (cli *CLI) BuildDeviceListCommand() *Command {
	return cli.cmd("device", "list")
}

// BuildDeviceCreateCommand builds `x86sim device create --model <model> [name]`.
func (cli *CLI) BuildDeviceCreateCommand(model, name string) *Command {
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

// BuildDeviceDeleteCommand builds `x86sim device delete <name> [--stop]`.
func (cli *CLI) BuildDeviceDeleteCommand(name string, opts ...DeviceDeleteOption) *Command {
	var cfg deviceDeleteConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	args := []string{
		"device",
		"delete",
		name,
	}
	if cfg.stop {
		args = append(args, "--stop")
	}

	return cli.cmd(args...)
}

// BuildSetFidelityCommand builds `x86sim fidelity <fast|high>`.
func (cli *CLI) BuildSetFidelityCommand(fidelity Fidelity) *Command {
	return cli.cmd("fidelity", string(fidelity))
}

// BuildBootCommand builds a long-lived `x86sim ctl boot` command.
//
// NOTICE: `x86sim ctl boot` defaults to a timed diagnostic boot that exits once
// SECS elapses unless A64_KEEP=1 and SECS=0 are set in the environment.
func (cli *CLI) BuildBootCommand() *Command {
	return cli.cmd("ctl", "boot").WithEnv(map[string]string{
		"A64_KEEP": "1",
		"SECS":     "0",
	})
}

// BuildStopBootCommand builds `x86sim ctl boot --stop`.
func (cli *CLI) BuildStopBootCommand() *Command {
	return cli.cmd("ctl", "boot", "--stop")
}

// BuildServeRunCommand builds `x86sim serve run --listen <listenAddr>`.
func (cli *CLI) BuildServeRunCommand(listenAddr string) *Command {
	return cli.cmd("serve", "run", "--listen", listenAddr)
}

// BuildWaitHomeCommand builds `x86sim wait home <seconds>`, defaulting to
// DefaultWaitHomeTimeout when timeout is non-positive.
func (cli *CLI) BuildWaitHomeCommand(timeout time.Duration) *Command {
	if timeout <= 0 {
		timeout = DefaultWaitHomeTimeout
	}

	seconds := max(int(timeout.Seconds()), 1)

	return cli.cmd("wait", "home", strconv.Itoa(seconds))
}

// BuildPressButtonCommand builds `x86sim ctl simtouch button <button> [hold_ms]`.
func (cli *CLI) BuildPressButtonCommand(button Button, hold time.Duration) *Command {
	args := []string{
		"ctl",
		"simtouch",
		"button",
		string(button),
	}
	if hold > 0 {
		ms := max(hold.Milliseconds(), int64(1))
		args = append(args, strconv.FormatInt(ms, 10))
	}

	return cli.cmd(args...)
}

// BuildSetHingeAngleCommand builds `x86sim ctl simtouch raw "hinge <degrees> <duration_ms>"`.
func (cli *CLI) BuildSetHingeAngleCommand(degrees int32, duration time.Duration) *Command {
	if duration <= 0 {
		duration = DefaultHingeAnimation
	}

	ms := max(duration.Milliseconds(), int64(1))

	return cli.cmd("ctl", "simtouch", "raw", fmt.Sprintf("hinge %d %d", degrees, ms))
}

// BuildSetOrientationCommand builds `x86sim ctl simtouch orientation <orientation>`.
func (cli *CLI) BuildSetOrientationCommand(orientation Orientation) *Command {
	return cli.cmd("ctl", "simtouch", "orientation", string(orientation))
}

// BuildAOTStatusCommand builds `x86sim aot status`.
func (cli *CLI) BuildAOTStatusCommand() *Command {
	return cli.cmd("aot", "status")
}

// BuildAOTUpdateCommand builds `x86sim aot update`.
func (cli *CLI) BuildAOTUpdateCommand() *Command {
	return cli.cmd("aot", "update")
}

// BuildSpawnCommand builds `x86sim spawn <program> [args...]`.
func (cli *CLI) BuildSpawnCommand(program string, args ...string) *Command {
	argv := make([]string, 0, 2+len(args))
	argv = append(argv, "spawn", program)
	argv = append(argv, args...)

	return cli.cmd(argv...)
}

// BuildRecoverCommand builds `x86sim recover <device> [--service <service>] [--wait <seconds>]`.
func (cli *CLI) BuildRecoverCommand(device, service string, wait time.Duration) *Command {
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

// BuildInstallCommand builds `x86sim install <target>`.
func (cli *CLI) BuildInstallCommand(target string) *Command {
	return cli.appCmd("install", target)
}

// BuildTerminateCommand builds `x86sim terminate <bundleID>`.
func (cli *CLI) BuildTerminateCommand(bundleID string) *Command {
	return cli.appCmd("terminate", bundleID)
}

// BuildLaunchCommand builds `x86sim launch <bundleID> [args...]`.
func (cli *CLI) BuildLaunchCommand(bundleID string, args ...string) *Command {
	cmdArgs := make([]string, 0, 2+len(args))
	cmdArgs = append(cmdArgs, "launch", bundleID)
	cmdArgs = append(cmdArgs, args...)

	return cli.appCmd(cmdArgs...)
}

// BuildRCodesignSignCommand builds an ad-hoc `rcodesign sign` invocation for
// signing a staged Mach-O binary with an optional binary identifier and
// entitlements XML file. When rcodesignBin is empty, DefaultRCodesignExecutable
// is used.
func BuildRCodesignSignCommand(rcodesignBin, binaryIdentifier, entitlementsXMLPath, targetPath string) *Command {
	bin := strings.TrimSpace(rcodesignBin)
	if bin == "" {
		bin = DefaultRCodesignExecutable
	}

	args := make([]string, 0, 6)
	args = append(args, "sign")

	if trimmedID := strings.TrimSpace(binaryIdentifier); trimmedID != "" {
		args = append(args, "--binary-identifier", trimmedID)
	}

	if trimmedXML := strings.TrimSpace(entitlementsXMLPath); trimmedXML != "" {
		args = append(args, "--entitlements-xml-file", trimmedXML)
	}

	args = append(args, targetPath)

	return NewCommand(bin, args...)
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

func (cli *CLI) appCmd(args ...string) *Command {
	if cli.phone != "" {
		args = append([]string{"--phone", cli.phone}, args...)
	}

	return cli.cmd(args...)
}

func (cli *CLI) cmd(args ...string) *Command {
	return NewCommand(cli.executable, args...).WithEnv(cli.baseEnv())
}
