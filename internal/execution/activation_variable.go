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
	"strings"
)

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
