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

package archive

import "strings"

const (
	// Ext4BlockSnapshotPrefix prefixes Status.StorageArchive.SnapshotID for
	// ext4-block snapshots so clusters can roll out ext4-block progressively
	// with zero-loss compatibility for legacy Kopia snapshots.
	Ext4BlockSnapshotPrefix = "ext4-block:"
	// VolumeSnapshotPrefix prefixes Status.StorageArchive.SnapshotID for CSI
	// VolumeSnapshot archives so clusters can roll out VolumeSnapshot archiving
	// with zero-downtime compatibility for legacy S3 (Kopia / ext4-block) archives.
	VolumeSnapshotPrefix = "volumesnapshot:"

	maxSnapshotIDLength = 128
)

// SnapshotKind identifies which storage backend produced a SnapshotID.
type SnapshotKind string

const (
	// SnapshotKindKopia identifies a file-level Kopia snapshot.
	SnapshotKindKopia = SnapshotKind(FormatKopia)
	// SnapshotKindExt4Block identifies an ext4-block partclone+zstd snapshot.
	SnapshotKindExt4Block = SnapshotKind(FormatExt4Block)
	// SnapshotKindVolumeSnapshot identifies a CSI VolumeSnapshot.
	SnapshotKindVolumeSnapshot = SnapshotKind(FormatVolumeSnapshot)
)

// SnapshotID wraps a persisted Workspace.Status.StorageArchive.SnapshotID value
// and provides typed backend classification, extraction, and validation.
type SnapshotID string

// NewExt4BlockSnapshotID returns a SnapshotID tagged as an ext4-block snapshot.
func NewExt4BlockSnapshotID(name string) SnapshotID {
	return SnapshotID(Ext4BlockSnapshotPrefix + name)
}

// NewVolumeSnapshotID returns a SnapshotID tagged as a CSI VolumeSnapshot.
func NewVolumeSnapshotID(name string) SnapshotID {
	return SnapshotID(VolumeSnapshotPrefix + name)
}

// ParseS3SnapshotID trims whitespace from raw and returns a validated Kopia or
// ext4-block SnapshotID, rejecting empty, oversized, unsafe, or cross-backend
// VolumeSnapshot identifiers so unexpected container termination output is
// never echoed into Workspace.Status.
func ParseS3SnapshotID(raw string) (SnapshotID, bool) {
	id := SnapshotID(strings.TrimSpace(raw))
	if !id.IsValidS3() {
		return "", false
	}

	return id, true
}

// String returns the raw SnapshotID string persisted in Workspace status.
func (id SnapshotID) String() string {
	return string(id)
}

// Kind classifies the storage backend encoded by id.
func (id SnapshotID) Kind() SnapshotKind {
	switch {
	case strings.HasPrefix(string(id), Ext4BlockSnapshotPrefix):
		return SnapshotKindExt4Block
	case strings.HasPrefix(string(id), VolumeSnapshotPrefix):
		return SnapshotKindVolumeSnapshot
	default:
		return SnapshotKindKopia
	}
}

// IsExt4Block reports whether id identifies an ext4-block snapshot.
func (id SnapshotID) IsExt4Block() bool {
	return id.Kind() == SnapshotKindExt4Block
}

// IsVolumeSnapshot reports whether id identifies a CSI VolumeSnapshot.
func (id SnapshotID) IsVolumeSnapshot() bool {
	return id.Kind() == SnapshotKindVolumeSnapshot
}

// VolumeSnapshotName extracts the Kubernetes VolumeSnapshot name when id
// carries VolumeSnapshotPrefix.
func (id SnapshotID) VolumeSnapshotName() (string, bool) {
	name, ok := strings.CutPrefix(string(id), VolumeSnapshotPrefix)
	if !ok || strings.TrimSpace(name) == "" {
		return "", false
	}

	return name, true
}

// UseExt4BlockRestore reports whether restoring id onto homeBlockVolume should
// use the ext4-block restore Job.
func (id SnapshotID) UseExt4BlockRestore(homeBlockVolume bool) bool {
	return homeBlockVolume && id.IsExt4Block()
}

// IsValidS3 reports whether id is a syntactically safe S3 push-Job snapshot
// identifier (Kopia or ext4-block).
func (id SnapshotID) IsValidS3() bool {
	raw := string(id)
	if raw == "" || len(raw) > maxSnapshotIDLength {
		return false
	}

	body := strings.TrimPrefix(raw, Ext4BlockSnapshotPrefix)
	if body == "" {
		return false
	}

	for i := range len(body) {
		if !isSnapshotIDByte(body[i]) {
			return false
		}
	}

	return true
}

func isSnapshotIDByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') ||
		(ch >= 'A' && ch <= 'Z') ||
		(ch >= '0' && ch <= '9') ||
		ch == '-' ||
		ch == '_'
}
