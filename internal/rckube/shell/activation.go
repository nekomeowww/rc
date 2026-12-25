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

package shell

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

// runtimeOSWindows is the runtime.GOOS value of Windows builds.
const runtimeOSWindows = "windows"

const (
	// ActivationDirectoryName is the directory under the runtime root that
	// holds the activation scripts, such as /run/rc/env on Linux.
	ActivationDirectoryName = podlayout.EnvDirectoryName
	// ProfileScriptName is the POSIX profile stub under the activation
	// directory. Shells source it to restore PATH and run shell hooks.
	ProfileScriptName = "profile.sh"
	// PowerShellProfileScriptName is the PowerShell profile stub under the
	// activation directory.
	PowerShellProfileScriptName = "profile.ps1"
	// ActivationMetadataFileName stores the RuntimeActivation JSON inside the
	// activation directory so enva can inspect and switch environments without
	// parsing shell scripts.
	ActivationMetadataFileName = "activation.json"
	// ActivationDirectoryVariable names the environment variable that points
	// enva to the activation directory (defaults to /run/rc/env on Linux).
	ActivationDirectoryVariable = processwire.ActivationStatePrefix + "DIR"
	// defaultEnvironmentFileName holds the name of the default Prefix
	// environment on one line.
	defaultEnvironmentFileName = "default"
	// ShellDirectoryName is the directory under the activation directory
	// that holds the startup files of the interactive shells rc-kube starts.
	ShellDirectoryName = "shell"
	// bashStartupFileName is the --rcfile of an interactive bash, and
	// zshDirectoryName the ZDOTDIR of an interactive zsh, in the shell
	// directory.
	bashStartupFileName = "bashrc"
	zshDirectoryName    = "zdotdir"
	// userZdotdirVariable keeps the ZDOTDIR that ActivateShell replaced.
	userZdotdirVariable       = processwire.ActivationStatePrefix + "USER_ZDOTDIR"
	homeActiveVariable        = processwire.ActivationStatePrefix + "HOME_ACTIVE"
	activeEnvironmentVariable = processwire.ActivationStatePrefix + "ACTIVE"
	savedVariablePrefix       = processwire.ActivationStatePrefix + "SAVED_"
)

//go:embed activation/*.tmpl
var activationTemplateFiles embed.FS

var activationTemplates = template.Must(template.New("activation").
	Delims("[[", "]]").
	Funcs(template.FuncMap{
		"sh":            posixQuote,
		"ps":            powerShellQuote,
		"pathSeparator": func() string { return string(os.PathListSeparator) },
		"join":          strings.Join,
		// The variables the scripts keep their state in are named once, in
		// Go, for the scripts and for rc-kube's own environment.
		"active":         func() string { return activeEnvironmentVariable },
		"homeActive":     func() string { return homeActiveVariable },
		"saved":          func() string { return savedVariablePrefix },
		"prefixVariable": func() string { return processwire.PrefixVariable },
		"userZdotdir":    func() string { return userZdotdirVariable },
		"profileScript":  func() string { return ProfileScriptName },
	}).
	ParseFS(activationTemplateFiles, "activation/*.tmpl"))

// ActivationOption configures PrepareActivation.
type ActivationOption func(*activationOptions)

type activationOptions struct {
	rcPath        []string
	systemBashrcs []string
}

// defaultSystemBashrcs are the system-wide startup files of an interactive
// bash: Debian's bash reads /etc/bash.bashrc and Fedora's /etc/bashrc. The
// bashrc of the shells rc-kube starts reads the first that exists, as their
// bash would.
var defaultSystemBashrcs = []string{
	"/etc/bash.bashrc",
	"/etc/bashrc",
}

// WithSystemBashrcs replaces the system-wide bash startup files that the
// bashrc of the shells rc-kube starts reads, defaultSystemBashrcs.
func WithSystemBashrcs(paths ...string) ActivationOption {
	return func(options *activationOptions) {
		options.systemBashrcs = paths
	}
}

// WithRCPath names the directories rc puts on PATH for every process, such as
// the directory of an injected rc-kube. profile.sh puts them back on PATH
// when a login shell's /etc/profile has reset it.
func WithRCPath(directories ...string) ActivationOption {
	return func(options *activationOptions) {
		options.rcPath = append(options.rcPath, directories...)
	}
}

// activationScript is the input of one activation template. Name is empty for
// the Home environment. RCPath is only set for profile.sh.
type activationScript struct {
	Directory     string
	SystemBashrcs []string
	Name          string
	Prefix        string
	Activation    processwire.Activation
	Names         []string
	ShellHooks    []string
	RCPath        []string
}

// File returns a path under the activation directory.
func (script activationScript) File(parts ...string) string {
	return filepath.Join(append([]string{script.Directory}, parts...)...)
}

// PrepareActivation reads the RuntimeActivation in path, writes its scripts
// under directory, and applies the Home and default activations to the
// environment of rc-kube, which every process it starts inherits.
func PrepareActivation(path, directory string, opts ...ActivationOption) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read runtime activation: %w", err)
	}

	var activation processwire.RuntimeActivation

	err = json.Unmarshal(data, &activation)
	if err != nil {
		return fmt.Errorf("unmarshal runtime activation: %w", err)
	}

	err = activation.Validate()
	if err != nil {
		return fmt.Errorf("validate runtime activation: %w", err)
	}

	err = writeActivationScripts(directory, activation, opts...)
	if err != nil {
		return err
	}

	return activateProcessEnvironment(directory, activation)
}

// writeActivationScripts replaces directory with the activation scripts of
// activation:
//
//	profile.sh, profile.ps1                shell startup hook (PATH + hooks)
//	activation.json                        RuntimeActivation metadata for enva
//	default                                the default Prefix environment, if any
//	home/activate.sh, home/activate.ps1    the Home environment
//	envs/<name>/activate.sh, activate.ps1  startup activation per environment
//	home or envs/<name>: hooks.sh, hooks.ps1, and hooks/<n>.sh for inline hooks
func writeActivationScripts(directory string, activation processwire.RuntimeActivation, opts ...ActivationOption) error {
	options := activationOptions{
		systemBashrcs: defaultSystemBashrcs,
	}
	for _, opt := range opts {
		opt(&options)
	}

	err := os.RemoveAll(directory)
	if err != nil {
		return fmt.Errorf("remove activation directory: %w", err)
	}

	names := lo.Map(activation.Environments, func(environment processwire.EnvironmentActivation, _ int) string { return environment.Name })
	write := func(content []byte, parts ...string) error {
		path := filepath.Join(append([]string{directory}, parts...)...)

		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err != nil {
			return fmt.Errorf("create activation directory: %w", err)
		}

		err = os.WriteFile(path, content, 0o644)
		if err != nil {
			return fmt.Errorf("write %s: %w", path, err)
		}

		return nil
	}
	render := func(name string, data activationScript, parts ...string) error {
		var content bytes.Buffer

		err := activationTemplates.ExecuteTemplate(&content, name+".tmpl", data)
		if err != nil {
			return fmt.Errorf("render %s: %w", name, err)
		}

		return write(content.Bytes(), parts...)
	}
	// renderHooks writes the hook scripts of one environment into the
	// directory at parts, and its inline hooks under hooks/.
	renderHooks := func(data activationScript, parts ...string) error {
		var posixHooks, powerShellHooks []string

		for index, hook := range data.Activation.ShellHooks {
			switch {
			case hook.Path != "" && strings.EqualFold(filepath.Ext(hook.Path), ".ps1"):
				powerShellHooks = append(powerShellHooks, hook.Path)
			case hook.Path != "":
				posixHooks = append(posixHooks, hook.Path)
			default:
				// NOTICE: inline hooks are POSIX shell source (see
				// EnvironmentShellHook.script), so PowerShell does not run them.
				hookParts := append(slices.Clone(parts), "hooks", strconv.Itoa(index)+".sh")

				err := write([]byte(hook.Script), hookParts...)
				if err != nil {
					return err
				}

				posixHooks = append(posixHooks, data.File(hookParts...))
			}
		}

		data.ShellHooks = posixHooks

		err := render("hooks.sh", data, append(slices.Clone(parts), "hooks.sh")...)
		if err != nil {
			return err
		}

		data.ShellHooks = powerShellHooks

		return render("hooks.ps1", data, append(slices.Clone(parts), "hooks.ps1")...)
	}

	home := activationScript{
		Directory:  directory,
		Activation: activation.Home,
		Names:      names,
	}

	err = renderHooks(home, "home")
	if err != nil {
		return err
	}

	err = render("home.sh", home, "home", "activate.sh")
	if err != nil {
		return err
	}

	err = render("home.ps1", home, "home", "activate.ps1")
	if err != nil {
		return err
	}

	for _, environment := range activation.Environments {
		data := activationScript{
			Directory:  directory,
			Name:       environment.Name,
			Prefix:     environment.Prefix,
			Activation: environment.Activation,
			Names:      names,
		}

		err := renderHooks(data, "envs", environment.Name)
		if err != nil {
			return err
		}

		for _, script := range []string{"activate.sh", "activate.ps1"} {
			err := render(script, data, "envs", environment.Name, script)
			if err != nil {
				return err
			}
		}
	}

	profile := home

	profile.RCPath = options.rcPath

	err = render("profile.sh", profile, ProfileScriptName)
	if err != nil {
		return err
	}

	err = render("profile.ps1", home, PowerShellProfileScriptName)
	if err != nil {
		return err
	}

	metadata, err := json.Marshal(activation)
	if err != nil {
		return fmt.Errorf("marshal runtime activation metadata: %w", err)
	}

	err = write(metadata, ActivationMetadataFileName)
	if err != nil {
		return err
	}

	shells := home

	shells.SystemBashrcs = options.systemBashrcs

	for name, parts := range map[string][]string{
		"shell-bashrc":   {ShellDirectoryName, bashStartupFileName},
		"shell-zshenv":   {ShellDirectoryName, zshDirectoryName, ".zshenv"},
		"shell-zprofile": {ShellDirectoryName, zshDirectoryName, ".zprofile"},
		"shell-zshrc":    {ShellDirectoryName, zshDirectoryName, ".zshrc"},
	} {
		err := render(name, shells, parts...)
		if err != nil {
			return err
		}
	}

	if activation.Default == "" {
		return nil
	}

	return write([]byte(activation.Default+"\n"), defaultEnvironmentFileName)
}

// activateProcessEnvironment applies the Home activation and then the
// default activation to the environment of the calling process, as the
// generated scripts would, so processes started without a shell see the same
// environment as a new shell. Shell hooks need a shell, so it skips them;
// profile.sh sources them when a shell starts. On Unix it also sets ENV, which
// makes interactive sh source profile.sh.
func activateProcessEnvironment(directory string, activation processwire.RuntimeActivation) error {
	prependPath := func(directories []string) error {
		value := strings.Join(directories, string(os.PathListSeparator))
		if current := os.Getenv("PATH"); current != "" {
			value += string(os.PathListSeparator) + current
		}

		return os.Setenv("PATH", value)
	}

	for _, variable := range activation.Home.Env {
		err := os.Setenv(variable.Name, variable.Value)
		if err != nil {
			return fmt.Errorf("set %s: %w", variable.Name, err)
		}
	}

	if len(activation.Home.PathPrepend) > 0 {
		err := prependPath(activation.Home.PathPrepend)
		if err != nil {
			return fmt.Errorf("set PATH: %w", err)
		}
	}

	err := os.Setenv(homeActiveVariable, "1")
	if err != nil {
		return fmt.Errorf("set %s: %w", homeActiveVariable, err)
	}

	err = os.Setenv(ActivationDirectoryVariable, directory)
	if err != nil {
		return fmt.Errorf("set %s: %w", ActivationDirectoryVariable, err)
	}

	if _, found := os.LookupEnv("ENV"); !found && runtime.GOOS != runtimeOSWindows {
		err := os.Setenv("ENV", filepath.Join(directory, ProfileScriptName))
		if err != nil {
			return fmt.Errorf("set ENV: %w", err)
		}
	}

	environment, found := lo.Find(activation.Environments, func(environment processwire.EnvironmentActivation) bool {
		return environment.Name == activation.Default
	})
	if !found {
		return nil
	}

	save := func(name string) error {
		if value, set := os.LookupEnv(name); set {
			return os.Setenv(savedVariablePrefix+name, value)
		}

		return os.Unsetenv(savedVariablePrefix + name)
	}
	for _, variable := range environment.Activation.Env {
		err := save(variable.Name)
		if err != nil {
			return fmt.Errorf("save %s: %w", variable.Name, err)
		}

		err = os.Setenv(variable.Name, variable.Value)
		if err != nil {
			return fmt.Errorf("set %s: %w", variable.Name, err)
		}
	}

	if len(environment.Activation.PathPrepend) > 0 {
		err := save("PATH")
		if err != nil {
			return fmt.Errorf("save PATH: %w", err)
		}

		err = prependPath(environment.Activation.PathPrepend)
		if err != nil {
			return fmt.Errorf("set PATH: %w", err)
		}
	}

	err = os.Setenv(activeEnvironmentVariable, environment.Name)
	if err != nil {
		return fmt.Errorf("set %s: %w", activeEnvironmentVariable, err)
	}

	if environment.Prefix != "" {
		err := os.Setenv(processwire.PrefixVariable, environment.Prefix)
		if err != nil {
			return fmt.Errorf("set %s: %w", processwire.PrefixVariable, err)
		}
	}

	return nil
}

func posixQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func powerShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// ActivateShell returns how to start command, with the environment
// overrides environment, so that an interactive shell activates the
// environments from the scripts in directory without any rc file in the
// image: bash reads the shell directory's bashrc through --rcfile, zsh reads
// a ZDOTDIR whose files read the user's own, and PowerShell dot-sources
// profile.ps1 through -NoExit -Command. sh reads profile.sh through ENV,
// which activateProcessEnvironment sets. A command that runs a script or a
// -c string, or a login bash, which ignores --rcfile, is returned as it is;
// the image's /etc/profile.d stub covers login shells.
func ActivateShell(directory string, command []string, environment map[string]string) ([]string, map[string]string) {
	if len(command) == 0 {
		return command, environment
	}

	arguments := command[1:]
	// optionsOnly reports arguments that are all options, none of them one
	// of rejected or a single-dash group holding one of letters.
	optionsOnly := func(letters string, rejected ...string) bool {
		return lo.EveryBy(arguments, func(argument string) bool {
			if !strings.HasPrefix(argument, "-") || slices.ContainsFunc(rejected, func(option string) bool { return strings.EqualFold(argument, option) }) {
				return false
			}

			return strings.HasPrefix(argument, "--") || !strings.ContainsAny(argument[1:], letters)
		})
	}

	environment = maps.Clone(environment)
	if environment == nil {
		environment = make(map[string]string)
	}

	switch strings.TrimSuffix(strings.ToLower(filepath.Base(command[0])), ".exe") {
	case shellNameBash:
		if optionsOnly("cl", "--login", "--rcfile", "--init-file", "--norc") {
			return append([]string{command[0], "--rcfile", filepath.Join(directory, ShellDirectoryName, bashStartupFileName)}, arguments...), environment
		}
	case "zsh":
		if optionsOnly("c", "--no-rcs", "--no-globalrcs") {
			if zdotdir := cmp.Or(environment["ZDOTDIR"], os.Getenv("ZDOTDIR")); zdotdir != "" {
				environment[userZdotdirVariable] = zdotdir
			}

			environment["ZDOTDIR"] = filepath.Join(directory, ShellDirectoryName, zshDirectoryName)
		}
	case "pwsh", shellNamePowerShell:
		if optionsOnly("", "-c", "-command", "-f", "-file", "-e", "-encodedcommand", "-ec") {
			return append(slices.Clone(command), "-NoExit", "-Command", ". "+powerShellQuote(filepath.Join(directory, PowerShellProfileScriptName))), environment
		}
	}

	return command, environment
}
