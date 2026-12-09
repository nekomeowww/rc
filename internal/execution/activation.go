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

package execution

import (
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"
)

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
		return fmt.Errorf("activation variable %s is set twice", duplicates[0])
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
