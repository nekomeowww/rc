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

// Package opsserver is the rc-kube Module that serves the Kubelet health
// listener (/healthz) of a runtime container.
package opsserver

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/nekomeowww/rc/internal/rckube/module"
	"github.com/nekomeowww/rc/pkg/opshttp"
)

// ModuleName names the health listener Module.
const ModuleName module.Name = "opsserver"

// NewModuleParams configures the health listener Module.
type NewModuleParams struct {
	// Address is the TCP address of the listener, for example ":18080".
	Address string
	// Ready gates /healthz, normally Runner.Ready: every required Module is
	// Running.
	Ready func() bool
}

// Module serves /healthz on a TCP listener.
//
// NOTICE: the listener is reachable on the Pod IP, so it serves only
// /healthz. The Module table is served on the local Supervisor socket
// (design decision R3).
type Module struct {
	address string
	server  *opshttp.Server

	listener net.Listener
}

// NewModule returns the constructor of the health listener Module.
func NewModule() func(params NewModuleParams) (*Module, error) {
	return func(params NewModuleParams) (*Module, error) {
		if params.Ready == nil {
			return nil, errors.New("health listener Module needs a readiness check")
		}

		return &Module{
			address: params.Address,
			server:  opshttp.New(params.Address, opshttp.WithReadinessCheck(params.Ready)),
		}, nil
	}
}

// Name returns ModuleName.
func (m *Module) Name() module.Name { return ModuleName }

// Start binds the listener.
func (m *Module) Start(ctx context.Context) error {
	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", m.address)
	if err != nil {
		return fmt.Errorf("listen on operational services endpoint %s: %w", m.address, err)
	}

	m.listener = listener

	return nil
}

// Serve answers probes until ctx ends.
func (m *Module) Serve(ctx context.Context) error {
	return m.server.Serve(ctx, m.listener)
}

// Stop closes the listener when Serve never ran.
func (m *Module) Stop(context.Context) error {
	_ = m.listener.Close()

	return nil
}
