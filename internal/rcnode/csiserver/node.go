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
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/safemount"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Volume context keys kubelet adds for a CSIDriver with podInfoOnMount.
//
// Source: https://github.com/kubernetes/kubernetes/blob/v1.34.0/pkg/volume/csi/csi_util.go#L208-L217
// Reference: https://kubernetes-csi.github.io/docs/pod-info.html
const (
	volumeContextPodName      = "csi.storage.k8s.io/pod.name"
	volumeContextPodNamespace = "csi.storage.k8s.io/pod.namespace"
	volumeContextPodUID       = "csi.storage.k8s.io/pod.uid"
	volumeContextEphemeral    = "csi.storage.k8s.io/ephemeral"
)

// nodeServer is the CSI Node service of the bus driver. It publishes the
// two bus volumes of a Workspace Pod and, on unpublish, takes every hot
// mount out of the bus before it removes anything (ADR 0018 "The bus is a
// CSI volume, not an emptyDir").
type nodeServer struct {
	csi.UnimplementedNodeServer

	nodeName string
	// busesDir holds one directory per Pod with one bus directory per role.
	busesDir string
	mounts   hostmount.Mounter
	volumes  *nodestate.VolumeStore
	// busLock serializes bus publishing with the reconciler's attaches and
	// detaches, so an attach never races an unpublish of the same bus.
	busLock *nodestate.BusLock
}

func (s *nodeServer) NodeGetInfo(context.Context, *csi.NodeGetInfoRequest) (*csi.NodeGetInfoResponse, error) {
	return &csi.NodeGetInfoResponse{NodeId: s.nodeName}, nil
}

// NodeGetCapabilities reports no capabilities beyond the defaults: bus
// volumes are not staged, expanded, or measured.
func (s *nodeServer) NodeGetCapabilities(context.Context, *csi.NodeGetCapabilitiesRequest) (*csi.NodeGetCapabilitiesResponse, error) {
	return &csi.NodeGetCapabilitiesResponse{}, nil
}

// NodePublishVolume creates <state-dir>/buses/<pod-uid>/<role>, owned by the
// uid and gid volume attributes, and bind-mounts it at the target path.
// Publishing a target that is already a mount point succeeds.
func (s *nodeServer) NodePublishVolume(_ context.Context, req *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	bus, err := parsePublishRequest(req)
	if err != nil {
		return nil, grpcError(codes.InvalidArgument, err)
	}

	s.busLock.Lock()
	defer s.busLock.Unlock()

	mounted, err := hostmount.IsMountPoint(s.mounts, req.GetTargetPath())
	if err != nil {
		return nil, grpcError(codes.Internal, err)
	}

	if mounted {
		return &csi.NodePublishVolumeResponse{}, nil
	}

	err = s.volumes.Save(req.GetVolumeId(), nodestate.PublishedVolume{PodUID: bus.podUID, Role: bus.role})
	if err != nil {
		return nil, grpcError(codes.Internal, err)
	}

	err = s.publish(bus, req.GetTargetPath())
	if err != nil {
		// NOTICE: kubelet treats a final error such as Internal as "not
		// mounted" and never calls NodeUnpublishVolume for it, so a failed
		// publish removes what it created. publish attaches last, so nothing
		// is mounted at the target here.
		// Source: https://github.com/kubernetes/kubernetes/blob/v1.34.0/pkg/volume/csi/csi_mounter.go#L308-L316
		// Source: https://github.com/kubernetes/kubernetes/blob/v1.34.0/pkg/volume/csi/csi_client.go#L711-L733
		return nil, grpcError(codes.Internal, errors.Join(err, s.rollBackPublish(req.GetVolumeId(), bus)))
	}

	return &csi.NodePublishVolumeResponse{}, nil
}

// NodeUnpublishVolume detaches every mount below the target, then the
// target, then removes the bus directory without crossing a mount point.
// When a mount stays, it returns an error before removing anything, and
// kubelet retries.
func (s *nodeServer) NodeUnpublishVolume(_ context.Context, req *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	target := req.GetTargetPath()
	if !hostmount.IsPathComponent(req.GetVolumeId()) || !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return nil, grpcError(codes.InvalidArgument, errors.New("invalid volume ID or target path"))
	}

	s.busLock.Lock()
	defer s.busLock.Unlock()

	err := detachBus(s.mounts, target)
	if err != nil {
		return nil, grpcError(codes.FailedPrecondition, err)
	}

	volume, found, err := s.volumes.Load(req.GetVolumeId())
	if err != nil {
		return nil, grpcError(codes.Internal, err)
	}

	if found {
		err = s.removeBusDirectory(volume)
		if err != nil {
			return nil, grpcError(codes.FailedPrecondition, err)
		}
	}

	err = os.Remove(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, grpcError(codes.Internal, fmt.Errorf("remove target directory: %w", err))
	}

	err = s.volumes.Delete(req.GetVolumeId())
	if err != nil {
		return nil, grpcError(codes.Internal, err)
	}

	return &csi.NodeUnpublishVolumeResponse{}, nil
}

// rollBackPublish removes the bus directory and the volume record of a
// publish that failed.
func (s *nodeServer) rollBackPublish(volumeID string, bus publishBus) error {
	err := s.removeBusDirectory(nodestate.PublishedVolume{PodUID: bus.podUID, Role: bus.role})
	if err != nil {
		return err
	}

	return s.volumes.Delete(volumeID)
}

// publishBus is a validated NodePublishVolume request.
type publishBus struct {
	podUID string
	role   string
	uid    int
	gid    int
}

func parsePublishRequest(req *csi.NodePublishVolumeRequest) (publishBus, error) {
	attributes := req.GetVolumeContext()

	if attributes[volumeContextEphemeral] != "true" {
		return publishBus{}, errors.New("only inline ephemeral volumes are supported")
	}

	if req.GetVolumeCapability().GetMount() == nil {
		return publishBus{}, errors.New("only mount volumes are supported")
	}

	target := req.GetTargetPath()
	if !hostmount.IsPathComponent(req.GetVolumeId()) || !filepath.IsAbs(target) || filepath.Clean(target) != target {
		return publishBus{}, errors.New("invalid volume ID or target path")
	}

	bus := publishBus{
		podUID: attributes[volumeContextPodUID],
		role:   attributes[hotmount.AttributeRole],
	}

	if !hostmount.IsPathComponent(bus.podUID) {
		return publishBus{}, errors.New("missing or invalid " + volumeContextPodUID)
	}

	if !hotmount.IsRole(bus.role) {
		return publishBus{}, errors.New("invalid " + hotmount.AttributeRole + " " + strconv.Quote(bus.role))
	}

	var err error

	bus.uid, bus.gid, err = hotmount.ParseOwner(attributes)
	if err != nil {
		return publishBus{}, err
	}

	// NOTICE: req.Readonly is ignored on purpose. Under Kata a read-only bus
	// makes every hot mount below it read-only, so the bus is always
	// writable and read-only mounts are made read-only on the host
	// (ADR 0018 "Mounting").
	return bus, nil
}

// grpcError carries the gRPC code kubelet acts on, such as retrying an
// unpublish that left a mount behind.
func grpcError(code codes.Code, err error) error {
	return status.Error(code, err.Error()) //nolint:wrapcheck // a gRPC status is the wire form of the error
}

func (s *nodeServer) publish(bus publishBus, target string) error {
	err := os.MkdirAll(s.busesDir, 0o700)
	if err != nil {
		return fmt.Errorf("create bus directories: %w", err)
	}

	busesRoot, err := s.mounts.OpenRoot(s.busesDir)
	if err != nil {
		return fmt.Errorf("open bus directories: %w", err)
	}
	defer func() { _ = busesRoot.Close() }()

	podDir, err := busesRoot.MkdirAllBeneath(bus.podUID, 0o700, 0, 0)
	if err != nil {
		return fmt.Errorf("create bus directory of Pod %s: %w", bus.podUID, err)
	}
	defer func() { _ = podDir.Close() }()

	roleDir, err := podDir.MkdirAllBeneath(bus.role, 0o755, bus.uid, bus.gid)
	if err != nil {
		return fmt.Errorf("create %s bus directory of Pod %s: %w", bus.role, bus.podUID, err)
	}
	defer func() { _ = roleDir.Close() }()

	// NOTICE: the target path belongs to kubelet, which creates its parent;
	// the CSI driver creates the target directory itself.
	err = os.MkdirAll(target, 0o750)
	if err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}

	targetDir, err := s.mounts.OpenRoot(target)
	if err != nil {
		return fmt.Errorf("open target directory: %w", err)
	}
	defer func() { _ = targetDir.Close() }()

	tree, err := s.mounts.CloneTree(roleDir)
	if err != nil {
		return fmt.Errorf("clone bus directory: %w", err)
	}
	defer func() { _ = tree.Close() }()

	err = tree.AttachTo(targetDir)
	if err != nil {
		return fmt.Errorf("attach bus directory at target: %w", err)
	}

	return nil
}

// detachBus detaches every mount below target, deepest first, then target
// itself, and fails when any of them is still in the mount table.
func detachBus(mounts hostmount.Mounter, target string) error {
	points, err := mounts.MountPoints(target)
	if err != nil {
		return fmt.Errorf("read mount table: %w", err)
	}

	children := slices.DeleteFunc(slices.Clone(points), func(p string) bool { return p == target })
	if len(children) > 0 {
		err = detachChildren(mounts, target, children)
		if err != nil {
			return err
		}
	}

	if slices.Contains(points, target) {
		parent, err := mounts.OpenRoot(filepath.Dir(target))
		if err != nil {
			return fmt.Errorf("open target parent: %w", err)
		}

		err = parent.DetachBeneath(filepath.Base(target))
		_ = parent.Close()

		if err != nil && !errors.Is(err, safemount.ErrNotMountPoint) {
			return fmt.Errorf("detach bus volume: %w", err)
		}
	}

	remaining, err := mounts.MountPoints(target)
	if err != nil {
		return fmt.Errorf("read mount table: %w", err)
	}

	if len(remaining) > 0 {
		return errors.New("mounts remain below the bus volume: " + strings.Join(remaining, ", "))
	}

	return nil
}

func detachChildren(mounts hostmount.Mounter, target string, children []string) error {
	// Deepest first, so a parent mount is never detached under a child.
	slices.SortFunc(children, func(a, b string) int {
		return strings.Count(b, "/") - strings.Count(a, "/")
	})

	root, err := mounts.OpenRoot(target)
	if err != nil {
		return fmt.Errorf("open bus volume: %w", err)
	}
	defer func() { _ = root.Close() }()

	for _, child := range children {
		rel, err := filepath.Rel(target, child)
		if err != nil {
			return fmt.Errorf("resolve mount %s below the bus volume: %w", child, err)
		}

		err = root.DetachBeneath(rel)
		if err != nil && !errors.Is(err, safemount.ErrNotMountPoint) {
			return fmt.Errorf("detach mount %s: %w", rel, err)
		}
	}

	return nil
}

func (s *nodeServer) removeBusDirectory(volume nodestate.PublishedVolume) error {
	buses, err := s.mounts.OpenRoot(s.busesDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("open bus directories: %w", err)
	}
	defer func() { _ = buses.Close() }()

	err = buses.RemoveAllBeneath(path.Join(volume.PodUID, volume.Role))
	if err != nil {
		return fmt.Errorf("remove %s bus directory of Pod %s: %w", volume.Role, volume.PodUID, err)
	}

	// The Pod directory goes once both of its buses are gone; a remaining
	// bus keeps it.
	_ = os.Remove(filepath.Join(s.busesDir, volume.PodUID))

	return nil
}
