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

package v1alpha1

// WorkspaceReason is a reason of a Workspace condition that clients read.
// Ready copies the reason of the first counted condition that is not
// healthy, so one type serves every condition: a reason set on StorageReady
// or Suspended is read on Ready.
//
// TODO: the other Workspace reasons are still untyped constants in
// internal/objects/workspaces; move one here when a client outside the
// controllers reads it.
type WorkspaceReason string

// Reasons of StorageReady while the Workspace waits for its volumes.
const (
	// WorkspaceReasonDockerVolumeProvisioning means the Docker data PVC is
	// provisioning, or an earlier ephemeral one is still terminating.
	WorkspaceReasonDockerVolumeProvisioning WorkspaceReason = "DockerVolumeProvisioning"
	// WorkspaceReasonRestoring means the home volume is being restored from
	// an archive.
	WorkspaceReasonRestoring WorkspaceReason = "Restoring"
	// WorkspaceReasonVolumeSnapshotFallback means a home volume restored from
	// a VolumeSnapshot failed, and the Workspace falls back to another
	// restore once that volume is gone.
	WorkspaceReasonVolumeSnapshotFallback WorkspaceReason = "VolumeSnapshotFallback"
	// WorkspaceReasonSnapshotUnavailable means the snapshot to restore the
	// home volume from is not ready yet.
	WorkspaceReasonSnapshotUnavailable WorkspaceReason = "SnapshotUnavailable"
	// WorkspaceReasonRestoreConflict means the home PVC does not match the
	// snapshot the Workspace restores from.
	WorkspaceReasonRestoreConflict WorkspaceReason = "RestoreConflict"
)

// Reasons of a Workspace that suspends.
const (
	// WorkspaceReasonActiveProcesses means the Workspace cannot suspend while
	// processes are active in it.
	WorkspaceReasonActiveProcesses WorkspaceReason = "ActiveProcesses"
	// WorkspaceReasonArchiving means the suspended Workspace's home volume is
	// being archived.
	WorkspaceReasonArchiving WorkspaceReason = "Archiving"
	// WorkspaceReasonArchiveFailed means the last archive attempt failed and
	// waits to be retried.
	WorkspaceReasonArchiveFailed WorkspaceReason = "ArchiveFailed"
	// WorkspaceReasonArchiveConfigInvalid means the archive configuration
	// cannot be used.
	WorkspaceReasonArchiveConfigInvalid WorkspaceReason = "ArchiveConfigInvalid"
)
