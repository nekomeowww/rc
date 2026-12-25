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

package main

import (
	"io"
	"testing"

	"github.com/samber/lo"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podmanifest"
	"github.com/nekomeowww/rc/internal/datad/dataplane"
	lifecycleactions "github.com/nekomeowww/rc/internal/rckube/actions"
	"github.com/nekomeowww/rc/internal/rckube/editsession"
	"github.com/nekomeowww/rc/internal/rckube/opsserver"
	rcshell "github.com/nekomeowww/rc/internal/rckube/shell"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// healthListenArg is the runtime container flag of the health listener.
const healthListenArg = "--health-listen"

// Module names and flags the cases below repeat.
var (
	shellActivationName   = string(rcshell.ModuleName)
	editSessionName       = string(editsession.ModuleName)
	initializeActionsName = string(lifecycleactions.ModuleName)
	identityName          = string(dataplane.IdentityModuleName)
	supervisorName        = string(rcsupervisor.ModuleName)
	execdName             = string(dataplane.ExecdModuleName)
	envdName              = string(dataplane.EnvdModuleName)
	sshName               = string(dataplane.SSHModuleName)
	opsserverName         = string(opsserver.ModuleName)
)

const (
	execdAddress  = ":44772"
	healthAddress = ":18080"
)

const testGatewayID = "spiffe://example.com/ns/rc-system/sa/rc-gateway"

// encodeManifest returns the --manifest argument of m.
func encodeManifest(t *testing.T, m *podmanifest.Manifest) string {
	t.Helper()

	m.APIVersion = podmanifest.APIVersion
	encoded, err := podmanifest.Encode(m)
	require.NoError(t, err)

	return encoded
}

// enabledModules returns the Modules rc-kube run --container=rc-kube would
// run for manifest and the core flags in args, in start order. It starts
// nothing.
func enabledModules(t *testing.T, manifest *podmanifest.Manifest, args ...string) []string {
	t.Helper()

	var opts runOptions

	flags := pflag.NewFlagSet("run", pflag.ContinueOnError)
	opts.runtime.addFlags(flags)
	require.NoError(t, flags.Parse(args))

	manifest.APIVersion = podmanifest.APIVersion

	runner, err := newRuntimeRunner(opts, manifest, runtimeDependencies{stdout: io.Discard, stderr: io.Discard})
	require.NoError(t, err)

	enabled := lo.Filter(runner.Report().Modules, func(s podmanifest.ModuleStatus, _ int) bool {
		return s.State != podmanifest.ModuleDisabled
	})

	return lo.Map(enabled, func(s podmanifest.ModuleStatus, _ int) string { return s.Name })
}

func TestRuntimeRunner(t *testing.T) {
	t.Parallel()

	// Each case lists the core flags and the manifest a Pod rendered today
	// passes, and the parts rc-kube ran for them before Modules, in the
	// order it ran them.
	for _, tc := range []struct {
		name     string
		args     []string
		manifest podmanifest.Manifest
		want     []string
	}{
		{
			name: "runs only the Supervisor without flags",
			want: []string{supervisorName},
		},
		{
			name: "runs the health listener of the default Workspace Pod",
			args: []string{"--state-dir", "/home/agent/.rc/processes", healthListenArg, healthAddress, "--transcript-scope", "workspace/0"},
			want: []string{supervisorName, opsserverName},
		},
		{
			name: "runs activation, edit session, and initialize actions before the Supervisor",
			args: []string{"--activation-file", "/run/rc/activation.json", "--edit-session", "--initialize-actions", "W10"},
			want: []string{shellActivationName, editSessionName, initializeActionsName, supervisorName},
		},
		{
			name: "runs the SPIFFE identity and every listener of a CSI Data Plane",
			args: []string{healthListenArg, healthAddress},
			manifest: podmanifest.Manifest{DataPlane: &podmanifest.DataPlane{
				Mode:         runtimedef.SPIFFEModeCSI,
				ExecdListen:  execdAddress,
				EnvdListen:   ":49983",
				SSHListen:    ":2222",
				SPIFFESocket: "unix:///spiffe-workload-api/spire-agent.sock",
				GatewayID:    testGatewayID,
			}},
			want: []string{identityName, supervisorName, execdName, envdName, sshName, opsserverName},
		},
		{
			name: "runs only the listeners that have an address",
			manifest: podmanifest.Manifest{DataPlane: &podmanifest.DataPlane{
				Mode:          runtimedef.SPIFFEModePodCertificate,
				EnvdListen:    ":49983",
				CredentialDir: "/spiffe-workload-api",
				GatewayID:     testGatewayID,
			}},
			want: []string{identityName, supervisorName, envdName},
		},
		{
			name: "runs the listeners without identity when the Data Plane is insecure",
			manifest: podmanifest.Manifest{
				DataPlane:   &podmanifest.DataPlane{ExecdListen: execdAddress},
				Development: &podmanifest.Development{InsecureDataPlane: true},
			},
			want: []string{supervisorName, execdName},
		},
		{
			name: "runs no Docker or GPU Module in the runtime container",
			manifest: podmanifest.Manifest{
				Docker: &podmanifest.Docker{
					Mode:   runtimedef.DockerModePrivileged,
					Socket: "/run/rc/docker/docker.sock",
				},
				GPU: &podmanifest.GPU{
					Mode:      runtimedef.GPUModeHostDevice,
					DockerCDI: true,
				},
			},
			want: []string{supervisorName},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, enabledModules(t, &tc.manifest, tc.args...))
		})
	}
}

func TestRunRuntimeContainer(t *testing.T) {
	t.Parallel()

	encoded := encodeManifest(t, new(podmanifest.Manifest))

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "takes no arguments after --",
			args: []string{"--container=rc-kube", "--manifest=" + encoded, "--", "sh"},
			want: "takes no arguments after --",
		},
		{
			name: "rejects the runtime flags for the Docker sidecar",
			args: []string{"--container=" + podmanifest.DockerContainerName, "--manifest=" + encoded, healthListenArg, healthAddress, "--", testDaemon},
			want: "--health-listen configures the runtime container; only --container=rc-kube takes it",
		},
		{
			name: "rejects the removed Data Plane flags",
			args: []string{"--container=rc-kube", "--manifest=" + encoded, "--execd-listen", execdAddress},
			want: "unknown flag: --execd-listen",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cmd := newRunCommand()
			cmd.SetArgs(tc.args)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)

			require.ErrorContains(t, cmd.ExecuteContext(t.Context()), tc.want)
		})
	}
}
