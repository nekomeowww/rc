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
	"github.com/nekomeowww/rc/internal/rcnative"
)

// ActivationDirectory returns the directory holding the runtime activation
// metadata and shell scripts: RC_ENV_DIR when set, or the platform runtime
// default such as /run/rc/env on Linux.
func ActivationDirectory() string {
	return cmp.Or(
		strings.TrimSpace(os.Getenv(ActivationDirectoryVariable)),
		filepath.Join(rcnative.Current().Run, ActivationDirectoryName),
	)
}

// ActiveEnvironment returns the currently active Prefix environment name from
// environ, or an empty string when none is active.
func ActiveEnvironment(environ []string) string {
	_, value, _ := utils.LookupEnv(environ, activeEnvironmentVariable)

	return value
}

// RuntimeEnvironments holds the validated Prefix environments mounted in a
// Workspace runtime and computes child process environments when switching
// between them.
type RuntimeEnvironments struct {
	directory  string
	activation processruntime.RuntimeActivation
}

// OpenRuntimeEnvironments reads and validates activation.json from directory.
func OpenRuntimeEnvironments(directory string) (*RuntimeEnvironments, error) {
	path := filepath.Join(directory, ActivationMetadataFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read activation metadata %s: %w", path, err)
	}

	var activation processruntime.RuntimeActivation
	if err := json.Unmarshal(data, &activation); err != nil {
		return nil, fmt.Errorf("decode activation metadata %s: %w", path, err)
	}
	if err := activation.Validate(); err != nil {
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

// Resolve returns the named Prefix environment, or an error when it is not
// mounted. An empty name falls back to the default environment.
func (environments *RuntimeEnvironments) Resolve(name string) (processruntime.EnvironmentActivation, error) {
	target := cmp.Or(strings.TrimSpace(name), environments.activation.Default)
	if target == "" {
		return processruntime.EnvironmentActivation{}, fmt.Errorf("no environment specified and no default environment is configured")
	}

	found, ok := lo.Find(environments.activation.Environments, func(environment processruntime.EnvironmentActivation) bool {
		return environment.Name == target
	})
	if !ok {
		return processruntime.EnvironmentActivation{}, fmt.Errorf("unknown environment %q", target)
	}

	return found, nil
}

// BuildEnvironment derives a child process environment from baseEnv with the
// named Prefix environment active. Any previously active Prefix environment
// recorded in baseEnv is deactivated first so switching leaves no stale
// variables or duplicate PATH entries.
func (environments *RuntimeEnvironments) BuildEnvironment(baseEnv []string, name string) ([]string, error) {
	target, err := environments.Resolve(name)
	if err != nil {
		return nil, err
	}

	values := make(map[string]string, len(baseEnv))
	for _, entry := range baseEnv {
		if key, value, ok := strings.Cut(entry, "="); ok {
			values[key] = value
		}
	}

	if previousName := values[activeEnvironmentVariable]; previousName != "" {
		if previous, ok := lo.Find(environments.activation.Environments, func(environment processruntime.EnvironmentActivation) bool {
			return environment.Name == previousName
		}); ok {
			deactivateEnvMap(values, previous)
		}
	}

	for _, variable := range target.Activation.Env {
		saveEnvVar(values, variable.Name)
		values[variable.Name] = variable.Value
	}
	if len(target.Activation.PathPrepend) > 0 {
		saveEnvVar(values, "PATH")
		values["PATH"] = prependPathEntries(values["PATH"], target.Activation.PathPrepend)
	}

	values[activeEnvironmentVariable] = target.Name
	if target.Prefix != "" {
		values[processruntime.PrefixVariable] = target.Prefix
	} else {
		delete(values, processruntime.PrefixVariable)
	}

	return lo.Map(slices.Sorted(maps.Keys(values)), func(key string, _ int) string {
		return key + "=" + values[key]
	}), nil
}

// PrepareShell resolves the interactive shell command and child environment
// for launching a subshell with the named Prefix environment active.
func (environments *RuntimeEnvironments) PrepareShell(baseEnv []string, name string, shellCommand []string) ([]string, []string, error) {
	childEnv, err := environments.BuildEnvironment(baseEnv, name)
	if err != nil {
		return nil, nil, err
	}
	if len(shellCommand) == 0 {
		shellCommand = resolveDefaultShell()
	}

	argv, overrides := ActivateShell(environments.directory, shellCommand, nil)

	return argv, utils.MergeEnv(childEnv, overrides), nil
}

func resolveDefaultShell() []string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return []string{shell}
	}
	if goruntime.GOOS == runtimeOSWindows {
		if path, err := exec.LookPath("pwsh"); err == nil {
			return []string{path}
		}

		return []string{"powershell"}
	}
	for _, candidate := range []string{
		"/bin/bash",
		"bash",
		"/bin/sh",
	} {
		if path, err := exec.LookPath(candidate); err == nil {
			return []string{path}
		}
	}

	return []string{"/bin/sh"}
}

func deactivateEnvMap(values map[string]string, previous processruntime.EnvironmentActivation) {
	for _, variable := range previous.Activation.Env {
		restoreEnvVar(values, variable.Name)
	}
	if len(previous.Activation.PathPrepend) > 0 {
		if saved, ok := values[savedVariablePrefix+"PATH"]; ok {
			values["PATH"] = saved
			delete(values, savedVariablePrefix+"PATH")
		} else {
			values["PATH"] = removePathEntries(values["PATH"], previous.Activation.PathPrepend)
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
