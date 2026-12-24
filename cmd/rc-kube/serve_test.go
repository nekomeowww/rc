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
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const testGatewaySPIFFEID = "spiffe://example.com/ns/rc-system/sa/rc-gateway"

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
			want: []string{"supervisor"},
		},
		{
			name: "runs the health listener of the default Workspace Pod",
			args: []string{"--socket", "/run/rc/rc-kube.sock", "--state-dir", "/home/agent/.rc/processes", "--health-listen", ":18080", "--transcript-scope", "workspace/0"},
			want: []string{"supervisor", "opsserver"},
		},
		{
			name: "runs activation, edit session, and initialize actions before the Supervisor",
			args: []string{"--activation-file", "/run/rc/activation.json", "--edit-session", "--initialize-actions", "W10"},
			want: []string{"shell-activation", "edit-session", "initialize-actions", "supervisor"},
		},
		{
			name: "runs the SPIFFE identity and every listener of a CSI Data Plane",
			args: []string{"--health-listen", ":18080", "--execd-listen", ":44772", "--data-plane-listen", ":49983", "--ssh-listen", ":2222", "--spiffe-socket", "unix:///spiffe-workload-api/spire-agent.sock", "--gateway-spiffe-id", testGatewaySPIFFEID},
			want: []string{"dataplane-identity", "supervisor", "execd", "envd", "ssh", "opsserver"},
		},
		{
			name: "runs only the listeners that have an address",
			args: []string{"--data-plane-listen", ":49983", "--spiffe-credential-dir", "/spiffe-workload-api", "--gateway-spiffe-id", testGatewaySPIFFEID},
			want: []string{"dataplane-identity", "supervisor", "envd"},
		},
		{
			name: "runs the listeners without identity when the Data Plane is insecure",
			args: []string{"--execd-listen", ":44772", "--data-plane-insecure"},
			want: []string{"supervisor", "execd"},
		},
		{
			name: "ignores identity flags without a listener",
			args: []string{"--gateway-spiffe-id", testGatewaySPIFFEID, "--data-plane-insecure"},
			want: []string{"supervisor"},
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

		opts, flags := parseServeFlags(t, "--execd-listen", ":44772", "--spiffe-credential-dir", " /spiffe-workload-api ", "--gateway-spiffe-id", testGatewaySPIFFEID)

		manifest, err := opts.resolveManifest(flags)
		require.NoError(t, err)
		assert.Equal(t, &podmanifest.Manifest{
			APIVersion: podmanifest.APIVersion,
			DataPlane: &podmanifest.DataPlane{
				Mode:            runtimedef.SPIFFEModePodCertificate,
				ExecdListen:     ":44772",
				CredentialDir:   "/spiffe-workload-api",
				GatewaySPIFFEID: testGatewaySPIFFEID,
			},
		}, manifest)
	})

	t.Run("runs the same Modules from a manifest as from the flags it replaces", func(t *testing.T) {
		t.Parallel()

		encoded, err := podmanifest.Encode(&podmanifest.Manifest{
			APIVersion: podmanifest.APIVersion,
			DataPlane: &podmanifest.DataPlane{
				Mode:            runtimedef.SPIFFEModeCSI,
				ExecdListen:     ":44772",
				SSHListen:       ":2222",
				SPIFFESocket:    "unix:///spiffe-workload-api/spire-agent.sock",
				GatewaySPIFFEID: testGatewaySPIFFEID,
			},
		})
		require.NoError(t, err)

		fromManifest := enabledModules(t, "--health-listen", ":18080", "--manifest", encoded)
		fromFlags := enabledModules(t, "--health-listen", ":18080", "--execd-listen", ":44772", "--ssh-listen", ":2222", "--gateway-spiffe-id", testGatewaySPIFFEID)
		assert.Equal(t, fromFlags, fromManifest)
	})

	t.Run("rejects Data Plane flags next to a manifest", func(t *testing.T) {
		t.Parallel()

		encoded, err := podmanifest.Encode(&podmanifest.Manifest{APIVersion: podmanifest.APIVersion})
		require.NoError(t, err)

		for _, flag := range [][]string{
			{"--execd-listen", ":44772"},
			{"--data-plane-insecure"},
			{"--spiffe-socket", "unix:///tmp/agent.sock"},
			{"--gateway-spiffe-id", testGatewaySPIFFEID},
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

		assert.Equal(t, []string{"supervisor", "opsserver"}, enabledModules(t, "--manifest", encoded, "--health-listen", ":18080"))
	})

	t.Run("rejects an invalid manifest", func(t *testing.T) {
		t.Parallel()

		opts, flags := parseServeFlags(t, "--manifest", "not-base64!")

		_, err := opts.resolveManifest(flags)
		require.ErrorContains(t, err, "decode Pod Manifest")
	})
}
