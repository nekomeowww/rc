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

// Package dataplane builds the Pod-side Data Plane Modules of the runtime
// container: the SPIFFE identity (dataplane-identity) and the OpenSandbox
// execd, E2B envd, and SSH listeners that serve the rc-kube Supervisor over
// mTLS. The Data Plane entry of the Pod Manifest configures them.
package dataplane

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/datad/envdserver"
	"github.com/nekomeowww/rc/internal/datad/execdserver"
	"github.com/nekomeowww/rc/internal/datad/sshserver"
	"github.com/nekomeowww/rc/internal/rckube/module"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// Module names of the Data Plane.
const (
	IdentityModuleName module.Name = "dataplane-identity"
	ExecdModuleName    module.Name = "execd"
	EnvdModuleName     module.Name = "envd"
	SSHModuleName      module.Name = "ssh"
)

// workloadAPITimeout bounds the first X.509 SVID fetch from the SPIFFE
// Workload API socket.
const workloadAPITimeout = 30 * time.Second

// NewIdentityModuleParams configures the Data Plane identity Module.
type NewIdentityModuleParams struct {
	Config *podmanifest.DataPlane
}

// IdentityModule holds the X.509 SVID source the Data Plane listeners serve
// mTLS with, and the Gateway SPIFFE ID they accept.
//
// TODO: probe the Workload API socket or the credential files (design
// section 4, ProbeSPIFFESocket and ProbeSPIFFEPodCertificate) before Start.
// Today Start waits up to 30 seconds for the socket instead, as rc-kube did
// before Modules. The manager renders the manifest since slice M5, so the
// Probe can make a missing socket fail at once; it is a separate slice.
type IdentityModule struct {
	config *podmanifest.DataPlane

	source          providerspiffe.X509Source
	allowedClientID spiffeid.ID
}

// NewIdentityModule returns the constructor of the Data Plane identity
// Module.
func NewIdentityModule() func(params NewIdentityModuleParams) (*IdentityModule, error) {
	return func(params NewIdentityModuleParams) (*IdentityModule, error) {
		if params.Config == nil {
			return nil, errors.New("data plane identity Module needs a Data Plane config")
		}

		return &IdentityModule{config: params.Config}, nil
	}
}

// Name returns IdentityModuleName.
func (m *IdentityModule) Name() module.Name { return IdentityModuleName }

// Start parses the Gateway SPIFFE ID and opens the X.509 source of the
// decided mode.
func (m *IdentityModule) Start(ctx context.Context) error {
	parsedID, err := spiffeid.FromString(strings.TrimSpace(m.config.GatewayID))
	if err != nil {
		return fmt.Errorf("parse the Data Plane gateway SPIFFE ID: %w", err)
	}

	var source providerspiffe.X509Source

	switch m.config.Mode {
	case runtimedef.SPIFFEModePodCertificate:
		source, err = providerspiffe.NewFileX509Source(ctx, m.config.CredentialDir)
	case runtimedef.SPIFFEModeCSI:
		sourceCtx, cancel := context.WithTimeout(ctx, workloadAPITimeout)
		source, err = providerspiffe.NewX509Source(sourceCtx, m.config.SPIFFESocket)

		cancel()
	default:
		return fmt.Errorf("unsupported Data Plane SPIFFE mode %q", m.config.Mode)
	}

	if err != nil {
		return err
	}

	m.source = source
	m.allowedClientID = parsedID

	return nil
}

// Stop closes the X.509 source.
func (m *IdentityModule) Stop(context.Context) error {
	err := m.source.Close()
	if err != nil {
		return fmt.Errorf("close data plane SPIFFE source: %w", err)
	}

	return nil
}

// NewListenerModuleParams configures one Data Plane listener Module.
type NewListenerModuleParams struct {
	// Address is the TCP listen address, for example ":44772".
	Address string
	// Identity serves mTLS; nil with Insecure.
	Identity *IdentityModule
	// Insecure serves without mTLS. See podmanifest.Development.
	Insecure   bool
	Supervisor *rcsupervisor.Supervisor
	Layout     podlayout.Runtime
}

// ListenerModule serves one Data Plane protocol on a TCP listener.
type ListenerModule struct {
	name     module.Name
	address  string
	identity *IdentityModule
	insecure bool
	// serve serves the protocol on a bound listener with the identity.
	serve func(ctx context.Context, listener net.Listener, identity sandboxIdentity) error

	listener net.Listener
}

// sandboxIdentity is the mTLS part of the server configs.
type sandboxIdentity struct {
	source          providerspiffe.X509Source
	allowedClientID spiffeid.ID
	insecure        bool
}

// NewExecdModule returns the constructor of the OpenSandbox execd listener.
func NewExecdModule() func(params NewListenerModuleParams) (*ListenerModule, error) {
	return func(params NewListenerModuleParams) (*ListenerModule, error) {
		server := execdserver.NewServer(params.Supervisor, params.Layout.Home, params.Layout.Workspace, "")

		return newListenerModule(ExecdModuleName, params, func(ctx context.Context, listener net.Listener, identity sandboxIdentity) error {
			return server.ServeListener(ctx, listener, execdserver.Config{
				ListenAddr:            params.Address,
				SPIFFESource:          identity.source,
				AllowedClientSPIFFEID: identity.allowedClientID,
				Insecure:              identity.insecure,
				HomeDir:               params.Layout.Home,
				WorkspaceDir:          params.Layout.Workspace,
			})
		})
	}
}

// NewEnvdModule returns the constructor of the E2B envd listener.
func NewEnvdModule() func(params NewListenerModuleParams) (*ListenerModule, error) {
	return func(params NewListenerModuleParams) (*ListenerModule, error) {
		server := envdserver.NewServer(params.Supervisor, params.Layout.Home, "")

		return newListenerModule(EnvdModuleName, params, func(ctx context.Context, listener net.Listener, identity sandboxIdentity) error {
			return server.ServeListener(ctx, listener, envdserver.Config{
				ListenAddr:            params.Address,
				SPIFFESource:          identity.source,
				AllowedClientSPIFFEID: identity.allowedClientID,
				Insecure:              identity.insecure,
				HomeDir:               params.Layout.Home,
			})
		})
	}
}

// NewSSHModule returns the constructor of the mTLS SSH listener.
func NewSSHModule() func(params NewListenerModuleParams) (*ListenerModule, error) {
	return func(params NewListenerModuleParams) (*ListenerModule, error) {
		server := sshserver.NewServer(params.Supervisor, params.Layout.Home, params.Layout.Workspace)

		return newListenerModule(SSHModuleName, params, func(ctx context.Context, listener net.Listener, identity sandboxIdentity) error {
			return server.ServeListener(ctx, listener, sshserver.Config{
				ListenAddr:            params.Address,
				SPIFFESource:          identity.source,
				AllowedClientSPIFFEID: identity.allowedClientID,
				Insecure:              identity.insecure,
				HomeDir:               params.Layout.Home,
				WorkspaceDir:          params.Layout.Workspace,
			})
		})
	}
}

func newListenerModule(
	name module.Name,
	params NewListenerModuleParams,
	serve func(ctx context.Context, listener net.Listener, identity sandboxIdentity) error,
) (*ListenerModule, error) {
	switch {
	case params.Supervisor == nil:
		return nil, fmt.Errorf("data plane Module %s needs a Supervisor", name)
	case params.Address == "":
		return nil, fmt.Errorf("data plane Module %s needs a listen address", name)
	case !params.Insecure && params.Identity == nil:
		return nil, fmt.Errorf("data plane Module %s needs the %s Module unless the Data Plane is insecure", name, IdentityModuleName)
	}

	return &ListenerModule{
		name:     name,
		address:  params.Address,
		identity: params.Identity,
		insecure: params.Insecure,
		serve:    serve,
	}, nil
}

// Name returns the Module name: execd, envd, or ssh.
func (m *ListenerModule) Name() module.Name { return m.name }

// Start binds the TCP listener.
func (m *ListenerModule) Start(ctx context.Context) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", m.address)
	if err != nil {
		return fmt.Errorf("listen on %s address %s: %w", m.name, m.address, err)
	}

	m.listener = listener

	return nil
}

// Serve serves the protocol until ctx ends.
func (m *ListenerModule) Serve(ctx context.Context) error {
	identity := sandboxIdentity{insecure: m.insecure}
	if m.identity != nil {
		identity.source = m.identity.source
		identity.allowedClientID = m.identity.allowedClientID
	}

	return m.serve(ctx, m.listener, identity)
}

// Stop closes the listener when Serve never ran.
func (m *ListenerModule) Stop(context.Context) error {
	_ = m.listener.Close()

	return nil
}
