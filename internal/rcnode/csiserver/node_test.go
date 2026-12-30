//go:build !windows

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
	"errors"
	"path/filepath"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount/hostmounttest"
)

func TestNodePublishVolume(t *testing.T) {
	t.Parallel()

	t.Run("binds an owned bus directory at the target", func(t *testing.T) {
		t.Parallel()

		mounts := hostmounttest.New()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)

		busDir := filepath.Join(server.busesDir, testPodUID, hotmount.RoleWorkspace)
		assert.Equal(t, hostmounttest.Mkdir{UID: 1000, GID: 2000}, mounts.Mkdirs[busDir])
		assert.Equal(t, hostmounttest.Mount{Source: busDir}, mounts.Attached[target])
		assert.DirExists(t, target)

		_, err = server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)
		assert.Equal(t, 1, mounts.Attaches, "publishing a published target is a no-op")
	})

	// ROOT CAUSE:
	//
	// NodePublishVolume wrote the volume record and created the bus
	// directory before the steps that can fail. kubelet treats a final error
	// such as Internal as "not mounted": it removes the target directory and
	// never calls NodeUnpublishVolume for it, so the record and the bus
	// directory stayed on the node for good when the Pod went away before a
	// retry succeeded.
	//
	// A failed publish now removes what it created before it returns.
	// Reference: https://github.com/kubernetes/kubernetes/blob/v1.34.0/pkg/volume/csi/csi_mounter.go#L308-L316
	t.Run("removes the record and bus directory of a failed publish", func(t *testing.T) {
		t.Parallel()

		mounts := hostmounttest.New()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")
		mounts.FailAttach[target] = errors.New("invalid argument")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		assert.Equal(t, codes.Internal, status.Code(err))

		assert.NoFileExists(t, server.volumes.Path(testVolumeID), "the volume record is removed")
		assert.Equal(t, []string{filepath.Join(server.busesDir, testPodUID, hotmount.RoleWorkspace)}, mounts.Removed, "the bus directory is removed")
		assert.False(t, mounts.IsMounted(target))
	})

	t.Run("rejects a volume that is not ephemeral", func(t *testing.T) {
		t.Parallel()

		server := newTestNodeServer(t, hostmounttest.New())
		req := publishRequest(filepath.Join(t.TempDir(), "mount"))
		req.VolumeContext[volumeContextEphemeral] = "false"

		_, err := server.NodePublishVolume(t.Context(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("rejects an invalid role or owner", func(t *testing.T) {
		t.Parallel()

		server := newTestNodeServer(t, hostmounttest.New())

		req := publishRequest(filepath.Join(t.TempDir(), "mount"))
		req.VolumeContext[hotmount.AttributeRole] = "other"
		_, err := server.NodePublishVolume(t.Context(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))

		req = publishRequest(filepath.Join(t.TempDir(), "mount"))
		req.VolumeContext[hotmount.AttributeUID] = "-1"
		_, err = server.NodePublishVolume(t.Context(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))

		req = publishRequest(filepath.Join(t.TempDir(), "mount"))
		req.VolumeContext[volumeContextPodUID] = "../x"
		_, err = server.NodePublishVolume(t.Context(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})
}

func TestNodeUnpublishVolume(t *testing.T) {
	t.Parallel()

	t.Run("detaches hot mounts and the target before removing the bus directory", func(t *testing.T) {
		t.Parallel()

		mounts := hostmounttest.New()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)

		mounts.Mount(target + "/a/deep")
		mounts.Mount(target + "/src")

		_, err = server.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: testVolumeID, TargetPath: target})
		require.NoError(t, err)

		assert.Equal(t, []string{target + "/a/deep", target + "/src", target}, mounts.Detached, "children first, deepest first")
		assert.Equal(t, []string{filepath.Join(server.busesDir, testPodUID, hotmount.RoleWorkspace)}, mounts.Removed)
		assert.NoDirExists(t, target)
	})

	t.Run("refuses to remove anything while a hot mount stays", func(t *testing.T) {
		t.Parallel()

		mounts := hostmounttest.New()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)

		mounts.Mount(target + "/src")
		mounts.FailDetach[target+"/src"] = errors.New("device or resource busy")

		_, err = server.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: testVolumeID, TargetPath: target})
		require.Error(t, err, "kubelet retries")
		assert.Empty(t, mounts.Removed)
		assert.True(t, mounts.IsMounted(target))
	})

	t.Run("succeeds for a volume that is not published", func(t *testing.T) {
		t.Parallel()

		server := newTestNodeServer(t, hostmounttest.New())

		_, err := server.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: testVolumeID, TargetPath: filepath.Join(t.TempDir(), "mount")})
		require.NoError(t, err)
	})
}
