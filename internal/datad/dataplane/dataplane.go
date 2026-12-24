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

// Package dataplane wires the Pod-side Data Plane servers (OpenSandbox
// execd, E2B envd, and SSH) to the rc-kube Supervisor: their flags, their
// SPIFFE mTLS source, and their registration with rc-kube serve.
package dataplane

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/pflag"
	"github.com/spiffe/go-spiffe/v2/spiffeid"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/datad/envdserver"
	"github.com/nekomeowww/rc/internal/datad/execdserver"
	"github.com/nekomeowww/rc/internal/datad/sshserver"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// Options configures the in-Pod mTLS Data Plane listeners
// (OpenSandbox execd, E2B envd, and SSH) and SPIFFE Workload API or
// SPIFFE Filesystem Delivery auth.
type Options struct {
	execdListen         string
	dataPlaneListen     string
	sshListen           string
	spiffeSocket        string
	spiffeCredentialDir string
	gatewaySPIFFEID     string
	insecure            bool
}

// AddFlags binds the Data Plane flags of rc-kube serve to o.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.execdListen, "execd-listen", "",
		"Optional TCP address for the OpenSandbox execd Data Plane (for example :44772)")
	fs.StringVar(&o.dataPlaneListen, "data-plane-listen", "",
		"Optional TCP address for the E2B envd-compatible Data Plane (for example :49983)")
	fs.StringVar(&o.sshListen, "ssh-listen", "",
		"Optional TCP address for the mTLS SSH Data Plane (for example :2222)")
	fs.StringVar(&o.spiffeSocket, "spiffe-socket", providerspiffe.DefaultSocketAddr,
		"SPIFFE Workload API socket URI for Data Plane mTLS")
	fs.StringVar(&o.spiffeCredentialDir, "spiffe-credential-dir", "",
		"Directory containing SPIFFE Filesystem Delivery credentials (credential-bundle.private-key.x509.pem and *.spiffe-trust-bundle.x509.pem); overrides --spiffe-socket when set")
	fs.StringVar(&o.gatewaySPIFFEID, "gateway-spiffe-id", "",
		"Expected SPIFFE ID of the Data Plane Gateway allowed to connect over mTLS")
	fs.BoolVar(&o.insecure, "data-plane-insecure", false,
		"Serve the Workspace Data Plane without mTLS (for local testing or exec bridges only)")
}

// Register adds one server per configured listener through addServer and
// returns the cleanup that closes the SPIFFE source. It does nothing when no
// listener is configured.
func (o *Options) Register(
	ctx context.Context,
	supervisor *rcsupervisor.Supervisor,
	native podlayout.Runtime,
	addServer func(func(context.Context) error),
) (func(), error) {
	if !o.enabled() {
		return func() {}, nil
	}

	var (
		spiffeSource    providerspiffe.X509Source
		allowedClientID spiffeid.ID
		cleanup         = func() {}
	)

	if !o.insecure {
		parsedID, parseErr := spiffeid.FromString(strings.TrimSpace(o.gatewaySPIFFEID))
		if parseErr != nil {
			return nil, fmt.Errorf("parse --gateway-spiffe-id: %w", parseErr)
		}

		var (
			src    providerspiffe.X509Source
			srcErr error
		)

		if credDir := strings.TrimSpace(o.spiffeCredentialDir); credDir != "" {
			src, srcErr = providerspiffe.NewFileX509Source(ctx, credDir)
		} else {
			srcCtx, srcCancel := context.WithTimeout(ctx, 30*time.Second)
			src, srcErr = providerspiffe.NewX509Source(srcCtx, o.spiffeSocket)

			srcCancel()
		}

		if srcErr != nil {
			return nil, srcErr
		}

		spiffeSource = src
		allowedClientID = parsedID
		cleanup = func() { _ = src.Close() }
	}

	if o.execdListen != "" {
		execdServer := execdserver.NewServer(supervisor, native.Home, native.Workspace, "")
		execdCfg := execdserver.Config{
			ListenAddr:            o.execdListen,
			SPIFFESource:          spiffeSource,
			AllowedClientSPIFFEID: allowedClientID,
			Insecure:              o.insecure,
			HomeDir:               native.Home,
			WorkspaceDir:          native.Workspace,
		}

		addServer(func(srvCtx context.Context) error {
			return execdServer.Serve(srvCtx, execdCfg)
		})
	}

	if o.dataPlaneListen != "" {
		dpServer := envdserver.NewServer(supervisor, native.Home, "")
		dpCfg := envdserver.Config{
			ListenAddr:            o.dataPlaneListen,
			SPIFFESource:          spiffeSource,
			AllowedClientSPIFFEID: allowedClientID,
			Insecure:              o.insecure,
			HomeDir:               native.Home,
		}

		addServer(func(srvCtx context.Context) error {
			return dpServer.Serve(srvCtx, dpCfg)
		})
	}

	if o.sshListen != "" {
		sshServer := sshserver.NewServer(supervisor, native.Home, native.Workspace)
		sshCfg := sshserver.Config{
			ListenAddr:            o.sshListen,
			SPIFFESource:          spiffeSource,
			AllowedClientSPIFFEID: allowedClientID,
			Insecure:              o.insecure,
			HomeDir:               native.Home,
			WorkspaceDir:          native.Workspace,
		}

		addServer(func(srvCtx context.Context) error {
			return sshServer.Serve(srvCtx, sshCfg)
		})
	}

	return cleanup, nil
}

func (o *Options) enabled() bool {
	return o.execdListen != "" || o.dataPlaneListen != "" || o.sshListen != ""
}
