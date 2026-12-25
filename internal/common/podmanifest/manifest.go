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
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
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
type Manifest struct {
	APIVersion string `json:"apiVersion"`
	// Fingerprint is the Resolved Runtime fingerprint of the plan the
	// manifest was rendered from (status.runtime.fingerprint). The WarmPool
	// claim match covers it, so a warm Pod and the Workspace that claims it
	// record the same value. It is empty for a Pod without a Resolved
	// Runtime, such as a Windows or Darwin Workspace or an environment
	// editor.
	Fingerprint string `json:"fingerprint,omitempty"`

	// DataPlane, Docker, and GPU are the entries of the Features the plan
	// enables (status.runtime.features): each enabled Feature has exactly
	// one entry, in the Feature's mode, and no entry exists without one.
	DataPlane *DataPlane `json:"dataPlane,omitempty"`
	Docker    *Docker    `json:"docker,omitempty"`
	GPU       *GPU       `json:"gpu,omitempty"`
	// Device is the core of a Device Pod. It belongs to no Feature.
	Device *Device `json:"device,omitempty"`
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
	// GatewayID is the SPIFFE ID of the Data Plane Gateway allowed to
	// connect.
	GatewayID string `json:"gatewayID,omitempty"`
}

// Docker configures the Docker Module of the Docker sidecar: the decided
// Docker Feature mode, when dockerd starts, and what the Probes check before
// it starts. The dockerd command line is not here: the manager renders it
// after "--" of the sidecar arguments, because it depends on the DinD image.
//
// NOTICE: there is no raw block device here. A Block-mode Docker volume is
// attached only to the mount-docker-data sidecar, which formats and mounts it
// at DataRoot (see internal/k8s/podspec/docker.go); the Docker sidecar sees
// only the mounted filesystem, so BlockVolume makes the Probe check that
// mount.
type Docker struct {
	// Mode is the decided Docker Feature mode. It selects the Probes.
	Mode runtimedef.DockerMode `json:"mode"`
	// Lazy starts dockerd on the first client connection to Socket instead
	// of when the container starts.
	Lazy bool `json:"lazy,omitempty"`
	// Socket is the Docker socket the Workspace dials (DOCKER_HOST). Without
	// Lazy, dockerd listens on it itself.
	Socket string `json:"socket"`
	// DaemonSocket is the socket dockerd listens on with Lazy set. The
	// Module listens on Socket and forwards every connection to it.
	DaemonSocket string `json:"daemonSocket,omitempty"`
	// Group owns Socket with Lazy set, so the agent user can reach it.
	// Without Lazy, dockerd sets the group itself (dockerd --group).
	Group int64 `json:"group,omitempty"`
	// DataRoot is the dockerd data root (dockerd --data-root). Empty means
	// the dockerd default.
	DataRoot string `json:"dataRoot,omitempty"`
	// BlockVolume says DataRoot is the filesystem the mount-docker-data
	// sidecar mounted from a Block-mode volume.
	BlockVolume bool `json:"blockVolume,omitempty"`
}

// GPU is the entry of the GPU Feature: the decided GPU mode, and whether the
// Docker sidecar receives the GPU.
type GPU struct {
	// Mode is the decided GPU Feature mode.
	Mode runtimedef.GPUMode `json:"mode"`
	// DockerCDI says the Docker sidecar receives the GPU, so the gpu-cdi
	// Module writes a CDI spec for it before dockerd starts. The manager sets
	// it only when the GPU reaches the Pod as a DRA claim, which it attaches
	// to the sidecar too.
	//
	// NOTICE: extended resource GPUs (HAMi, device plugins) reach only the
	// runtime container that requests them, so the sidecar has no device
	// nodes and a CDI spec would name a GPU it does not have.
	DockerCDI bool `json:"dockerCdi,omitempty"`
}

// Device configures the device Module of a Device Pod: the controller-only
// DeviceLifecycleService listener, the optional DeviceHardwareService
// listener, and the guest driver. Tokens stay in the mounted Secrets; the
// entry holds only their file paths.
type Device struct {
	// InternalListen is the TCP address of the controller-only
	// DeviceLifecycleService, for example ":44774".
	InternalListen string `json:"internalListen"`
	// InternalTokenFile is the bearer token file of DeviceLifecycleService.
	InternalTokenFile string `json:"internalTokenFile"`
	// HardwareListen is the TCP address of DeviceHardwareService. Empty
	// leaves the listener out, as in a warm Pod that has no access token.
	HardwareListen string `json:"hardwareListen,omitempty"`
	// HardwareTokenFile is the bearer token file of DeviceHardwareService.
	// It is set exactly when HardwareListen is.
	HardwareTokenFile string `json:"hardwareTokenFile,omitempty"`
	// AutoStart boots the guest when the Module starts.
	AutoStart bool `json:"autoStart,omitempty"`
	// PauseWhenReady pauses the auto-started guest once its home screen is
	// ready, unless a client started it first. It needs AutoStart.
	PauseWhenReady bool `json:"pauseWhenReady,omitempty"`
	// X86Sim configures the x86sim driver.
	//
	// NOTICE: x86sim is the only driver rc-kube runs. Device Pods of other
	// drivers run their image entrypoint and have no Pod Manifest, so the
	// field is required until a second driver gets a Module.
	X86Sim *DeviceX86Sim `json:"x86Sim"`
}

// DeviceX86Sim configures the x86sim driver of the device Module. Every value
// comes from the resolved DeviceDefinition and Device, which the Device pool
// key covers, so a warm Pod and the Device that claims it agree on it.
type DeviceX86Sim struct {
	// Model is the x86sim device model, for example "iPhone 17".
	Model string `json:"model"`
	// RuntimeBuild is the simulator runtime build x86sim fetches. Empty
	// lets x86sim choose.
	RuntimeBuild string `json:"runtimeBuild,omitempty"`
	// Fidelity is the rendering quality. Empty keeps the x86sim default.
	Fidelity devicedef.Fidelity `json:"fidelity,omitempty"`
	// DisplayPort is the TCP port of the display and input stream proxy.
	// Zero runs no display server.
	DisplayPort int32 `json:"displayPort,omitempty"`
	// Foldable turns on the hinge hardware controls.
	Foldable bool `json:"foldable,omitempty"`
	// AssetLinks are symlinks to mounted asset images that the driver makes
	// before the guest boots.
	AssetLinks []DeviceAssetLink `json:"assetLinks,omitempty"`
}

// DeviceAssetLink is one symlink at Target that points to the mounted asset
// directory Source.
type DeviceAssetLink struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

// Development holds development-only settings. They are not Features, so the
// manager never derives them from a Workspace Plan.
type Development struct {
	// InsecureDataPlane serves the Data Plane listeners without mTLS.
	//
	// NOTICE: this is a security boundary. With it set, anything that reaches
	// the Pod IP can run processes in the Workspace. It exists only for local
	// testing and exec bridges, and only the Data Plane renderer's
	// development path sets it.
	InsecureDataPlane bool `json:"insecureDataPlane,omitempty"`
}

// EnabledFeatures returns the Feature and mode of each Feature entry of the
// manifest, sorted by name like status.runtime.features. It lists the entries
// only; Device and Development belong to no Feature, and neither does the Data
// Plane of an insecure development manifest.
func (m *Manifest) EnabledFeatures() []runtimedef.EnabledFeature {
	var features []runtimedef.EnabledFeature

	if m.DataPlane != nil && !m.InsecureDataPlane() {
		features = append(features, runtimedef.EnabledFeature{Name: runtimedef.FeatureDataPlane, Mode: string(m.DataPlane.Mode)})
	}

	if m.Docker != nil {
		features = append(features, runtimedef.EnabledFeature{Name: runtimedef.FeatureDocker, Mode: string(m.Docker.Mode)})
	}

	if m.GPU != nil {
		features = append(features, runtimedef.EnabledFeature{Name: runtimedef.FeatureGPU, Mode: string(m.GPU.Mode)})
	}

	return features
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

	if m.Docker != nil {
		errs = append(errs, m.Docker.validate(fldPath.Child("docker"))...)
	}

	if m.GPU != nil {
		errs = append(errs, m.GPU.validate(fldPath.Child("gpu"), m.Docker != nil)...)
	}

	if m.Device != nil {
		errs = append(errs, m.Device.validate(fldPath.Child("device"))...)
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
			{name: "gatewayID", value: d.GatewayID},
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

	_, err := spiffeid.FromString(strings.TrimSpace(d.GatewayID))
	if err != nil {
		errs = append(errs, field.Invalid(fldPath.Child("gatewayID"), d.GatewayID, err.Error()))
	}

	return errs
}

func (d *Docker) validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	switch d.Mode {
	case runtimedef.DockerModeUnprivileged, runtimedef.DockerModePrivileged, runtimedef.DockerModeUnsafePrivileged:
	case "":
		errs = append(errs, field.Required(fldPath.Child("mode"), "the decided Docker mode"))
	default:
		errs = append(errs, field.NotSupported(fldPath.Child("mode"), d.Mode, []runtimedef.DockerMode{
			runtimedef.DockerModeUnprivileged,
			runtimedef.DockerModePrivileged,
			runtimedef.DockerModeUnsafePrivileged,
		}))
	}

	errs = append(errs, requireAbsolute(fldPath.Child("socket"), d.Socket, true)...)

	if d.Lazy {
		errs = append(errs, requireAbsolute(fldPath.Child("daemonSocket"), d.DaemonSocket, true)...)
		if d.DaemonSocket != "" && path.Clean(d.DaemonSocket) == path.Clean(d.Socket) {
			errs = append(errs, field.Invalid(fldPath.Child("daemonSocket"), d.DaemonSocket, "must differ from socket"))
		}
	} else if d.DaemonSocket != "" {
		errs = append(errs, field.Forbidden(fldPath.Child("daemonSocket"), "only lazy Docker has a separate daemon socket"))
	}

	if d.Group < 0 {
		errs = append(errs, field.Invalid(fldPath.Child("group"), d.Group, "must not be negative"))
	}

	errs = append(errs, requireAbsolute(fldPath.Child("dataRoot"), d.DataRoot, d.BlockVolume)...)

	if d.BlockVolume && d.Mode == runtimedef.DockerModeUnprivileged {
		errs = append(errs, field.Forbidden(fldPath.Child("blockVolume"), "unprivileged Docker cannot use a Block-mode volume"))
	}

	return errs
}

func (g *GPU) validate(fldPath *field.Path, docker bool) field.ErrorList {
	var errs field.ErrorList

	switch g.Mode {
	case runtimedef.GPUModeHostDevice, runtimedef.GPUModeNVProxy, runtimedef.GPUModeVFIO:
	case runtimedef.GPUModeUnset:
		errs = append(errs, field.Required(fldPath.Child("mode"), "the decided GPU mode"))
	default:
		errs = append(errs, field.NotSupported(fldPath.Child("mode"), g.Mode, []runtimedef.GPUMode{
			runtimedef.GPUModeHostDevice,
			runtimedef.GPUModeNVProxy,
			runtimedef.GPUModeVFIO,
		}))
	}

	if !g.DockerCDI {
		return errs
	}

	if !docker {
		errs = append(errs, field.Forbidden(fldPath.Child("dockerCdi"), "needs docker"))
	}

	if g.Mode == runtimedef.GPUModeVFIO {
		// VFIO hands the GPU to a VM, so there are no NVIDIA device nodes
		// for a CDI spec to name.
		errs = append(errs, field.Forbidden(fldPath.Child("dockerCdi"), "mode VFIO has no NVIDIA device nodes for a CDI spec"))
	}

	return errs
}

func (d *Device) validate(fldPath *field.Path) field.ErrorList {
	var errs field.ErrorList

	errs = append(errs, validateListenAddress(fldPath.Child("internalListen"), d.InternalListen, true)...)
	errs = append(errs, requireAbsolute(fldPath.Child("internalTokenFile"), d.InternalTokenFile, true)...)
	errs = append(errs, validateListenAddress(fldPath.Child("hardwareListen"), d.HardwareListen, false)...)

	switch {
	case d.HardwareListen != "":
		errs = append(errs, requireAbsolute(fldPath.Child("hardwareTokenFile"), d.HardwareTokenFile, true)...)
	case d.HardwareTokenFile != "":
		errs = append(errs, field.Forbidden(fldPath.Child("hardwareTokenFile"), "needs hardwareListen"))
	}

	if d.PauseWhenReady && !d.AutoStart {
		errs = append(errs, field.Forbidden(fldPath.Child("pauseWhenReady"), "needs autoStart"))
	}

	if d.X86Sim == nil {
		return append(errs, field.Required(fldPath.Child("x86Sim"), "the only driver rc-kube runs"))
	}

	x86SimPath := fldPath.Child("x86Sim")

	if strings.TrimSpace(d.X86Sim.Model) == "" {
		errs = append(errs, field.Required(x86SimPath.Child("model"), "the x86sim device model"))
	}

	switch d.X86Sim.Fidelity {
	case "", devicedef.FidelityFast, devicedef.FidelityHigh:
	default:
		errs = append(errs, field.NotSupported(x86SimPath.Child("fidelity"), d.X86Sim.Fidelity, []devicedef.Fidelity{
			devicedef.FidelityFast,
			devicedef.FidelityHigh,
		}))
	}

	if d.X86Sim.DisplayPort < 0 || d.X86Sim.DisplayPort > maxPort {
		errs = append(errs, field.Invalid(x86SimPath.Child("displayPort"), d.X86Sim.DisplayPort, "must be 0 or a TCP port"))
	}

	for i, link := range d.X86Sim.AssetLinks {
		linkPath := x86SimPath.Child("assetLinks").Index(i)
		errs = append(errs, requireAbsolute(linkPath.Child("source"), link.Source, true)...)
		errs = append(errs, requireAbsolute(linkPath.Child("target"), link.Target, true)...)
	}

	return errs
}

// maxPort is the highest TCP port number.
const maxPort = 65535

// validateListenAddress checks a "host:port" TCP listen address with a
// numeric port; the host may be empty. An empty value is an error only when
// required.
//
// NOTICE: this package must not import net (test/arch rule P2), so the
// address is split by hand like net.SplitHostPort for the forms rc renders.
func validateListenAddress(fldPath *field.Path, value string, required bool) field.ErrorList {
	if value == "" {
		if required {
			return field.ErrorList{field.Required(fldPath, "a host:port listen address")}
		}

		return nil
	}

	_, rawPort, found := strings.CutLast(value, ":")
	if !found {
		return field.ErrorList{field.Invalid(fldPath, value, "must be host:port")}
	}

	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > maxPort {
		return field.ErrorList{field.Invalid(fldPath, value, "must end in a TCP port")}
	}

	return nil
}

// requireAbsolute checks that value is a clean absolute path; an empty value
// is an error only when required.
func requireAbsolute(fldPath *field.Path, value string, required bool) field.ErrorList {
	switch {
	case value == "" && required:
		return field.ErrorList{field.Required(fldPath, "an absolute path")}
	case value == "":
		return nil
	case !path.IsAbs(value) || path.Clean(value) != value:
		return field.ErrorList{field.Invalid(fldPath, value, "must be a clean absolute path")}
	default:
		return nil
	}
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

	manifest := new(Manifest)

	err = decoder.Decode(manifest)
	if err != nil {
		return nil, fmt.Errorf("unmarshal Pod Manifest: %w", err)
	}

	// NOTICE: not decoder.More, which reports false before a stray "]" or
	// "}" as well as at the end of the input.
	_, err = decoder.Token()
	if !errors.Is(err, io.EOF) {
		return nil, errors.New("unmarshal Pod Manifest: trailing data")
	}

	if manifest.APIVersion != APIVersion {
		return nil, fmt.Errorf("decode Pod Manifest: apiVersion %q is not %q", manifest.APIVersion, APIVersion)
	}

	invalid := manifest.Validate(field.NewPath("manifest")).ToAggregate()
	if invalid != nil {
		return nil, fmt.Errorf("decode Pod Manifest: %w", invalid)
	}

	return manifest, nil
}
