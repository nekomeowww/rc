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

package editsession

import (
	"context"

	"github.com/nekomeowww/rc/internal/rckube/module"
)

// ModuleName names the edit session Module.
const ModuleName module.Name = "edit-session"

// NewModuleParams configures the edit session Module.
type NewModuleParams struct {
	// Home is the Home directory the session tracks.
	Home string
	// TrackedPrefix is the Prefix environment the session edits, if any.
	TrackedPrefix string
	// BaselineFile receives the snapshot; empty means BaselineFile().
	BaselineFile string
}

// Module snapshots the files of an environment edit session when it starts,
// so env propose can compare the session's end with its start.
type Module struct {
	baselineFile string
	tracking     SessionTracking
}

// NewModule returns the constructor of the edit session Module.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		baseline := params.BaselineFile
		if baseline == "" {
			baseline = BaselineFile()
		}

		return &Module{
			baselineFile: baseline,
			tracking:     NewSessionTracking(params.Home, WithTrackedPrefix(params.TrackedPrefix)),
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Start writes the session baseline.
func (m *Module) Start(context.Context) error {
	return PrepareSessionBaseline(m.baselineFile, m.tracking)
}
