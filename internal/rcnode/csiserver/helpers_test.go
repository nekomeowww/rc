//go:build !windows

// NOTICE: rc-node runs only on Linux nodes, and these tests use Linux host
// paths, which filepath.IsAbs rejects on Windows. They run everywhere else,
// so they stay fast on macOS development machines.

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

package csiserver

import (
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount/hostmounttest"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
)

const (
	testNode      = "node-a"
	testVolumeID  = "csi-0123"
	testPodUID    = "pod-uid"
	testNamespace = "team"
	testPodName   = "workspace"
)

func newTestNodeServer(t *testing.T, mounts *hostmounttest.Mounter) *nodeServer {
	t.Helper()

	stateDir := t.TempDir()

	volumes, err := nodestate.NewVolumeStore(stateDir)
	require.NoError(t, err)

	return &nodeServer{
		nodeName: testNode,
		busesDir: nodestate.BusesDir(stateDir),
		mounts:   mounts,
		volumes:  volumes,
		busLock:  new(nodestate.BusLock),
	}
}

func publishRequest(target string) *csi.NodePublishVolumeRequest {
	return &csi.NodePublishVolumeRequest{
		VolumeId:   testVolumeID,
		TargetPath: target,
		VolumeCapability: &csi.VolumeCapability{
			AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}},
		},
		VolumeContext: map[string]string{
			volumeContextEphemeral:    "true",
			volumeContextPodUID:       testPodUID,
			volumeContextPodNamespace: testNamespace,
			volumeContextPodName:      testPodName,
			hotmount.AttributeRole:    hotmount.RoleWorkspace,
			hotmount.AttributeUID:     "1000",
			hotmount.AttributeGID:     "2000",
		},
	}
}
