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

package actions

import (
	"context"
	"io"

	"github.com/nekomeowww/rc/internal/common/lifecycle"
	"github.com/nekomeowww/rc/internal/rckube/module"
)

// ModuleName names the initialize actions Module.
const ModuleName module.Name = "initialize-actions"

// NewModuleParams configures the initialize actions Module.
type NewModuleParams struct {
	// EncodedActions is the --initialize-actions argument.
	EncodedActions string
	Stdout         io.Writer
	Stderr         io.Writer
}

// Module runs the lifecycle actions of the runtime container once, before
// the Supervisor serves and before readiness.
type Module struct {
	actions []lifecycle.Action
	stdout  io.Writer
	stderr  io.Writer
}

// NewModule returns the constructor of the initialize actions Module. It
// fails when the actions do not decode.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		actions, err := lifecycle.Decode(params.EncodedActions)
		if err != nil {
			return nil, err
		}

		return &Module{actions: actions, stdout: params.Stdout, stderr: params.Stderr}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Start runs the actions in order and returns the first failure. They run
// as part of Start, not Serve, because the container is not ready until they
// finished.
func (m *Module) Start(ctx context.Context) error {
	return Run(ctx, m.actions, nil, m.stdout, m.stderr)
}
