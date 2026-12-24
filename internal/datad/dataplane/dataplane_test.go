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

package dataplane

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
)

func parseOptions(t *testing.T, args ...string) (*Options, *pflag.FlagSet) {
	t.Helper()

	opts := new(Options)
	flags := pflag.NewFlagSet("serve", pflag.ContinueOnError)
	opts.AddFlags(flags)
	require.NoError(t, flags.Parse(args))

	return opts, flags
}

func TestOptions(t *testing.T) {
	t.Parallel()

	t.Run("leaves the Data Plane out without a listener", func(t *testing.T) {
		t.Parallel()

		opts, _ := parseOptions(t, "--gateway-spiffe-id", "spiffe://example.com/gateway")
		manifest := new(podmanifest.Manifest)
		opts.AddToManifest(manifest)

		assert.Nil(t, manifest.DataPlane)
		assert.Nil(t, manifest.Development)
	})

	t.Run("keeps the default Workload API socket in mode CSI", func(t *testing.T) {
		t.Parallel()

		opts, _ := parseOptions(t, "--execd-listen", ":44772", "--gateway-spiffe-id", "spiffe://example.com/gateway")
		manifest := new(podmanifest.Manifest)
		opts.AddToManifest(manifest)

		require.NotNil(t, manifest.DataPlane)
		assert.Equal(t, "CSI", string(manifest.DataPlane.Mode))
		assert.NotEmpty(t, manifest.DataPlane.SPIFFESocket)
	})

	t.Run("lists the flags the manifest owns", func(t *testing.T) {
		t.Parallel()

		_, flags := parseOptions(t, "--ssh-listen", ":2222", "--data-plane-insecure")

		assert.Equal(t, []string{"--ssh-listen", "--data-plane-insecure"}, ChangedFlags(flags))
	})
}

func TestListenerModule(t *testing.T) {
	t.Parallel()

	t.Run("needs the identity unless insecure", func(t *testing.T) {
		t.Parallel()

		_, err := NewExecdModule()(NewListenerModuleParams{
			Address:    "127.0.0.1:0",
			Supervisor: rcsupervisor.New(t.TempDir(), time.Second),
		})
		require.ErrorContains(t, err, "needs the dataplane-identity Module")
	})

	t.Run("serves an insecure execd listener", func(t *testing.T) {
		t.Parallel()

		home := t.TempDir()
		m, err := NewExecdModule()(NewListenerModuleParams{
			Address:    "127.0.0.1:0",
			Insecure:   true,
			Supervisor: rcsupervisor.New(t.TempDir(), time.Second),
			Layout:     podlayout.Runtime{Home: home, Workspace: home},
		})
		require.NoError(t, err)
		require.NoError(t, m.Start(t.Context()))

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)

		go func() { done <- m.Serve(ctx) }()

		request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+m.listener.Addr().String()+"/ping", nil)
		require.NoError(t, err)

		response, err := http.DefaultClient.Do(request)
		require.NoError(t, err)
		_ = response.Body.Close()
		assert.Equal(t, http.StatusOK, response.StatusCode)

		cancel()
		require.NoError(t, <-done)
		require.NoError(t, m.Stop(t.Context()))
	})
}

func TestIdentityModule(t *testing.T) {
	t.Parallel()

	m, err := NewIdentityModule()(NewIdentityModuleParams{Config: &podmanifest.DataPlane{Mode: "CSI", GatewaySPIFFEID: "gateway"}})
	require.NoError(t, err)
	require.ErrorContains(t, m.Start(t.Context()), "parse --gateway-spiffe-id")
}
