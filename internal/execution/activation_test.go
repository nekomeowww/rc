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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeActivationValidate(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name       string
		activation RuntimeActivation
		message    string
	}{
		{
			name:       "UnknownDefault",
			activation: RuntimeActivation{Default: "py"},
			message:    "default environment py is not a Prefix environment of the runtime",
		},
		{
			name: "DuplicateEnvironment",
			activation: RuntimeActivation{Environments: []EnvironmentActivation{
				{Name: "py"},
				{Name: "py"},
			}},
			message: "environment py is listed twice",
		},
		{
			name:       "InvalidEnvironmentName",
			activation: RuntimeActivation{Environments: []EnvironmentActivation{{Name: "../py"}}},
			message:    `environment name "../py" is invalid`,
		},
		{
			name:       "PathVariable",
			activation: RuntimeActivation{Home: Activation{Env: []ActivationVariable{{Name: "PATH"}}}},
			message:    "activation variable PATH is set through pathPrepend",
		},
		{
			name:       "ReservedVariable",
			activation: RuntimeActivation{Home: Activation{Env: []ActivationVariable{{Name: "RC_ENV_ACTIVE"}}}},
			message:    "activation variable RC_ENV_ACTIVE uses the reserved RC_ENV_ prefix",
		},
		{
			name: "DuplicateVariable",
			activation: RuntimeActivation{Home: Activation{Env: []ActivationVariable{
				{Name: "A"},
				{Name: "A"},
			}}},
			message: "activation variable A is set twice",
		},
		{
			name:       "EmptyPathEntry",
			activation: RuntimeActivation{Home: Activation{PathPrepend: []string{""}}},
			message:    "activation pathPrepend has an empty entry",
		},
		{
			name:       "HookWithPathAndName",
			activation: RuntimeActivation{Home: Activation{ShellHooks: []ActivationShellHook{{Path: "/hook.sh", Name: "hook"}}}},
			message:    "activation shell hook sets both a path and a name",
		},
		{
			name:       "InlineHookWithoutScript",
			activation: RuntimeActivation{Home: Activation{ShellHooks: []ActivationShellHook{{Name: "hook"}}}},
			message:    "activation shell hook hook has no script", //nolint:dupword // hook is named "hook"
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			err := testCase.activation.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), testCase.message)
		})
	}
}
