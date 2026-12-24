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
	execdListenFlag = "--execd-listen"
	insecureFlag    = "--data-plane-insecure"
	gatewayIDFlag   = "--gateway-spiffe-id"
	execdAddress    = ":44772"
	healthAddress   = ":18080"
)

const testGatewayID = "spiffe://example.com/ns/rc-system/sa/rc-gateway"

// parseServeFlags parses args the way rc-kube serve does.
func parseServeFlags(t *testing.T, args ...string) (serveOptions, *pflag.FlagSet) {
	t.Helper()

	var opts serveOptions

	flags := pflag.NewFlagSet("serve", pflag.ContinueOnError)
	opts.addFlags(flags)
	require.NoError(t, flags.Parse(args))

	return opts, flags
}

// enabledModules returns the Modules rc-kube serve would run for args, in
// start order. It starts nothing.
func enabledModules(t *testing.T, args ...string) []string {
	t.Helper()

	opts, flags := parseServeFlags(t, args...)

	manifest, err := opts.resolveManifest(flags)
	require.NoError(t, err)

	runner, err := newServeRunner(opts, manifest, serveDependencies{stdout: io.Discard, stderr: io.Discard})
	require.NoError(t, err)

	enabled := lo.Filter(runner.Report().Modules, func(s podmanifest.ModuleStatus, _ int) bool {
		return s.State != podmanifest.ModuleDisabled
	})

	return lo.Map(enabled, func(s podmanifest.ModuleStatus, _ int) string { return s.Name })
}

func TestServeModules(t *testing.T) {
	t.Parallel()

	// Each case lists the flags a Pod rendered today passes and the parts
	// rc-kube serve ran for them before Modules, in the order it ran them.
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "runs only the Supervisor without flags",
			want: []string{supervisorName},
		},
		{
			name: "runs the health listener of the default Workspace Pod",
			args: []string{"--socket", "/run/rc/rc-kube.sock", "--state-dir", "/home/agent/.rc/processes", "--health-listen", healthAddress, "--transcript-scope", "workspace/0"},
			want: []string{supervisorName, opsserverName},
		},
		{
			name: "runs activation, edit session, and initialize actions before the Supervisor",
			args: []string{"--activation-file", "/run/rc/activation.json", "--edit-session", "--initialize-actions", "W10"},
			want: []string{shellActivationName, editSessionName, initializeActionsName, supervisorName},
		},
		{
			name: "runs the SPIFFE identity and every listener of a CSI Data Plane",
			args: []string{"--health-listen", healthAddress, execdListenFlag, execdAddress, "--data-plane-listen", ":49983", "--ssh-listen", ":2222", "--spiffe-socket", "unix:///spiffe-workload-api/spire-agent.sock", gatewayIDFlag, testGatewayID},
			want: []string{identityName, supervisorName, execdName, envdName, sshName, opsserverName},
		},
		{
			name: "runs only the listeners that have an address",
			args: []string{"--data-plane-listen", ":49983", "--spiffe-credential-dir", "/spiffe-workload-api", gatewayIDFlag, testGatewayID},
			want: []string{identityName, supervisorName, envdName},
		},
		{
			name: "runs the listeners without identity when the Data Plane is insecure",
			args: []string{execdListenFlag, execdAddress, insecureFlag},
			want: []string{supervisorName, execdName},
		},
		{
			name: "ignores identity flags without a listener",
			args: []string{gatewayIDFlag, testGatewayID, insecureFlag},
			want: []string{supervisorName},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, enabledModules(t, tc.args...))
		})
	}
}

func TestServeResolveManifest(t *testing.T) {
	t.Parallel()

	t.Run("builds the manifest the legacy flags describe", func(t *testing.T) {
		t.Parallel()

		opts, flags := parseServeFlags(t, execdListenFlag, execdAddress, "--spiffe-credential-dir", " /spiffe-workload-api ", gatewayIDFlag, testGatewayID)

		manifest, err := opts.resolveManifest(flags)
		require.NoError(t, err)
		assert.Equal(t, &podmanifest.Manifest{
			APIVersion: podmanifest.APIVersion,
			DataPlane: &podmanifest.DataPlane{
				Mode:          runtimedef.SPIFFEModePodCertificate,
				ExecdListen:   execdAddress,
				CredentialDir: "/spiffe-workload-api",
				GatewayID:     testGatewayID,
			},
		}, manifest)
	})

	t.Run("runs the same Modules from a manifest as from the flags it replaces", func(t *testing.T) {
		t.Parallel()

		encoded, err := podmanifest.Encode(&podmanifest.Manifest{
			APIVersion: podmanifest.APIVersion,
			DataPlane: &podmanifest.DataPlane{
				Mode:         runtimedef.SPIFFEModeCSI,
				ExecdListen:  execdAddress,
				SSHListen:    ":2222",
				SPIFFESocket: "unix:///spiffe-workload-api/spire-agent.sock",
				GatewayID:    testGatewayID,
			},
		})
		require.NoError(t, err)

		fromManifest := enabledModules(t, "--health-listen", healthAddress, "--manifest", encoded)
		fromFlags := enabledModules(t, "--health-listen", healthAddress, execdListenFlag, execdAddress, "--ssh-listen", ":2222", gatewayIDFlag, testGatewayID)
		assert.Equal(t, fromFlags, fromManifest)
	})

	t.Run("rejects Data Plane flags next to a manifest", func(t *testing.T) {
		t.Parallel()

		encoded, err := podmanifest.Encode(&podmanifest.Manifest{APIVersion: podmanifest.APIVersion})
		require.NoError(t, err)

		for _, flag := range [][]string{
			{execdListenFlag, execdAddress},
			{insecureFlag},
			{"--spiffe-socket", "unix:///tmp/agent.sock"},
			{gatewayIDFlag, testGatewayID},
		} {
			opts, flags := parseServeFlags(t, append([]string{"--manifest", encoded}, flag...)...)

			_, err := opts.resolveManifest(flags)
			require.ErrorContains(t, err, "--manifest owns the Data Plane settings; remove "+flag[0])
		}
	})

	t.Run("keeps core flags next to a manifest", func(t *testing.T) {
		t.Parallel()

		encoded, err := podmanifest.Encode(&podmanifest.Manifest{APIVersion: podmanifest.APIVersion})
		require.NoError(t, err)

		assert.Equal(t, []string{supervisorName, opsserverName}, enabledModules(t, "--manifest", encoded, "--health-listen", healthAddress))
	})

	t.Run("rejects an invalid manifest", func(t *testing.T) {
		t.Parallel()

		opts, flags := parseServeFlags(t, "--manifest", "not-base64!")

		_, err := opts.resolveManifest(flags)
		require.ErrorContains(t, err, "decode Pod Manifest")
	})
}
