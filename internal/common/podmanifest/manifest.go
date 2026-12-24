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
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

// APIVersion is the only Pod Manifest version rc-kube accepts. A different
// value fails decoding; there is no conversion.
const APIVersion = "podmanifest.rc/v1alpha1"

// ManifestFlag names the rc-kube argument that carries the encoded Pod
// Manifest.
const ManifestFlag = "manifest"

// Manifest lists the Modules of one Pod and how they are configured. A nil
// field means the Module is not in the manifest. It holds no secrets: token
// values, keys, and credentials stay in files and Secrets, and the manifest
// holds only their paths.
//
// See docs/ai/references/workspaces/2026-12-25-pod-modules-design.md,
// section 2.
//
// TODO: Docker and GPU (slice M3) and Device (slice M4) join here with their
// Modules. Until then a manifest that names them fails decoding, because an
// entry no Module reads would run with less than it asked for.
type Manifest struct {
	APIVersion string `json:"apiVersion"`
	// Fingerprint is the Workspace Plan fingerprint the manifest was
	// rendered from. It is empty when rc-kube built the manifest from the
	// legacy serve flags.
	//
	// TODO: required once the manager renders the manifest (slice M5).
	Fingerprint string `json:"fingerprint,omitempty"`

	DataPlane *DataPlane `json:"dataPlane,omitempty"`
	// Development holds settings outside Features that only development and
	// test setups use.
	Development *Development `json:"development,omitempty"`
}

// DataPlane configures the Data Plane identity and its listeners (OpenSandbox
// execd, E2B envd, and SSH). An empty listen address leaves that listener out.
type DataPlane struct {
	// Mode is the decided SPIFFE mode of the Data Plane Feature. It is empty
	// only when Development.InsecureDataPlane is set.
	Mode runtimedef.SPIFFEMode `json:"mode,omitempty"`

	ExecdListen string `json:"execdListen,omitempty"`
	EnvdListen  string `json:"envdListen,omitempty"`
	SSHListen   string `json:"sshListen,omitempty"`

	// SPIFFESocket is the SPIFFE Workload API socket URI of mode CSI.
	SPIFFESocket string `json:"spiffeSocket,omitempty"`
	// CredentialDir holds the SPIFFE Filesystem Delivery credentials of mode
	// PodCertificate.
	CredentialDir string `json:"credentialDir,omitempty"`
	// GatewaySPIFFEID is the SPIFFE ID of the Data Plane Gateway allowed to
	// connect.
	GatewaySPIFFEID string `json:"gatewaySPIFFEID,omitempty"`
}

// Development holds development-only settings. They are not Features, so the
// manager never derives them from a Workspace Plan.
type Development struct {
	// InsecureDataPlane serves the Data Plane listeners without mTLS.
	//
	// NOTICE: this is a security boundary. With it set, anything that reaches
	// the Pod IP can run processes in the Workspace. It exists only for local
	// testing and exec bridges, matching the legacy --data-plane-insecure
	// flag.
	InsecureDataPlane bool `json:"insecureDataPlane,omitempty"`
}

// InsecureDataPlane reports whether the manifest turns mTLS off for the Data
// Plane listeners.
func (m *Manifest) InsecureDataPlane() bool {
	return m.Development != nil && m.Development.InsecureDataPlane
}

// Validate checks the manifest. It does not check APIVersion, which Decode
// checks before anything else.
func (m *Manifest) Validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	if m.DataPlane != nil {
		errs = append(errs, m.DataPlane.validate(fldPath.Child("dataPlane"), m.InsecureDataPlane())...)
	}

	if m.InsecureDataPlane() && m.DataPlane == nil {
		errs = append(errs, field.Invalid(fldPath.Child("development", "insecureDataPlane"), true, "needs dataPlane"))
	}

	return errs
}

func (d *DataPlane) validate(fldPath *field.Path, insecure bool) field.ErrorList {
	var errs field.ErrorList

	if d.ExecdListen == "" && d.EnvdListen == "" && d.SSHListen == "" {
		errs = append(errs, field.Required(fldPath, "at least one of execdListen, envdListen, or sshListen"))
	}

	if insecure {
		// An insecure Data Plane has no identity, so identity settings would
		// be silently ignored.
		identity := []struct{ name, value string }{
			{name: "mode", value: string(d.Mode)},
			{name: "spiffeSocket", value: d.SPIFFESocket},
			{name: "credentialDir", value: d.CredentialDir},
			{name: "gatewaySPIFFEID", value: d.GatewaySPIFFEID},
		}
		for _, setting := range identity {
			if setting.value != "" {
				errs = append(errs, field.Forbidden(fldPath.Child(setting.name), "must be empty when development.insecureDataPlane is set"))
			}
		}

		return errs
	}

	switch d.Mode {
	case runtimedef.SPIFFEModeCSI:
		if d.SPIFFESocket == "" {
			errs = append(errs, field.Required(fldPath.Child("spiffeSocket"), "mode CSI reads the Workload API socket"))
		}

		if d.CredentialDir != "" {
			errs = append(errs, field.Forbidden(fldPath.Child("credentialDir"), "mode CSI reads the Workload API socket"))
		}
	case runtimedef.SPIFFEModePodCertificate:
		if d.CredentialDir == "" {
			errs = append(errs, field.Required(fldPath.Child("credentialDir"), "mode PodCertificate reads credential files"))
		}

		if d.SPIFFESocket != "" {
			errs = append(errs, field.Forbidden(fldPath.Child("spiffeSocket"), "mode PodCertificate reads credential files"))
		}
	case "":
		errs = append(errs, field.Required(fldPath.Child("mode"), "the decided SPIFFE mode"))
	default:
		errs = append(errs, field.NotSupported(fldPath.Child("mode"), d.Mode, []runtimedef.SPIFFEMode{
			runtimedef.SPIFFEModeCSI,
			runtimedef.SPIFFEModePodCertificate,
		}))
	}

	_, err := spiffeid.FromString(strings.TrimSpace(d.GatewaySPIFFEID))
	if err != nil {
		errs = append(errs, field.Invalid(fldPath.Child("gatewaySPIFFEID"), d.GatewaySPIFFEID, err.Error()))
	}

	return errs
}

// Encode validates m and returns the base64url JSON form of the --manifest
// argument, the same encoding as --services.
func Encode(m *Manifest) (string, error) {
	if m.APIVersion != APIVersion {
		return "", fmt.Errorf("encode Pod Manifest: apiVersion %q is not %q", m.APIVersion, APIVersion)
	}

	invalid := m.Validate(field.NewPath("manifest")).ToAggregate()
	if invalid != nil {
		return "", fmt.Errorf("encode Pod Manifest: %w", invalid)
	}

	data, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal Pod Manifest: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(data), nil
}

// Decode parses the --manifest argument, checks APIVersion, rejects unknown
// fields, and validates the result.
func Decode(arg string) (*Manifest, error) {
	data, err := base64.RawURLEncoding.DecodeString(arg)
	if err != nil {
		return nil, fmt.Errorf("decode Pod Manifest: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	m := new(Manifest)

	err = decoder.Decode(m)
	if err != nil {
		return nil, fmt.Errorf("unmarshal Pod Manifest: %w", err)
	}

	if decoder.More() {
		return nil, errors.New("unmarshal Pod Manifest: trailing data")
	}

	if m.APIVersion != APIVersion {
		return nil, fmt.Errorf("decode Pod Manifest: apiVersion %q is not %q", m.APIVersion, APIVersion)
	}

	invalid := m.Validate(field.NewPath("manifest")).ToAggregate()
	if invalid != nil {
		return nil, fmt.Errorf("decode Pod Manifest: %w", invalid)
	}

	return m, nil
}
