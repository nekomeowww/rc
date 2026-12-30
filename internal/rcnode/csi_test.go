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

package rcnode

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

func newTestNodeServer(t *testing.T, mounts *fakeMounter) *nodeServer {
	t.Helper()

	return &nodeServer{
		nodeName: testNode,
		stateDir: t.TempDir(),
		mounts:   mounts,
		busLock:  new(sync.Mutex),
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
			volumeContextPodUID:       string(testPodUID),
			volumeContextPodNamespace: testNamespace,
			volumeContextPodName:      testPodName,
			hotmount.AttributeRole:    hotmount.RoleWorkspace,
			hotmount.AttributeUID:     "1000",
			hotmount.AttributeGID:     "2000",
		},
	}
}

func TestNodePublishVolume(t *testing.T) {
	t.Parallel()

	t.Run("binds an owned bus directory at the target", func(t *testing.T) {
		t.Parallel()

		mounts := newFakeMounter()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)

		busDir := filepath.Join(server.stateDir, busesDir, string(testPodUID), hotmount.RoleWorkspace)
		assert.Equal(t, fakeMkdir{uid: 1000, gid: 2000}, mounts.mkdirs[busDir])
		assert.Equal(t, fakeMount{source: busDir}, mounts.attached[target])
		assert.DirExists(t, target)

		_, err = server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)
		assert.Equal(t, 1, mounts.attaches, "publishing a published target is a no-op")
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

		mounts := newFakeMounter()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")
		mounts.failAttach[target] = errors.New("invalid argument")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		assert.Equal(t, codes.Internal, status.Code(err))

		assert.NoFileExists(t, server.volumePath(testVolumeID), "the volume record is removed")
		assert.Equal(t, []string{filepath.Join(server.stateDir, busesDir, string(testPodUID), hotmount.RoleWorkspace)}, mounts.removed, "the bus directory is removed")
		assert.False(t, mounts.isMounted(target))
	})

	t.Run("rejects a volume that is not ephemeral", func(t *testing.T) {
		t.Parallel()

		server := newTestNodeServer(t, newFakeMounter())
		req := publishRequest(filepath.Join(t.TempDir(), "mount"))
		req.VolumeContext[volumeContextEphemeral] = "false"

		_, err := server.NodePublishVolume(t.Context(), req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("rejects an invalid role or owner", func(t *testing.T) {
		t.Parallel()

		server := newTestNodeServer(t, newFakeMounter())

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

		mounts := newFakeMounter()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)

		mounts.mountPoints[target+"/a/deep"] = true
		mounts.mountPoints[target+"/src"] = true

		_, err = server.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: testVolumeID, TargetPath: target})
		require.NoError(t, err)

		assert.Equal(t, []string{target + "/a/deep", target + "/src", target}, mounts.detached, "children first, deepest first")
		assert.Equal(t, []string{filepath.Join(server.stateDir, busesDir, string(testPodUID), hotmount.RoleWorkspace)}, mounts.removed)
		assert.NoDirExists(t, target)
	})

	t.Run("refuses to remove anything while a hot mount stays", func(t *testing.T) {
		t.Parallel()

		mounts := newFakeMounter()
		server := newTestNodeServer(t, mounts)
		target := filepath.Join(t.TempDir(), "mount")

		_, err := server.NodePublishVolume(t.Context(), publishRequest(target))
		require.NoError(t, err)

		mounts.mountPoints[target+"/src"] = true
		mounts.failDetach[target+"/src"] = errors.New("device or resource busy")

		_, err = server.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: testVolumeID, TargetPath: target})
		require.Error(t, err, "kubelet retries")
		assert.Empty(t, mounts.removed)
		assert.True(t, mounts.isMounted(target))
	})

	t.Run("succeeds for a volume that is not published", func(t *testing.T) {
		t.Parallel()

		server := newTestNodeServer(t, newFakeMounter())

		_, err := server.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: testVolumeID, TargetPath: filepath.Join(t.TempDir(), "mount")})
		require.NoError(t, err)
	})
}

func TestLogCalls(t *testing.T) {
	t.Parallel()

	capture := func(verbosity int) (logr.Logger, *[]string) {
		var lines []string

		return funcr.New(func(prefix, args string) {
			lines = append(lines, prefix+" "+args)
		}, funcr.Options{Verbosity: verbosity}), &lines
	}

	publish := &grpc.UnaryServerInfo{FullMethod: "/csi.v1.Node/NodePublishVolume"}
	req := &csi.NodePublishVolumeRequest{VolumeId: testVolumeID, TargetPath: "/target", Secrets: map[string]string{"token": "s3cr3t"}}

	t.Run("logs a publish with its volume and target, never its secrets", func(t *testing.T) {
		t.Parallel()

		log, lines := capture(0)

		_, err := logCalls(log)(t.Context(), req, publish, func(context.Context, any) (any, error) {
			return &csi.NodePublishVolumeResponse{}, nil
		})
		require.NoError(t, err)

		require.Len(t, *lines, 1)
		assert.Contains(t, (*lines)[0], `"volumeID"="csi-0123"`)
		assert.Contains(t, (*lines)[0], `"targetPath"="/target"`)
		assert.Contains(t, (*lines)[0], `"code"="OK"`)
		assert.NotContains(t, (*lines)[0], "s3cr3t")
	})

	t.Run("logs a failure with its code and returns the error unchanged", func(t *testing.T) {
		t.Parallel()

		log, lines := capture(0)
		failure := status.Error(codes.FailedPrecondition, "mounts remain")

		_, err := logCalls(log)(t.Context(), req, publish, func(context.Context, any) (any, error) {
			return nil, failure
		})
		require.ErrorIs(t, err, failure)

		require.Len(t, *lines, 1)
		assert.Contains(t, (*lines)[0], `"code"="FailedPrecondition"`)
	})

	t.Run("logs probes only at V(4)", func(t *testing.T) {
		t.Parallel()

		probe := &grpc.UnaryServerInfo{FullMethod: "/csi.v1.Identity/Probe"}
		handler := func(context.Context, any) (any, error) { return &csi.ProbeResponse{}, nil }

		quiet, quietLines := capture(0)
		_, err := logCalls(quiet)(t.Context(), &csi.ProbeRequest{}, probe, handler)
		require.NoError(t, err)
		assert.Empty(t, *quietLines)

		verbose, verboseLines := capture(4)
		_, err = logCalls(verbose)(t.Context(), &csi.ProbeRequest{}, probe, handler)
		require.NoError(t, err)
		assert.Len(t, *verboseLines, 1)
	})
}
