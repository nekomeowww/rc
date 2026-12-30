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
	"path/filepath"

	"github.com/nekomeowww/rc/internal/common/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
)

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
