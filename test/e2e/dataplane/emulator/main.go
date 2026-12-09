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

// Command emulator starts a self-contained local Workspace Data Plane stack
// (rckube.Supervisor + mTLS execd/http+ws + mTLS envd/connectrpc + Data Plane
// Gateway) for SDK conformance and E2E testing without a Kubernetes cluster.
package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"

	"github.com/nekomeowww/rc/internal/datad/gateway"
	envdconnectrpc "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/envd/connectrpc"
	execdhttp "github.com/nekomeowww/rc/internal/datad/sandbox/protocol/execd/http"
	"github.com/nekomeowww/rc/internal/runtime/rckube"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

type staticResolver struct {
	target gateway.Target
}

func (r staticResolver) Resolve(_ context.Context, namespace, name string) (gateway.Target, error) {
	if namespace == r.target.Namespace && name == r.target.Name {
		return r.target, nil
	}

	return gateway.Target{}, gateway.ErrNotFound
}

//nolint:tagliatelle // emulator readiness JSON contract consumed by e2e scripts
type readyInfo struct {
	GatewayURL   string `json:"gatewayUrl"`
	ExecdURL     string `json:"execdUrl"`
	EnvdURL      string `json:"envdUrl"`
	Token        string `json:"token"`
	HomeDir      string `json:"homeDir"`
	WorkspaceDir string `json:"workspaceDir"`
}

func main() {
	err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "dataplane emulator: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tmpDir, err := os.MkdirTemp("", "rc-dataplane-e2e-*")
	if err != nil {
		return fmt.Errorf("mkdir temp: %w", err)
	}

	defer func() { _ = os.RemoveAll(tmpDir) }()

	homeDir := filepath.Join(tmpDir, "home")
	workspaceDir := filepath.Join(tmpDir, "workspace")
	stateDir := filepath.Join(tmpDir, "state")

	runDir := filepath.Join(tmpDir, "run")

	for _, dir := range []string{homeDir, workspaceDir, stateDir, runDir} {
		err := os.MkdirAll(dir, 0o755)
		if err != nil {
			return fmt.Errorf("mkdir all: %w", err)
		}
	}

	td := spiffeid.RequireTrustDomainFromString("e2e.rc.internal")

	ca, err := providerspiffe.NewEphemeralCA(td)
	if err != nil {
		return err
	}

	namespace, name := "demo", "sandbox"
	gwID := spiffeid.RequireFromString("spiffe://e2e.rc.internal/ns/rc-system/sa/data-plane-gateway")

	wsID, err := providerspiffe.WorkspaceID(td, namespace, name)
	if err != nil {
		return err
	}

	gwSrc, err := ca.IssueX509Source(gwID)
	if err != nil {
		return err
	}

	wsSrc, err := ca.IssueX509Source(wsID)
	if err != nil {
		return err
	}

	rawToken := make([]byte, 32)

	_, err = rand.Read(rawToken)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	token := base64.RawURLEncoding.EncodeToString(rawToken)

	supervisor := rckube.NewSupervisor(stateDir, 2*time.Second, rckube.WithRoots(homeDir, workspaceDir, runDir))
	defer supervisor.Shutdown()

	var listenConfig net.ListenConfig

	execdLn, err := listenConfig.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	envdLn, err := listenConfig.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	gwLn, err := listenConfig.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}

	execdSrv := execdhttp.NewServer(supervisor, homeDir, workspaceDir, "")
	envdSrv := envdconnectrpc.NewServer(supervisor, homeDir, "")

	go func() {
		_ = execdSrv.ServeListener(ctx, execdLn, execdhttp.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
			WorkspaceDir:          workspaceDir,
		})
	}()
	go func() {
		_ = envdSrv.ServeListener(ctx, envdLn, envdconnectrpc.Config{
			SPIFFESource:          wsSrc,
			AllowedClientSPIFFEID: gwID,
			HomeDir:               homeDir,
		})
	}()

	gw := gateway.NewServer(
		staticResolver{
			target: gateway.Target{
				Namespace:    namespace,
				Name:         name,
				Ready:        true,
				State:        "Running",
				ExecdAddress: execdLn.Addr().String(),
				Address:      envdLn.Addr().String(),
				SPIFFEID:     wsID,
				AccessToken:  token,
			},
		},
		gwSrc,
	)

	gwServer := &http.Server{
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
	}

	go func() {
		_ = gwServer.Serve(gwLn)
	}()

	gwBase := "http://" + gwLn.Addr().String()

	info := readyInfo{
		GatewayURL:   gwBase,
		ExecdURL:     fmt.Sprintf("%s/namespaces/%s/workspaces/%s/execd", gwBase, namespace, name),
		EnvdURL:      fmt.Sprintf("%s/namespaces/%s/workspaces/%s/envd", gwBase, namespace, name),
		Token:        token,
		HomeDir:      homeDir,
		WorkspaceDir: workspaceDir,
	}

	err = json.NewEncoder(os.Stdout).Encode(info)
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_ = gwServer.Shutdown(shutdownCtx)

	return nil
}
