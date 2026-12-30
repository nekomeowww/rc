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

package nodestate

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	"k8s.io/apimachinery/pkg/types"
)

// AttachmentState is where an attachment is in its life cycle. rc-node
// writes the state before it changes the mount, so a restart resumes from
// the last step that may have happened.
type AttachmentState string

const (
	// StateAttaching: rc-node may have attached the mount, or not yet.
	StateAttaching AttachmentState = "Attaching"
	// StateAttached: the mount is attached below the bus.
	StateAttached AttachmentState = "Attached"
	// StateDetached: the mount is detached on the host, but the guest view
	// or a process on the node may still use its file system.
	StateDetached AttachmentState = "Detached"
)

// Attachment is one mount rc-node attached below a bus volume of a
// Workspace Pod: either the visible mount of a hot mount below
// hotmount.WorkspaceMountPath, or a Worktree root below
// hotmount.RootsMountPath. An attachment stays in the record until nothing
// on the node uses its file system any more, so the carriers that publish
// its claim stay until then.
type Attachment struct {
	// Role is hotmount.RoleWorkspace or hotmount.RoleRoots.
	Role string `json:"role"`
	// Rel is the mount point relative to the bus root.
	Rel string `json:"rel"`
	// BusTarget is the absolute host path of the bus volume.
	BusTarget string `json:"busTarget"`
	ClaimName string `json:"claimName"`
	SubPath   string `json:"subPath,omitempty"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
	// PVName is the PersistentVolume of the claim when it was attached. A
	// carrier replacement keeps the mount only when the claim still binds
	// the same volume.
	PVName     string    `json:"pvName"`
	Carrier    string    `json:"carrier"`
	CarrierUID types.UID `json:"carrierUID"`
	// Device is the device of the source file system. It is only set when
	// the source is its own file system (a CSI volume), so a holder scan
	// means something.
	Device    uint64 `json:"device,omitempty"`
	HasDevice bool   `json:"hasDevice,omitempty"`
	// DeviceRoot is the path of the volume root inside the file system of
	// Device. A directory-backed volume (hostpath, local-path, an NFS sub
	// directory) shares its file system with others, so holders count only
	// at or below it.
	DeviceRoot string `json:"deviceRoot,omitempty"`
	// Users are the signatures of the hot mounts this attachment serves.
	Users []string        `json:"users"`
	State AttachmentState `json:"state"`
}

// ContainerPath is the mount point inside the Workspace runtime container.
func (a *Attachment) ContainerPath() string {
	if a.Role == hotmount.RoleRoots {
		return hotmount.RootsMountPath + "/" + a.Rel
	}

	return hotmount.WorkspaceMountPath + "/" + a.Rel
}

// PodRecord is every attachment rc-node made in one Workspace Pod.
type PodRecord struct {
	UID         types.UID              `json:"uid"`
	Namespace   string                 `json:"namespace"`
	Name        string                 `json:"name"`
	Attachments map[string]*Attachment `json:"attachments"`
}

// NewPodRecord returns an empty record of a Pod.
func NewPodRecord(uid types.UID, namespace, name string) *PodRecord {
	return &PodRecord{
		UID:         uid,
		Namespace:   namespace,
		Name:        name,
		Attachments: make(map[string]*Attachment),
	}
}

// AttachmentKey identifies an attachment within a Pod: its bus role and
// mount point.
func AttachmentKey(role, rel string) string {
	return role + ":" + rel
}

// RecordStore keeps one PodRecord per Workspace Pod.
type RecordStore struct {
	files *jsonFiles
}

// NewRecordStore opens the Pod records below stateDir.
func NewRecordStore(stateDir string) (*RecordStore, error) {
	files, err := newJSONFiles(filepath.Join(stateDir, recordsDir))
	if err != nil {
		return nil, err
	}

	return &RecordStore{files: files}, nil
}

// Load reads every record. A file that cannot be decoded fails the load,
// because dropping it would forget mounts that are still attached.
func (s *RecordStore) Load() (map[types.UID]*PodRecord, error) {
	names, err := s.files.names()
	if err != nil {
		return nil, err
	}

	records := make(map[types.UID]*PodRecord, len(names))

	for _, name := range names {
		var record PodRecord

		_, err := s.files.read(name, &record)
		if err != nil {
			return nil, fmt.Errorf("load record: %w", err)
		}

		if record.Attachments == nil {
			record.Attachments = make(map[string]*Attachment)
		}

		records[record.UID] = &record
	}

	return records, nil
}

// Save writes the record atomically, or removes its file when the record
// has no attachments.
func (s *RecordStore) Save(record *PodRecord) error {
	if len(record.Attachments) == 0 {
		return s.Delete(record.UID)
	}

	err := s.files.write(string(record.UID), record)
	if err != nil {
		return fmt.Errorf("save record of Pod %s: %w", record.UID, err)
	}

	return nil
}

// Delete removes the record of a Pod.
func (s *RecordStore) Delete(uid types.UID) error {
	err := s.files.remove(string(uid))
	if err != nil {
		return fmt.Errorf("delete record of Pod %s: %w", uid, err)
	}

	return nil
}

// PublishedVolume is what NodeUnpublishVolume needs to find the bus
// directory of a volume: kubelet sends only the volume ID and target path.
type PublishedVolume struct {
	PodUID string `json:"podUID"`
	Role   string `json:"role"`
}

// VolumeStore keeps one PublishedVolume per CSI volume ID.
type VolumeStore struct {
	files *jsonFiles
}

// NewVolumeStore opens the volume records below stateDir.
func NewVolumeStore(stateDir string) (*VolumeStore, error) {
	files, err := newJSONFiles(filepath.Join(stateDir, volumesDir))
	if err != nil {
		return nil, err
	}

	return &VolumeStore{files: files}, nil
}

// Path returns the file of the volume volumeID.
func (s *VolumeStore) Path(volumeID string) string {
	return s.files.path(volumeID)
}

// Save records the volume volumeID atomically.
func (s *VolumeStore) Save(volumeID string, volume PublishedVolume) error {
	return s.files.write(volumeID, volume)
}

// Load reads the volume volumeID. It reports false when there is no record,
// and fails on a record that does not name a Pod UID and a bus role.
func (s *VolumeStore) Load(volumeID string) (PublishedVolume, bool, error) {
	var volume PublishedVolume

	found, err := s.files.read(volumeID, &volume)
	if err != nil || !found {
		return PublishedVolume{}, false, err
	}

	if !hostmount.IsPathComponent(volume.PodUID) || !hotmount.IsRole(volume.Role) {
		return PublishedVolume{}, false, errors.New("volume " + volumeID + " has an invalid record")
	}

	return volume, true, nil
}

// Delete removes the record of volumeID.
func (s *VolumeStore) Delete(volumeID string) error {
	return s.files.remove(volumeID)
}

// BusLock orders the CSI node service against the hot-mount reconciler. A
// publish or unpublish of a bus never runs while the reconciler checks a
// bus and attaches or detaches below it, so an attach never races the
// unpublish of its bus. The reconciler holds it only for those steps, never
// across an API call or a CRI exec, because kubelet waits on the CSI calls.
type BusLock struct {
	sync.Mutex
}
