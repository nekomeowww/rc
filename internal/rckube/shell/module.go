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
	"context"

	"github.com/nekomeowww/rc/internal/rckube/module"
)

// ModuleName names the shell activation Module.
const ModuleName module.Name = "shell-activation"

// NewModuleParams configures the shell activation Module.
type NewModuleParams struct {
	// ActivationFile is the JSON runtime activation file.
	ActivationFile string
	// Directory receives the prepared activation scripts.
	Directory string
	// RCPath is the directory of the injected rc-kube to put on PATH; empty
	// leaves PATH alone.
	RCPath string
}

// Module prepares the Home and default activations before any process starts
// without a shell, so those processes inherit them.
type Module struct {
	activationFile string
	directory      string
	options        []ActivationOption
}

// NewModule returns the constructor of the shell activation Module.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		var options []ActivationOption
		if params.RCPath != "" {
			options = append(options, WithRCPath(params.RCPath))
		}

		return &Module{
			activationFile: params.ActivationFile,
			directory:      params.Directory,
			options:        options,
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Start writes the activation scripts.
func (m *Module) Start(context.Context) error {
	return PrepareActivation(m.activationFile, m.directory, m.options...)
}
