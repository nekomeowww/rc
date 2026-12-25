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

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	dataPlaneModeField   = "m.dataPlane.mode"
	dataPlaneSocketField = "m.dataPlane.spiffeSocket"
)

const testFingerprint = "3f2a9c"

const testExecdListen = ":44772"

// trailingDataError is what Decode reports for input after the manifest.
const trailingDataError = "trailing data"

const testGatewayID = "spiffe://example.com/ns/rc-system/sa/rc-gateway"

// daemonSocketField is the field path Docker validation reports for the
// daemon socket.
const daemonSocketField = "m.docker.daemonSocket"

// hardwareTokenField is the field path Device validation reports for the
// hardware token file.
const hardwareTokenField = "m.device.hardwareTokenFile"

func csiManifest() *Manifest {
	return &Manifest{
		APIVersion:  APIVersion,
		Fingerprint: testFingerprint,
		DataPlane: &DataPlane{
			Mode:         runtimedef.SPIFFEModeCSI,
			ExecdListen:  testExecdListen,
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
				DataPlane:   &DataPlane{ExecdListen: testExecdListen},
				Development: &Development{InsecureDataPlane: true},
			},
			"lazy Docker with a Block volume and a GPU": {
				APIVersion: APIVersion,
				Docker:     lazyDocker(),
				GPU: &GPU{
					Mode:      runtimedef.GPUModeHostDevice,
					DockerCDI: true,
				},
			},
			"extended resource GPU": {
				APIVersion:  APIVersion,
				Fingerprint: testFingerprint,
				GPU:         &GPU{Mode: runtimedef.GPUModeVFIO},
			},
			"Device with a hardware listener": {
				APIVersion:  APIVersion,
				Fingerprint: testFingerprint,
				Device:      hardwareDevice(),
			},
			"eager unprivileged Docker": {
				APIVersion: APIVersion,
				Docker: &Docker{
					Mode:   runtimedef.DockerModeUnprivileged,
					Socket: "/run/rc/docker/docker.sock",
				},
			},
		} {
			encoded, err := Encode(manifest)
			require.NoError(t, err, name)

			decoded, err := Decode(encoded)
			require.NoError(t, err, name)
			assert.Equal(t, manifest, decoded, name)
		}
	})

	// docker/images/runner-windows/Dockerfile pins this string in its CMD.
	t.Run("encodes the empty manifest of the Windows runner image", func(t *testing.T) {
		t.Parallel()

		encoded, err := Encode(&Manifest{APIVersion: APIVersion})
		require.NoError(t, err)
		assert.Equal(t, "eyJhcGlWZXJzaW9uIjoicG9kbWFuaWZlc3QucmMvdjFhbHBoYTEifQ", encoded)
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

func TestManifestEnabledFeatures(t *testing.T) {
	t.Parallel()

	t.Run("lists every Feature entry", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, (&Manifest{Device: hardwareDevice()}).EnabledFeatures(), "a Device entry belongs to no Feature")

		manifest := &Manifest{
			DataPlane: csiManifest().DataPlane,
			Docker:    lazyDocker(),
			GPU:       &GPU{Mode: runtimedef.GPUModeNVProxy},
		}
		assert.Equal(t, []runtimedef.EnabledFeature{
			{Name: runtimedef.FeatureDataPlane, Mode: string(runtimedef.SPIFFEModeCSI)},
			{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModePrivileged)},
			{Name: runtimedef.FeatureGPU, Mode: string(runtimedef.GPUModeNVProxy)},
		}, manifest.EnabledFeatures())
	})

	// ROOT CAUSE:
	//
	// RenderInsecure writes a Data Plane entry without a mode and resolves
	// no dataPlane Feature, but EnabledFeatures listed every Data Plane
	// entry, so it returned a dataPlane Feature with an empty mode that
	// status.runtime.features does not have.
	//
	// EnabledFeatures now leaves out the Data Plane of an insecure manifest.
	t.Run("leaves out an insecure Data Plane", func(t *testing.T) {
		t.Parallel()

		manifest := &Manifest{
			DataPlane:   &DataPlane{ExecdListen: testExecdListen},
			Docker:      lazyDocker(),
			Development: &Development{InsecureDataPlane: true},
		}
		assert.Equal(t, []runtimedef.EnabledFeature{
			{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModePrivileged)},
		}, manifest.EnabledFeatures(), "an insecure Data Plane belongs to no Feature")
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
		{name: "rejects a Module this rc-kube does not know", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1","android":{}}`), want: `unknown field "android"`},
		{name: "validates the Docker entry", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1","docker":{"mode":"Unprivileged"}}`), want: "manifest.docker.socket: Required value"},
		{name: "validates the Device entry", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1","device":{"internalListen":":44774","internalTokenFile":"/run/rc-internal/token"}}`), want: "manifest.device.x86Sim: Required value"},
		{name: "rejects trailing data", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1"} {}`), want: trailingDataError},
		// ROOT CAUSE:
		//
		// Decode checked for trailing data with decoder.More, which reports
		// false when the next token is "]" or "}", so a valid manifest
		// followed by a stray closing bracket decoded without an error.
		//
		// Decode now requires io.EOF after the manifest.
		{name: "rejects a trailing closing brace", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1"}}`), want: trailingDataError},
		{name: "rejects a trailing closing bracket", arg: encode(`{"apiVersion":"podmanifest.rc/v1alpha1"}]`), want: trailingDataError},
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

func lazyDocker() *Docker {
	return &Docker{
		Mode:         runtimedef.DockerModePrivileged,
		Lazy:         true,
		Socket:       "/run/rc/docker/docker.sock",
		DaemonSocket: "/run/rc/docker/dockerd.sock",
		Group:        1000,
		DataRoot:     "/run/rc/docker-storage/data",
		BlockVolume:  true,
	}
}

func TestDockerValidate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mutate func(d *Docker)
		want   []string
	}{
		{
			name:   "accepts lazy privileged Docker on a Block volume",
			mutate: func(*Docker) {},
		},
		{
			name: "accepts eager Docker without a daemon socket",
			mutate: func(d *Docker) {
				d.Lazy, d.DaemonSocket = false, ""
			},
		},
		{
			name:   "needs a Docker mode",
			mutate: func(d *Docker) { d.Mode = "" },
			want:   []string{"m.docker.mode"},
		},
		{
			name:   "rejects Disabled as a mode",
			mutate: func(d *Docker) { d.Mode = runtimedef.DockerModeDisabled },
			want:   []string{"m.docker.mode"},
		},
		{
			name:   "needs a socket",
			mutate: func(d *Docker) { d.Socket = "" },
			want:   []string{"m.docker.socket"},
		},
		{
			name:   "rejects a relative socket",
			mutate: func(d *Docker) { d.Socket = "docker.sock" },
			want:   []string{"m.docker.socket"},
		},
		{
			name:   "needs the daemon socket of lazy Docker",
			mutate: func(d *Docker) { d.DaemonSocket = "" },
			want:   []string{daemonSocketField},
		},
		{
			name:   "rejects a daemon socket equal to the socket",
			mutate: func(d *Docker) { d.DaemonSocket = d.Socket },
			want:   []string{daemonSocketField},
		},
		{
			name:   "rejects a daemon socket on eager Docker",
			mutate: func(d *Docker) { d.Lazy = false },
			want:   []string{daemonSocketField},
		},
		{
			name:   "rejects a negative group",
			mutate: func(d *Docker) { d.Group = -1 },
			want:   []string{"m.docker.group"},
		},
		{
			name:   "needs the data root of a Block volume",
			mutate: func(d *Docker) { d.DataRoot = "" },
			want:   []string{"m.docker.dataRoot"},
		},
		{
			name:   "rejects a Block volume for unprivileged Docker",
			mutate: func(d *Docker) { d.Mode = runtimedef.DockerModeUnprivileged },
			want:   []string{"m.docker.blockVolume"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			manifest := &Manifest{APIVersion: APIVersion, Docker: lazyDocker()}
			tc.mutate(manifest.Docker)

			errs := manifest.Validate(field.NewPath("m"))

			fields := make([]string, 0, len(errs))
			for _, err := range errs {
				fields = append(fields, err.Field)
			}

			assert.Equal(t, tc.want, nilIfEmpty(fields))
		})
	}
}

func TestGPUValidate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		gpu    GPU
		docker bool
		want   []string
	}{
		{
			name:   "accepts a GPU that reaches the Docker sidecar",
			gpu:    GPU{Mode: runtimedef.GPUModeNVProxy, DockerCDI: true},
			docker: true,
		},
		{
			name: "accepts a VFIO GPU without Docker",
			gpu:  GPU{Mode: runtimedef.GPUModeVFIO},
		},
		{
			name: "needs a GPU mode",
			gpu:  GPU{},
			want: []string{"m.gpu.mode"},
		},
		{
			name: "rejects Disabled as a mode",
			gpu:  GPU{Mode: runtimedef.GPUModeDisabled},
			want: []string{"m.gpu.mode"},
		},
		{
			name: "rejects a Docker CDI spec without Docker",
			gpu:  GPU{Mode: runtimedef.GPUModeHostDevice, DockerCDI: true},
			want: []string{gpuDockerCDIField},
		},
		{
			name:   "rejects a Docker CDI spec for a mode without NVIDIA device nodes",
			gpu:    GPU{Mode: runtimedef.GPUModeVFIO, DockerCDI: true},
			docker: true,
			want:   []string{gpuDockerCDIField},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			manifest := &Manifest{APIVersion: APIVersion, GPU: &tc.gpu}
			if tc.docker {
				manifest.Docker = lazyDocker()
			}

			fields := lo.Map(manifest.Validate(field.NewPath("m")), func(err *field.Error, _ int) string { return err.Field })

			assert.Equal(t, tc.want, nilIfEmpty(fields))
		})
	}
}

// gpuDockerCDIField is the field path GPU validation reports for the Docker
// CDI switch.
const gpuDockerCDIField = "m.gpu.dockerCdi"

func hardwareDevice() *Device {
	return &Device{
		InternalListen:    ":44774",
		InternalTokenFile: "/run/rc-internal/token",
		HardwareListen:    ":44775",
		HardwareTokenFile: "/run/rc-access/token",
		AutoStart:         true,
		X86Sim: &DeviceX86Sim{
			Model:        "iPhone 17",
			RuntimeBuild: "24B91016s",
			Fidelity:     devicedef.FidelityFast,
			DisplayPort:  7380,
			Foldable:     true,
			AssetLinks: []DeviceAssetLink{
				{
					Source: "/mnt/applesim",
					Target: "/var/lib/rc-device/applesim",
				},
			},
		},
	}
}

func TestDeviceValidate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mutate func(d *Device)
		want   []string
	}{
		{
			name:   "accepts a Device with a hardware listener",
			mutate: func(*Device) {},
		},
		{
			name: "accepts a warm Device without a hardware listener that pauses when ready",
			mutate: func(d *Device) {
				d.HardwareListen, d.HardwareTokenFile, d.PauseWhenReady = "", "", true
			},
		},
		{
			name:   "needs the lifecycle listener",
			mutate: func(d *Device) { d.InternalListen = "" },
			want:   []string{"m.device.internalListen"},
		},
		{
			name:   "rejects a listen address without a port",
			mutate: func(d *Device) { d.InternalListen = "0.0.0.0" },
			want:   []string{"m.device.internalListen"},
		},
		{
			name:   "rejects a listen address with port zero",
			mutate: func(d *Device) { d.HardwareListen = ":0" },
			want:   []string{"m.device.hardwareListen"},
		},
		{
			name:   "needs the lifecycle token file",
			mutate: func(d *Device) { d.InternalTokenFile = "" },
			want:   []string{"m.device.internalTokenFile"},
		},
		{
			name:   "needs the hardware token file of a hardware listener",
			mutate: func(d *Device) { d.HardwareTokenFile = "" },
			want:   []string{hardwareTokenField},
		},
		{
			name:   "rejects a hardware token file without a hardware listener",
			mutate: func(d *Device) { d.HardwareListen = "" },
			want:   []string{hardwareTokenField},
		},
		{
			name:   "rejects pausing a guest that does not start by itself",
			mutate: func(d *Device) { d.AutoStart, d.PauseWhenReady = false, true },
			want:   []string{"m.device.pauseWhenReady"},
		},
		{
			name:   "needs the x86sim driver",
			mutate: func(d *Device) { d.X86Sim = nil },
			want:   []string{"m.device.x86Sim"},
		},
		{
			name:   "needs a model",
			mutate: func(d *Device) { d.X86Sim.Model = " " },
			want:   []string{"m.device.x86Sim.model"},
		},
		{
			name:   "rejects an unknown fidelity",
			mutate: func(d *Device) { d.X86Sim.Fidelity = "Ultra" },
			want:   []string{"m.device.x86Sim.fidelity"},
		},
		{
			name:   "rejects a display port out of range",
			mutate: func(d *Device) { d.X86Sim.DisplayPort = 70000 },
			want:   []string{"m.device.x86Sim.displayPort"},
		},
		{
			name:   "rejects a relative asset link",
			mutate: func(d *Device) { d.X86Sim.AssetLinks[0].Target = "applesim" },
			want:   []string{"m.device.x86Sim.assetLinks[0].target"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			manifest := &Manifest{APIVersion: APIVersion, Device: hardwareDevice()}
			tc.mutate(manifest.Device)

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
