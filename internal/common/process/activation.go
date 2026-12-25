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

package process

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/validation"
)

// ActivationStatePrefix starts the variables that the activation scripts own:
// RC_ENV_ACTIVE names the active Prefix environment, RC_ENV_HOME_ACTIVE marks
// the Home environment as applied, and RC_ENV_SAVED_<VAR> holds the value
// that activating an environment replaced.
const ActivationStatePrefix = "RC_ENV_"

// ActivationFileFlag is the rc-kube runtime container flag naming the file that holds
// the JSON RuntimeActivation of the runtime Pod.
const ActivationFileFlag = "activation-file"

// RuntimeActivation is the wire form of the activation of every environment
// that a runtime Pod mounts. The Home activation always applies; a shell
// switches between the Prefix environments, and Default is the one that new
// shells and processes started without a shell begin with.
type RuntimeActivation struct {
	Home         Activation              `json:"home"`
	Environments []EnvironmentActivation `json:"environments,omitempty"`
	Default      string                  `json:"default,omitempty"`
}

// Validate checks every activation and requires Default to name a Prefix
// environment.
func (activation RuntimeActivation) Validate() error {
	err := activation.Home.Validate()
	if err != nil {
		return fmt.Errorf("home environment: %w", err)
	}

	for _, environment := range activation.Environments {
		err := environment.Validate()
		if err != nil {
			return err
		}
	}

	names := lo.Map(activation.Environments, func(environment EnvironmentActivation, _ int) string { return environment.Name })
	if duplicates := lo.FindDuplicates(names); len(duplicates) > 0 {
		return errors.New("environment " + duplicates[0] + " is listed twice")
	}

	if activation.Default != "" && !slices.Contains(names, activation.Default) {
		return errors.New("default environment " + activation.Default + " is not a Prefix environment of the runtime")
	}

	return nil
}

// EnvironmentActivation is the activation of one Prefix environment, which a
// shell can switch to by name.
type EnvironmentActivation struct {
	Name string `json:"name"`
	// Prefix is the directory the environment is mounted at, which
	// activating it exports as RC_ENV_PREFIX.
	Prefix     string     `json:"prefix,omitempty"`
	Activation Activation `json:"activation"`
}

// Validate requires a Kubernetes object name, which is also safe as a
// directory name and inside shell quotes, and a valid activation.
func (environment EnvironmentActivation) Validate() error {
	if problems := validation.IsDNS1123Subdomain(environment.Name); len(problems) > 0 {
		return fmt.Errorf("environment name %q is invalid: %s", environment.Name, problems[0])
	}

	err := environment.Activation.Validate()
	if err != nil {
		return fmt.Errorf("environment %s: %w", environment.Name, err)
	}

	return nil
}

// Activation is what activating one environment does: set variables, put
// directories in front of PATH, and source shell hooks, in that order.
type Activation struct {
	Env         []ActivationVariable  `json:"env,omitempty"`
	PathPrepend []string              `json:"pathPrepend,omitempty"`
	ShellHooks  []ActivationShellHook `json:"shellHooks,omitempty"`
}

// Validate checks every variable and hook, and rejects a variable set twice.
func (activation Activation) Validate() error {
	for _, variable := range activation.Env {
		err := variable.Validate()
		if err != nil {
			return err
		}
	}

	names := lo.Map(activation.Env, func(variable ActivationVariable, _ int) string { return variable.Name })
	if duplicates := lo.FindDuplicates(names); len(duplicates) > 0 {
		return errors.New("activation variable " + duplicates[0] + " is set twice")
	}

	if slices.Contains(activation.PathPrepend, "") {
		return errors.New("activation pathPrepend has an empty entry")
	}

	for _, hook := range activation.ShellHooks {
		err := hook.Validate()
		if err != nil {
			return err
		}
	}

	return nil
}

// ActivationVariable is one variable that an activation sets.
type ActivationVariable struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// Validate reports a name that shells cannot export or that the activation
// scripts own: PATH, which pathPrepend changes, and the RC_ENV_ variables
// that record activation state.
func (variable ActivationVariable) Validate() error {
	if !isShellIdentifier(variable.Name) {
		return fmt.Errorf("activation variable %q is not a shell identifier", variable.Name)
	}

	if strings.EqualFold(variable.Name, "PATH") {
		return errors.New("activation variable PATH is set through pathPrepend")
	}

	if strings.HasPrefix(strings.ToUpper(variable.Name), ActivationStatePrefix) {
		return fmt.Errorf("activation variable %s uses the reserved %s prefix", variable.Name, ActivationStatePrefix)
	}

	return nil
}

func isShellIdentifier(name string) bool {
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		return false
	}

	for _, character := range name {
		if character != '_' && (character < 'A' || character > 'Z') && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}

	return true
}

// ActivationShellHook is a script that shells source on activation: either a
// file inside a mounted environment or an inline script.
type ActivationShellHook struct {
	// Path is a script inside the environment. POSIX shells source it unless it
	// ends in .ps1, and PowerShell sources it only when it does.
	Path string `json:"path,omitempty"`
	// Name identifies an inline hook, and Script is its POSIX shell source.
	Name   string `json:"name,omitempty"`
	Script string `json:"script,omitempty"`
}

// Validate requires exactly one of a path and a named inline script.
func (hook ActivationShellHook) Validate() error {
	switch {
	case hook.Path != "" && hook.Name != "":
		return errors.New("activation shell hook sets both a path and a name")
	case hook.Path == "" && hook.Name == "":
		return errors.New("activation shell hook sets neither a path nor a name")
	case hook.Path == "" && hook.Script == "":
		return errors.New("activation shell hook " + hook.Name + " has no script")
	case hook.Path != "" && hook.Script != "":
		return errors.New("activation shell hook " + hook.Path + " has a path and a script")
	}

	return nil
}
