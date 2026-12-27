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

package supervisor

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/rckube/module"
)

// ModuleName names the Supervisor Module.
const ModuleName module.Name = "supervisor"

// NewModuleParams configures the Supervisor Module.
type NewModuleParams struct {
	// Supervisor is the process owner the local endpoint serves. Data Plane
	// Modules share it.
	Supervisor *Supervisor
	// SocketPath is the local Unix socket or Windows named pipe.
	SocketPath string
	// StateDirectory and TranscriptScope prepare the persistent process
	// state, as in PrepareTranscriptScope.
	StateDirectory  string
	TranscriptScope string
	// Modules answers the modules action of the local endpoint; nil leaves
	// the action out.
	Modules func() podmanifest.ModuleReport
}

// Module serves the Supervisor on its local endpoint: process control,
// resident services, the OOM watcher, and the Module listing.
type Module struct {
	supervisor      *Supervisor
	server          *Server
	socketPath      string
	stateDirectory  string
	transcriptScope string

	listener net.Listener
}

// NewModule returns the constructor of the Supervisor Module.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		if params.Supervisor == nil {
			return nil, errors.New("supervisor Module needs a Supervisor")
		}

		var options []ServerOption
		if params.Modules != nil {
			options = append(options, WithModuleReport(params.Modules))
		}

		return &Module{
			supervisor:      params.Supervisor,
			server:          NewServer(params.Supervisor, options...),
			socketPath:      params.SocketPath,
			stateDirectory:  params.StateDirectory,
			transcriptScope: params.TranscriptScope,
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Start prepares the transcript scope, recovers the process history, and
// binds the local endpoint. History recovery is fail-open: an unrecoverable
// history error is logged and does not prevent the supervisor from starting.
func (m *Module) Start(context.Context) error {
	err := PrepareTranscriptScope(m.stateDirectory, m.transcriptScope)
	if err != nil {
		return err
	}

	err = m.supervisor.RecoverHistory(time.Now())
	if err != nil {
		m.supervisor.log().Warn(
			"recover process history failed; continuing without recovered history",
			"stateDir", m.stateDirectory,
			"error", err,
		)
	}

	m.listener, err = Listen(m.socketPath)

	return err
}

// Serve accepts local requests until ctx ends, then stops every process.
func (m *Module) Serve(ctx context.Context) error {
	return m.server.ServeListener(ctx, m.listener, m.socketPath)
}

// Stop closes the endpoint and history store when Serve never ran.
func (m *Module) Stop(context.Context) error {
	if m.listener != nil {
		_ = m.listener.Close()
	}

	return m.supervisor.CloseHistory()
}
