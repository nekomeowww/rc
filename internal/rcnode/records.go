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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	"github.com/nekomeowww/rc/internal/common/hotmount"
)

// attachmentState is where an attachment is in its life cycle. rc-node
// writes the state before it changes the mount, so a restart resumes from
// the last step that may have happened.
type attachmentState string

const (
	// stateAttaching: rc-node may have attached the mount, or not yet.
	stateAttaching attachmentState = "Attaching"
	// stateAttached: the mount is attached below the bus.
	stateAttached attachmentState = "Attached"
	// stateDetached: the mount is detached on the host, but the guest view
	// or a process on the node may still use its file system.
	stateDetached attachmentState = "Detached"
)

// attachment is one mount rc-node attached below a bus volume of a
// Workspace Pod: either the visible mount of a hot mount below
// hotmount.WorkspaceMountPath, or a Worktree root below
// hotmount.RootsMountPath. An attachment stays in the record until nothing
// on the node uses its file system any more, so the carriers that publish
// its claim stay until then.
type attachment struct {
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
	State attachmentState `json:"state"`
}

// containerPath is the mount point inside the Workspace runtime container.
func (a *attachment) containerPath() string {
	if a.Role == hotmount.RoleRoots {
		return hotmount.RootsMountPath + "/" + a.Rel
	}

	return hotmount.WorkspaceMountPath + "/" + a.Rel
}

// podRecord is every attachment rc-node made in one Workspace Pod.
type podRecord struct {
	UID         types.UID              `json:"uid"`
	Namespace   string                 `json:"namespace"`
	Name        string                 `json:"name"`
	Attachments map[string]*attachment `json:"attachments"`
}

func newPodRecord(uid types.UID, namespace, name string) *podRecord {
	return &podRecord{
		UID:         uid,
		Namespace:   namespace,
		Name:        name,
		Attachments: make(map[string]*attachment),
	}
}

// attachmentKey identifies an attachment within a Pod: its bus role and
// mount point.
func attachmentKey(role, rel string) string {
	return role + ":" + rel
}

// recordStore persists one JSON file per Workspace Pod below dir.
type recordStore struct {
	dir string
}

func newRecordStore(dir string) (*recordStore, error) {
	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		return nil, fmt.Errorf("create record directory: %w", err)
	}

	return &recordStore{dir: dir}, nil
}

// Load reads every record. A file that cannot be decoded fails the load,
// because dropping it would forget mounts that are still attached.
func (s *recordStore) Load() (map[types.UID]*podRecord, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("read record directory: %w", err)
	}

	records := make(map[types.UID]*podRecord, len(entries))

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		data, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read record %s: %w", entry.Name(), err)
		}

		var record podRecord

		err = json.Unmarshal(data, &record)
		if err != nil {
			return nil, fmt.Errorf("decode record %s: %w", entry.Name(), err)
		}

		if record.Attachments == nil {
			record.Attachments = make(map[string]*attachment)
		}

		records[record.UID] = &record
	}

	return records, nil
}

// Save writes the record atomically, or removes its file when the record
// has no attachments.
func (s *recordStore) Save(record *podRecord) error {
	if len(record.Attachments) == 0 {
		return s.Delete(record.UID)
	}

	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode record of Pod %s: %w", record.UID, err)
	}

	tmp, err := os.CreateTemp(s.dir, "."+string(record.UID)+"-*")
	if err != nil {
		return fmt.Errorf("create record of Pod %s: %w", record.UID, err)
	}

	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}

	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}

	if err == nil {
		err = os.Rename(tmp.Name(), s.path(record.UID))
	}

	if err != nil {
		_ = os.Remove(tmp.Name())

		return fmt.Errorf("write record of Pod %s: %w", record.UID, err)
	}

	return nil
}

// Delete removes the record of a Pod.
func (s *recordStore) Delete(uid types.UID) error {
	err := os.Remove(s.path(uid))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove record of Pod %s: %w", uid, err)
	}

	return nil
}

func (s *recordStore) path(uid types.UID) string {
	return filepath.Join(s.dir, string(uid)+".json")
}
