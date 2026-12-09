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

	"k8s.io/apimachinery/pkg/util/validation"
)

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

	if err := environment.Activation.Validate(); err != nil {
		return fmt.Errorf("environment %s: %w", environment.Name, err)
	}

	return nil
}
