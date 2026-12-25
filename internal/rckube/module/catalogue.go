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

package module

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"

	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

// Probe names of the catalogue.
const (
	ProbeNVIDIA               ProbeName = "nvidia"
	ProbeVFIO                 ProbeName = "vfio"
	ProbeKVM                  ProbeName = "kvm"
	ProbeFUSE                 ProbeName = "fuse"
	ProbeCgroup               ProbeName = "cgroup"
	ProbeUserNamespace        ProbeName = "userns"
	ProbeCapabilities         ProbeName = "capabilities"
	ProbeBlockDevices         ProbeName = "block"
	ProbeLXCFS                ProbeName = "lxcfs"
	ProbeSPIFFESocket         ProbeName = "spiffe-socket"
	ProbeSPIFFEPodCertificate ProbeName = "spiffe-podcertificate"
)

// Fact keys shared by several Probes.
const (
	factPath   = "path"
	factDevice = "device"
)

// NewProbes returns the Probe catalogue of design section 4, in a fixed
// order. Each Probe names the capability paths it can confirm.
func NewProbes(opts ...ProbeOption) []Probe {
	options := probeOptions{}
	for _, opt := range opts {
		opt(&options)
	}

	spiffeDir := cmp.Or(options.spiffeDir, providerspiffe.DefaultSocketDir)
	spiffeSocket := cmp.Or(options.spiffeSocketFile, providerspiffe.DefaultSocketFile)

	return []Probe{
		{
			Name:   ProbeNVIDIA,
			Claims: []Claim{ClaimGPUHostDevice, ClaimGPUNVProxy},
			check:  checkNVIDIA,
		},
		{
			Name:   ProbeVFIO,
			Claims: []Claim{ClaimGPUVFIO},
			check:  checkVFIO,
		},
		{
			// NOTICE: no capability path claims KVM today; Workspaces that
			// run their own VMs read this fact.
			Name:  ProbeKVM,
			check: checkKVM,
		},
		{
			// TODO: /dev/fuse joins capabilities.docker.unprivileged only when
			// the Docker storage driver needs it (fuse-overlayfs). The manager
			// renders no --storage-driver, so dockerd picks overlay2 and the
			// Docker Module does not check FUSE. Trigger: a Docker entry that
			// names fuse-overlayfs.
			Name:  ProbeFUSE,
			check: checkFUSE,
		},
		{
			Name: ProbeCgroup,
			Claims: []Claim{
				ClaimDockerUnprivileged,
				ClaimDockerPrivileged,
				ClaimDockerUnsafePrivileged,
			},
			check: checkCgroup,
		},
		{
			Name:   ProbeUserNamespace,
			Claims: []Claim{ClaimDockerUnprivileged},
			check:  checkUserNamespace,
		},
		{
			Name:   ProbeCapabilities,
			Claims: []Claim{ClaimDockerPrivileged, ClaimDockerUnsafePrivileged},
			check:  checkCapabilities,
		},
		{
			Name:   ProbeBlockDevices,
			Claims: []Claim{ClaimStorageBlockVolume},
			check:  newBlockDevicesCheck(options.blockDevices),
		},
		{
			Name:   ProbeLXCFS,
			Claims: []Claim{ClaimStorageLXCFS},
			check:  checkLXCFS,
		},
		{
			Name:   ProbeSPIFFESocket,
			Claims: []Claim{ClaimSPIFFECSI},
			check:  newSPIFFESocketCheck(spiffeDir, spiffeSocket),
		},
		{
			Name:   ProbeSPIFFEPodCertificate,
			Claims: []Claim{ClaimSPIFFEPodCertificate},
			check:  newSPIFFEPodCertificateCheck(spiffeDir),
		},
	}
}

// requireNode checks that the in-Pod path abs exists with type want. A
// missing node or another type is a CapabilityMissingError; any other stat
// error means the Probe could not tell.
func requireNode(host *Host, abs string, want NodeType) (Node, error) {
	node, err := host.Kernel().Stat(host.path(abs))
	if errors.Is(err, fs.ErrNotExist) {
		return Node{}, missing(fmt.Sprintf("no %s %s", abs, describeNodeType(want)))
	}

	if err != nil {
		return Node{}, err
	}

	if node.Type != want {
		return node, missing(fmt.Sprintf("%s is a %s, not a %s", abs, describeNodeType(node.Type), describeNodeType(want)))
	}

	return node, nil
}

func describeNodeType(t NodeType) string {
	switch t {
	case NodeTypeCharDevice:
		return "character device"
	case NodeTypeBlockDevice:
		return "block device"
	case NodeTypeSocket:
		return "socket"
	case NodeTypeDirectory:
		return "directory"
	case NodeTypeRegular:
		return "regular file"
	default:
		return "special file"
	}
}

func deviceNumber(node Node) string {
	return fmt.Sprintf("%d:%d", node.Major, node.Minor)
}
