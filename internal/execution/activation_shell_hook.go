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

import "errors"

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
