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

// Package hotmount is the wire contract between rc-manager and rc-node for
// Worktree hot mounts (ADR 0018): the CSI driver and bus volume names, the
// desired-mount annotation the manager writes on a Workspace Pod, the
// per-mount Pod conditions rc-node writes back, and the carrier Pod release
// handshake. It holds types, constants, and pure encode, decode, and
// validation only.
package hotmount

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/exp/collection/set"

	rcmetadata "github.com/nekomeowww/rc/apis/kubernetes/metadata"
)

// DriverName is the CSI driver of the hot-mount bus. rc-node registers it
// with kubelet, and its CSIDriver object allows only Ephemeral volumes with
// podInfoOnMount.
const DriverName = "hotmounts.workspaces.rc.ayaka.io"

// The two bus volumes of a Linux Workspace Pod. Both are inline CSI volumes
// of DriverName mounted with HostToContainer propagation. WorkspaceVolume
// receives the visible mounts below WorkspaceMountPath; RootsVolume
// receives the Worktree roots of mounts with a SubPath below RootsMountPath,
// so Git metadata outside the visible sub path stays reachable.
const (
	WorkspaceVolume    = "hot-worktrees"
	WorkspaceMountPath = "/workspace"
	RootsVolume        = "hot-worktree-roots"
	RootsMountPath     = "/mnt/rc/worktrees"
)

// Volume attributes of a bus volume, rendered by the manager into the
// inline CSI volume source and read by rc-node in NodePublishVolume.
const (
	// AttributeRole is RoleWorkspace or RoleRoots.
	AttributeRole = "role"
	// AttributeUID and AttributeGID own the bus root, so the Workspace user
	// can write directly below WorkspaceMountPath.
	AttributeUID = "uid"
	AttributeGID = "gid"

	RoleWorkspace = "workspace"
	RoleRoots     = "roots"
)

// IsRole reports whether role is RoleWorkspace or RoleRoots.
func IsRole(role string) bool {
	return role == RoleWorkspace || role == RoleRoots
}

// ParseOwner reads AttributeUID and AttributeGID from the volume attributes
// of a bus volume.
func ParseOwner(attributes map[string]string) (int, int, error) {
	uid, err := parseID(attributes, AttributeUID)
	if err != nil {
		return 0, 0, err
	}

	gid, err := parseID(attributes, AttributeGID)
	if err != nil {
		return 0, 0, err
	}

	return uid, gid, nil
}

func parseID(attributes map[string]string, key string) (int, error) {
	id, err := strconv.ParseUint(attributes[key], 10, 31)
	if err != nil {
		return 0, errors.New("missing or invalid " + key + " volume attribute")
	}

	return int(id), nil
}

// DesiredAnnotation holds the JSON-encoded Desired state on the Workspace
// runtime Pod. The manager writes it; rc-node only reads it.
const DesiredAnnotation = rcmetadata.AnnotationHotMounts

// CarrierLabel marks carrier Pods; its value is CarrierLabelValue.
const (
	CarrierLabel      = rcmetadata.LabelHotMountCarrier
	CarrierLabelValue = "true"
)

// The carrier release handshake. A carrier runs
// "rc-kube CarrierSubcommand --ReleaseFileFlag=<ReleaseFilePath>". On SIGTERM
// it keeps running until the release file exists or its termination grace
// period ends. rc-node creates the file once no bus on the node still uses a
// volume that only this carrier publishes, so kubelet never unstages a
// volume while a hot mount still references it.
const (
	CarrierSubcommand = "carrier"
	ReleaseFileFlag   = "release-file"
	ControlVolume     = "hot-mount-control"
	ControlMountPath  = "/run/rc/hot-mount"
	ReleaseFileName   = "release"
	ReleaseFilePath   = ControlMountPath + "/" + ReleaseFileName
	CarrierContainer  = "carrier"
)

// RevalidateSubcommand is the rc-kube subcommand rc-node runs in the
// Workspace runtime container through CRI ExecSync after it detaches a
// mount. It reads RevalidateFlagPath so Kata and gVisor drop their cached
// view of the detached mount.
const (
	RevalidateSubcommand = "revalidate-mount"
	RevalidateFlagPath   = "path"
)

// Desired is the full set of hot mounts the manager wants on one Workspace
// Pod. Mounts are sorted by Name.
type Desired struct {
	Mounts []Mount `json:"mounts"`
}

// Mount is one desired hot mount.
type Mount struct {
	// Name is the Workspace mount name and is unique within Desired.
	Name string `json:"name"`
	// Worktree names the Worktree. A mount with a SubPath also exposes the
	// Worktree root at RootsMountPath/Worktree.
	Worktree string `json:"worktree"`
	// ClaimName is the Worktree PVC. A different claim is a different mount.
	ClaimName string `json:"claimName"`
	// Path is the mount point relative to WorkspaceMountPath, clean and
	// without "..".
	Path string `json:"path"`
	// SubPath, when set, is the directory below the PVC root that becomes
	// visible at Path, clean and without "..".
	SubPath string `json:"subPath,omitempty"`
	// ReadOnly makes the visible mount read-only.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Carrier and Volume name the carrier Pod and the volume in it that
	// currently publish ClaimName. They are not part of the mount identity:
	// a carrier replacement changes them without a remount.
	Carrier string `json:"carrier"`
	Volume  string `json:"volume"`
	// Detach asks rc-node to detach and release the mount. The manager sets
	// it only while the Workspace has no active processes and removes the
	// entry once the mount condition reports ReasonReleased.
	Detach bool `json:"detach,omitempty"`
}

// Signature returns the identity of the mount: every field except Carrier,
// Volume, and Detach. rc-node remounts when the signature changes.
func (m Mount) Signature() string {
	encoded := strings.Join([]string{
		m.Name,
		m.Worktree,
		m.ClaimName,
		m.Path,
		m.SubPath,
		strconv.FormatBool(m.ReadOnly),
	}, "\x00")
	sum := sha256.Sum256([]byte(encoded))

	return hex.EncodeToString(sum[:])
}

// ConditionType returns the Workspace Pod condition type rc-node writes for
// the mount: DriverName/m-<first 16 hex digits of Signature>.
func (m Mount) ConditionType() string {
	return DriverName + "/m-" + m.Signature()[:16]
}

// IsConditionType reports whether a Pod condition type belongs to a hot
// mount, so rc-node can remove conditions of mounts no longer desired.
func IsConditionType(conditionType string) bool {
	return strings.HasPrefix(conditionType, DriverName+"/m-")
}

// Reasons of a mount condition. Only ReasonAttached has status True.
const (
	// ReasonAttaching: rc-node has not attached the mount yet, or the carrier
	// does not publish the claim yet.
	ReasonAttaching = "Attaching"
	// ReasonAttached: the mount is visible in the Workspace Pod.
	ReasonAttached = "Attached"
	// ReasonBusy: the mount is detached on the host, but a process on the
	// node still uses its file system. The message names the holders.
	ReasonBusy = "Busy"
	// ReasonReleased: the mount is detached and nothing on the node uses its
	// file system any more. The manager may drop the claim from the carrier.
	ReasonReleased = "Released"
	// ReasonFailed: rc-node could not attach the mount, for example because
	// a path component is a symlink or the file system does not support an
	// idmapped mount. The message says why; rc-node retries with backoff.
	ReasonFailed = "Failed"
)

// Encode validates d, sorts its mounts by Name, and returns the annotation
// value.
func Encode(d Desired) (string, error) {
	sorted := Desired{Mounts: slices.Clone(d.Mounts)}
	slices.SortFunc(sorted.Mounts, func(a, b Mount) int { return strings.Compare(a.Name, b.Name) })

	err := sorted.Validate()
	if err != nil {
		return "", err
	}

	encoded, err := json.Marshal(sorted)
	if err != nil {
		return "", fmt.Errorf("encode hot mounts: %w", err)
	}

	return string(encoded), nil
}

// Decode parses and validates an annotation value. An empty value is an
// empty Desired.
func Decode(value string) (Desired, error) {
	var d Desired
	if value == "" {
		return d, nil
	}

	err := json.Unmarshal([]byte(value), &d)
	if err != nil {
		return Desired{}, fmt.Errorf("decode hot mounts: %w", err)
	}

	err = d.Validate()
	if err != nil {
		return Desired{}, err
	}

	return d, nil
}

// Validate checks names, paths, and overlaps. rc-node must still resolve
// every path without following symlinks; Validate only rejects malformed
// input.
func (d Desired) Validate() error {
	names := set.Of[string]()

	for index, mount := range d.Mounts {
		if mount.Name == "" || mount.Worktree == "" || mount.ClaimName == "" || mount.Carrier == "" || mount.Volume == "" {
			return errors.New("hot mount " + strconv.Itoa(index) + " misses a name, worktree, claim, carrier, or volume")
		}

		if names.Contains(mount.Name) {
			return errors.New("hot mount " + mount.Name + " is listed twice")
		}

		names.Insert(mount.Name)

		if !isRelativeClean(mount.Path) {
			return errors.New("hot mount " + mount.Name + " has an invalid path " + strconv.Quote(mount.Path))
		}

		if mount.SubPath != "" && !isRelativeClean(mount.SubPath) {
			return errors.New("hot mount " + mount.Name + " has an invalid sub path " + strconv.Quote(mount.SubPath))
		}

		if strings.Contains(mount.Worktree, "/") || mount.Worktree == "." || mount.Worktree == ".." {
			return errors.New("hot mount " + mount.Name + " has an invalid worktree name")
		}

		for _, other := range d.Mounts[:index] {
			if mount.Path == other.Path || strings.HasPrefix(mount.Path, other.Path+"/") || strings.HasPrefix(other.Path, mount.Path+"/") {
				return errors.New("hot mount paths " + mount.Path + " and " + other.Path + " overlap")
			}
		}
	}

	return nil
}

func isRelativeClean(p string) bool {
	return p != "" && p != "." && !path.IsAbs(p) && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}
