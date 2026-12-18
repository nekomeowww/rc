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

package rckube

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/samber/lo"

	"github.com/nekomeowww/rc/enva/pkg/utils"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	rcnative "github.com/nekomeowww/rc/internal/runtime/native"
)

// ShellFormat selects the syntax rendered by EnvironmentDiff.Format.
type ShellFormat string

const (
	// ShellFormatPOSIX renders POSIX shell export/unset statements (sh, bash, zsh).
	ShellFormatPOSIX ShellFormat = "posix"
	// ShellFormatFish renders fish set -gx / set -e statements.
	ShellFormatFish ShellFormat = "fish"
	// ShellFormatPowerShell renders PowerShell Set-Item / Remove-Item statements.
	ShellFormatPowerShell ShellFormat = "pwsh"
)

const (
	shellNameBash       = "bash"
	shellNamePowerShell = "powershell"
)

// ParseShellFormat validates a shell format name or common alias (sh, bash,
// zsh, posix, fish, pwsh, powershell).
func ParseShellFormat(name string) (ShellFormat, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", string(ShellFormatPOSIX), "sh", shellNameBash, "zsh":
		return ShellFormatPOSIX, nil
	case string(ShellFormatFish):
		return ShellFormatFish, nil
	case string(ShellFormatPowerShell), shellNamePowerShell:
		return ShellFormatPowerShell, nil
	default:
		return "", fmt.Errorf("unsupported shell format %q (supported: posix, fish, pwsh)", name)
	}
}

// ActivationDirectory returns the directory holding the runtime activation
// metadata and shell scripts: RC_ENV_DIR when set, or the platform runtime
// default such as /run/rc/env on Linux.
func ActivationDirectory() string {
	return cmp.Or(
		strings.TrimSpace(os.Getenv(ActivationDirectoryVariable)),
		filepath.Join(rcnative.Current().Run, ActivationDirectoryName),
	)
}

// ActiveEnvironment returns the raw RC_ENV_ACTIVE value from environ, or an
// empty string when none is active.
func ActiveEnvironment(environ []string) string {
	_, value, _ := utils.LookupEnv(environ, activeEnvironmentVariable)

	return value
}

// ActiveEnvironments returns the ordered list of currently active Prefix
// environment names recorded in environ.
func ActiveEnvironments(environ []string) []string {
	return splitEnvironmentNames(ActiveEnvironment(environ))
}

// EnvironmentDiff describes the variable mutations needed to transition from a
// base environment to a target environment.
type EnvironmentDiff struct {
	Set   map[string]string `json:"set"`
	Unset []string          `json:"unset"`
}

// Format renders diff as shell statements in format so callers can apply it
// with eval / source / Invoke-Expression.
func (diff EnvironmentDiff) Format(format ShellFormat) string {
	var output strings.Builder

	for _, key := range diff.Unset {
		switch format {
		case ShellFormatFish:
			fmt.Fprintf(&output, "set -e %s\n", key)
		case ShellFormatPowerShell:
			fmt.Fprintf(&output, "Remove-Item -LiteralPath %s -ErrorAction SilentlyContinue\n", powerShellQuote("Env:"+key))
		default:
			fmt.Fprintf(&output, "unset %s\n", key)
		}
	}

	for _, key := range slices.Sorted(maps.Keys(diff.Set)) {
		value := diff.Set[key]

		switch format {
		case ShellFormatFish:
			fmt.Fprintf(&output, "set -gx %s %s\n", key, fishQuote(value))
		case ShellFormatPowerShell:
			fmt.Fprintf(&output, "Set-Item -LiteralPath %s -Value %s\n", powerShellQuote("Env:"+key), powerShellQuote(value))
		default:
			fmt.Fprintf(&output, "export %s=%s\n", key, posixQuote(value))
		}
	}

	return output.String()
}

// RuntimeEnvironments holds the validated Prefix environments mounted in a
// Workspace runtime and computes child process environments when switching
// between or stacking them.
type RuntimeEnvironments struct {
	directory  string
	activation processruntime.RuntimeActivation
}

// NewEmptyRuntimeEnvironments returns a RuntimeEnvironments with no mounted
// Prefix environments for directory, used when a Workspace has no activation
// metadata written in the default activation directory.
func NewEmptyRuntimeEnvironments(directory string) *RuntimeEnvironments {
	return &RuntimeEnvironments{
		directory: directory,
	}
}

// OpenRuntimeEnvironments reads and validates activation.json from directory.
func OpenRuntimeEnvironments(directory string) (*RuntimeEnvironments, error) {
	path := filepath.Join(directory, ActivationMetadataFileName)

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read activation metadata %s: %w", path, err)
	}

	var activation processruntime.RuntimeActivation

	err = json.Unmarshal(data, &activation)
	if err != nil {
		return nil, fmt.Errorf("decode activation metadata %s: %w", path, err)
	}

	err = activation.Validate()
	if err != nil {
		return nil, fmt.Errorf("validate activation metadata %s: %w", path, err)
	}

	return &RuntimeEnvironments{
		directory:  directory,
		activation: activation,
	}, nil
}

// Default returns the name of the default Prefix environment, or empty when
// none is configured.
func (environments *RuntimeEnvironments) Default() string {
	return environments.activation.Default
}

// Environments returns the mounted Prefix environments in order.
func (environments *RuntimeEnvironments) Environments() []processruntime.EnvironmentActivation {
	return environments.activation.Environments
}

// Resolve returns the named Prefix environment, or an error listing available
// environments when it is not mounted. An empty name falls back to the default
// environment.
func (environments *RuntimeEnvironments) Resolve(name string) (processruntime.EnvironmentActivation, error) {
	target := cmp.Or(strings.TrimSpace(name), environments.activation.Default)
	if target == "" {
		return processruntime.EnvironmentActivation{}, environments.missingDefaultError()
	}

	found, ok := lo.Find(environments.activation.Environments, func(environment processruntime.EnvironmentActivation) bool {
		return environment.Name == target
	})
	if !ok {
		return processruntime.EnvironmentActivation{}, environments.unknownEnvironmentError(target)
	}

	return found, nil
}

// ResolveSpec resolves a single environment name or a comma-separated list of
// environment names to stack in order (later names layer on top of earlier
// ones). An empty spec falls back to the default environment.
func (environments *RuntimeEnvironments) ResolveSpec(spec string) ([]processruntime.EnvironmentActivation, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		target, err := environments.Resolve("")
		if err != nil {
			return nil, err
		}

		return []processruntime.EnvironmentActivation{target}, nil
	}

	parts := strings.Split(trimmed, ",")

	names := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("empty environment name in %q", spec)
		}

		names = append(names, name)
	}

	uniqueNames := lo.Uniq(names)

	resolved := make([]processruntime.EnvironmentActivation, 0, len(uniqueNames))
	for _, name := range uniqueNames {
		target, err := environments.Resolve(name)
		if err != nil {
			return nil, err
		}

		resolved = append(resolved, target)
	}

	return resolved, nil
}

// BuildEnvironment derives a child process environment from baseEnv with the
// named Prefix environment (or comma-separated stack) active. Any previously
// active Prefix environments recorded in baseEnv are deactivated first so
// switching leaves no stale variables or duplicate PATH entries.
func (environments *RuntimeEnvironments) BuildEnvironment(baseEnv []string, spec string) ([]string, error) {
	targets, err := environments.ResolveSpec(spec)
	if err != nil {
		return nil, err
	}

	values := environToMap(baseEnv)
	deactivatePrevious(values, environments.activation.Environments)

	// Record saved values only once per variable across stacked targets so a
	// later deactivation restores the true pre-activation value.
	savedInBatch := make(map[string]struct{})
	saveOnce := func(name string) {
		if _, alreadySaved := savedInBatch[name]; alreadySaved {
			return
		}

		savedInBatch[name] = struct{}{}
		saveEnvVar(values, name)
	}

	var (
		activeNames []string
		lastPrefix  string
	)

	for _, target := range targets {
		for _, variable := range target.Activation.Env {
			saveOnce(variable.Name)
			values[variable.Name] = variable.Value
		}

		if len(target.Activation.PathPrepend) > 0 {
			saveOnce("PATH")

			values["PATH"] = prependPathEntries(values["PATH"], target.Activation.PathPrepend)
		}

		activeNames = append(activeNames, target.Name)
		if target.Prefix != "" {
			lastPrefix = target.Prefix
		}
	}

	values[activeEnvironmentVariable] = strings.Join(activeNames, ",")
	if lastPrefix != "" {
		values[processruntime.PrefixVariable] = lastPrefix
	} else {
		delete(values, processruntime.PrefixVariable)
	}

	return lo.Map(slices.Sorted(maps.Keys(values)), func(key string, _ int) string {
		return key + "=" + values[key]
	}), nil
}

// ComputeDiff returns the exact variable additions, updates, and removals
// required to transition baseEnv to the environment(s) named by spec.
func (environments *RuntimeEnvironments) ComputeDiff(baseEnv []string, spec string) (EnvironmentDiff, error) {
	targetEnv, err := environments.BuildEnvironment(baseEnv, spec)
	if err != nil {
		return EnvironmentDiff{}, err
	}

	before := environToMap(baseEnv)
	after := environToMap(targetEnv)

	diff := EnvironmentDiff{
		Set:   make(map[string]string),
		Unset: []string{},
	}

	for key, afterValue := range after {
		if beforeValue, existed := before[key]; !existed || beforeValue != afterValue {
			diff.Set[key] = afterValue
		}
	}

	for key := range before {
		if _, exists := after[key]; !exists {
			diff.Unset = append(diff.Unset, key)
		}
	}

	slices.Sort(diff.Unset)

	return diff, nil
}

// PrepareShell resolves the interactive shell command and child environment
// for launching a subshell with the named Prefix environment(s) active.
func (environments *RuntimeEnvironments) PrepareShell(baseEnv []string, spec string, shellCommand []string) ([]string, []string, error) {
	childEnv, err := environments.BuildEnvironment(baseEnv, spec)
	if err != nil {
		return nil, nil, err
	}

	if len(shellCommand) == 0 {
		shellCommand = resolveDefaultShell()
	}

	argv, overrides := ActivateShell(environments.directory, shellCommand, nil)

	return argv, utils.MergeEnv(childEnv, overrides), nil
}

func (environments *RuntimeEnvironments) availableNames() []string {
	return lo.Map(environments.activation.Environments, func(environment processruntime.EnvironmentActivation, _ int) string {
		return environment.Name
	})
}

func (environments *RuntimeEnvironments) unknownEnvironmentError(name string) error {
	available := environments.availableNames()
	if len(available) == 0 {
		return fmt.Errorf("unknown environment %q (no Prefix environments are mounted)", name)
	}

	return fmt.Errorf("unknown environment %q (available: %s)", name, strings.Join(available, ", "))
}

func (environments *RuntimeEnvironments) missingDefaultError() error {
	available := environments.availableNames()
	if len(available) == 0 {
		return errors.New("no environment specified and no Prefix environments are mounted")
	}

	return fmt.Errorf("no environment specified and no default environment is configured (available: %s)", strings.Join(available, ", "))
}

func resolveDefaultShell() []string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return []string{shell}
	}

	if goruntime.GOOS == runtimeOSWindows {
		path, err := exec.LookPath("pwsh")
		if err == nil {
			return []string{path}
		}

		return []string{shellNamePowerShell}
	}

	for _, candidate := range []string{
		"/bin/bash",
		shellNameBash,
		"/bin/sh",
	} {
		path, err := exec.LookPath(candidate)
		if err == nil {
			return []string{path}
		}
	}

	return []string{"/bin/sh"}
}

func splitEnvironmentNames(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	return lo.Filter(lo.Map(strings.Split(raw, ","), func(part string, _ int) string {
		return strings.TrimSpace(part)
	}), func(name string, _ int) bool {
		return name != ""
	})
}

func environToMap(environ []string) map[string]string {
	values := make(map[string]string, len(environ))
	for _, entry := range environ {
		if key, value, ok := strings.Cut(entry, "="); ok {
			values[key] = value
		}
	}

	return values
}

func deactivatePrevious(values map[string]string, mounted []processruntime.EnvironmentActivation) {
	previousNames := splitEnvironmentNames(values[activeEnvironmentVariable])
	if len(previousNames) == 0 {
		return
	}

	restored := make(map[string]struct{})
	restoreOnce := func(name string) {
		if _, alreadyRestored := restored[name]; alreadyRestored {
			return
		}

		restored[name] = struct{}{}
		restoreEnvVar(values, name)
	}

	for _, name := range slices.Backward(previousNames) {
		previous, ok := lo.Find(mounted, func(environment processruntime.EnvironmentActivation) bool {
			return environment.Name == name
		})
		if !ok {
			continue
		}

		for _, variable := range previous.Activation.Env {
			restoreOnce(variable.Name)
		}

		if len(previous.Activation.PathPrepend) > 0 {
			if _, alreadyRestored := restored["PATH"]; !alreadyRestored {
				restored["PATH"] = struct{}{}

				if saved, ok := values[savedVariablePrefix+"PATH"]; ok {
					values["PATH"] = saved
					delete(values, savedVariablePrefix+"PATH")
				} else {
					values["PATH"] = removePathEntries(values["PATH"], previous.Activation.PathPrepend)
				}
			}
		}
	}

	delete(values, activeEnvironmentVariable)
	delete(values, processruntime.PrefixVariable)
}

func saveEnvVar(values map[string]string, name string) {
	savedKey := savedVariablePrefix + name
	if current, ok := values[name]; ok {
		values[savedKey] = current
	} else {
		delete(values, savedKey)
	}
}

func restoreEnvVar(values map[string]string, name string) {
	savedKey := savedVariablePrefix + name
	if saved, ok := values[savedKey]; ok {
		values[name] = saved
		delete(values, savedKey)
	} else {
		delete(values, name)
	}
}

func prependPathEntries(current string, additions []string) string {
	entries := lo.Filter(append(slices.Clone(additions), filepath.SplitList(current)...), func(entry string, _ int) bool {
		return entry != ""
	})

	return strings.Join(lo.Uniq(entries), string(os.PathListSeparator))
}

func removePathEntries(current string, removed []string) string {
	entries := lo.Filter(filepath.SplitList(current), func(entry string, _ int) bool {
		return entry != "" && !slices.Contains(removed, entry)
	})

	return strings.Join(entries, string(os.PathListSeparator))
}

func fishQuote(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)

	return "'" + escaped + "'"
}
