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
	"fmt"

	"github.com/samber/lo"
)

// ActivationStatePrefix starts the variables that the activation scripts own:
// RC_ENV_ACTIVE names the active Prefix environment, RC_ENV_HOME_ACTIVE marks
// the Home environment as applied, and RC_ENV_SAVED_<VAR> holds the value
// that activating an environment replaced.
const ActivationStatePrefix = "RC_ENV_"

// ActivationFileFlag is the rc-kube serve flag naming the file that holds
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
		return fmt.Errorf("environment %s is listed twice", duplicates[0])
	}

	if activation.Default != "" && !lo.Contains(names, activation.Default) {
		return fmt.Errorf("default environment %s is not a Prefix environment of the runtime", activation.Default)
	}

	return nil
}
