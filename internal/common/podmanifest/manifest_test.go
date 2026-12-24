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

package podmanifest

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	dataPlaneModeField   = "m.dataPlane.mode"
	dataPlaneSocketField = "m.dataPlane.spiffeSocket"
)

const testGatewayID = "spiffe://example.com/ns/rc-system/sa/rc-gateway"

func csiManifest() *Manifest {
	return &Manifest{
		APIVersion:  APIVersion,
		Fingerprint: "3f2a9c",
		DataPlane: &DataPlane{
			Mode:         runtimedef.SPIFFEModeCSI,
			ExecdListen:  ":44772",
			EnvdListen:   ":49983",
			SPIFFESocket: "unix:///spiffe-workload-api/spire-agent.sock",
			GatewayID:    testGatewayID,
		},
	}
}

func TestEncode(t *testing.T) {
	t.Parallel()

	t.Run("round-trips a manifest", func(t *testing.T) {
		t.Parallel()

		for name, manifest := range map[string]*Manifest{
			"csi":   csiManifest(),
			"empty": {APIVersion: APIVersion},
			"pod certificate": {
				APIVersion: APIVersion,
				DataPlane: &DataPlane{
					Mode:          runtimedef.SPIFFEModePodCertificate,
					SSHListen:     ":2222",
					CredentialDir: "/run/rc/spiffe",
					GatewayID:     testGatewayID,
				},
			},
			"insecure": {
				APIVersion:  APIVersion,
				DataPlane:   &DataPlane{ExecdListen: ":44772"},
				Development: &Development{InsecureDataPlane: true},
			},
		} {
			encoded, err := Encode(manifest)
			require.NoError(t, err, name)

			decoded, err := Decode(encoded)
			require.NoError(t, err, name)
			assert.Equal(t, manifest, decoded, name)
		}
	})

	t.Run("rejects an invalid manifest", func(t *testing.T) {
		t.Parallel()

		manifest := csiManifest()
		manifest.DataPlane.GatewayID = ""

		_, err := Encode(manifest)
		require.ErrorContains(t, err, "manifest.dataPlane.gatewayID")
	})

	t.Run("rejects another apiVersion", func(t *testing.T) {
		t.Parallel()

		_, err := Encode(&Manifest{APIVersion: "podmanifest.rc/v2"})
		require.ErrorContains(t, err, "apiVersion")
	})
}

func TestDecode(t *testing.T) {
	t.Parallel()

	encode := func(json string) string { return base64.RawURLEncoding.EncodeToString([]byte(json)) }

	for _, tc := range []struct {
		name string
		arg  string
		want string
	}{
		{name: "rejects plain JSON", arg: `{"apiVersion":"podmanifest.rc/v1alpha1"}`, want: "decode Pod Manifest"},
		{name: "rejects another apiVersion", arg: encode(`{"apiVersion":"podmanifest.rc/v0"}`), want: `apiVersion "podmanifest.rc/v0"`},
		{name: "rejects a Module this rc-kube does not know", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1","docker":{"mode":"Unprivileged"}}`), want: `unknown field "docker"`},
		{name: "rejects trailing data", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1"} {}`), want: "trailing data"},
		{name: "validates after decoding", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1","dataPlane":{"mode":"CSI"}}`), want: "manifest.dataPlane: Required value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := Decode(tc.arg)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestManifestValidate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mutate func(m *Manifest)
		want   []string
	}{
		{
			name:   "accepts a CSI Data Plane",
			mutate: func(*Manifest) {},
		},
		{
			name:   "needs a listener",
			mutate: func(m *Manifest) { m.DataPlane.ExecdListen, m.DataPlane.EnvdListen = "", "" },
			want:   []string{"m.dataPlane"},
		},
		{
			name:   "needs a mode",
			mutate: func(m *Manifest) { m.DataPlane.Mode = "" },
			want:   []string{dataPlaneModeField},
		},
		{
			name:   "rejects an unknown mode",
			mutate: func(m *Manifest) { m.DataPlane.Mode = "Vault" },
			want:   []string{dataPlaneModeField},
		},
		{
			name: "needs the credential directory of mode PodCertificate",
			mutate: func(m *Manifest) {
				m.DataPlane.Mode = runtimedef.SPIFFEModePodCertificate
			},
			want: []string{"m.dataPlane.credentialDir", dataPlaneSocketField},
		},
		{
			name:   "needs the socket of mode CSI",
			mutate: func(m *Manifest) { m.DataPlane.SPIFFESocket, m.DataPlane.CredentialDir = "", "/run/rc/spiffe" },
			want:   []string{dataPlaneSocketField, "m.dataPlane.credentialDir"},
		},
		{
			name:   "rejects an invalid gateway SPIFFE ID",
			mutate: func(m *Manifest) { m.DataPlane.GatewayID = "rc-gateway" },
			want:   []string{"m.dataPlane.gatewayID"},
		},
		{
			name:   "rejects identity settings on an insecure Data Plane",
			mutate: func(m *Manifest) { m.Development = &Development{InsecureDataPlane: true} },
			want:   []string{dataPlaneModeField, dataPlaneSocketField, "m.dataPlane.gatewayID"},
		},
		{
			name: "rejects an insecure switch without a Data Plane",
			mutate: func(m *Manifest) {
				m.DataPlane = nil
				m.Development = &Development{InsecureDataPlane: true}
			},
			want: []string{"m.development.insecureDataPlane"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			manifest := csiManifest()
			tc.mutate(manifest)

			errs := manifest.Validate(field.NewPath("m"))

			fields := make([]string, 0, len(errs))
			for _, err := range errs {
				fields = append(fields, err.Field)
			}

			assert.Equal(t, tc.want, nilIfEmpty(fields))
		})
	}
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}

	return s
}
