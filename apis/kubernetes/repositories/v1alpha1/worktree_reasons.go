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

// WorktreeReason is a reason of a Worktree condition. Ready copies the reason
// of the first of VolumeReady and CheckoutReady that is not True, so clients
// read these reasons on Ready.
type WorktreeReason string

// Reasons of the InUse condition.
const (
	// WorktreeReasonMountedByWorkspace means a Workspace holds a mount.
	WorktreeReasonMountedByWorkspace WorktreeReason = "MountedByWorkspace"
	// WorktreeReasonWriterExec means a WorktreeExec holds the Worktree writer.
	WorktreeReasonWriterExec WorktreeReason = "WriterExec"
	// WorktreeReasonPodConsumer means only a Pod outside rc's hold set uses
	// the volume.
	WorktreeReasonPodConsumer WorktreeReason = "PodConsumer"
	// WorktreeReasonIdle means nothing uses the Worktree.
	WorktreeReasonIdle WorktreeReason = "Idle"
)

// Storage failure reasons. Both VolumeReady and Ready are False with these
// reasons. Other storage-owning kinds use the same reason names on their
// storage condition (for example StorageReady).
const (
	// WorktreeReasonVolumeClaimLost means the recorded child PVC is missing.
	// The controller does not create a replacement checkout.
	WorktreeReasonVolumeClaimLost WorktreeReason = "VolumeClaimLost"
	// WorktreeReasonVolumeClaimConflict means the PVC selected for this
	// Worktree is not controlled by this Worktree incarnation.
	WorktreeReasonVolumeClaimConflict WorktreeReason = "VolumeClaimConflict"
	// WorktreeReasonVolumeClaimSpecChanged means the child volume or its
	// source no longer matches the Worktree's immutable storage.
	WorktreeReasonVolumeClaimSpecChanged WorktreeReason = "VolumeClaimSpecChanged"
	// WorktreeReasonRepositoryNotFound means the referenced Repository does
	// not exist.
	WorktreeReasonRepositoryNotFound WorktreeReason = "RepositoryNotFound"
)

// Reasons of a VolumeReady condition whose clone cannot be planned from the
// source volume.
const (
	// WorktreeReasonCloneSourceNotReady means planning waits for observable
	// source storage.
	WorktreeReasonCloneSourceNotReady WorktreeReason = "CloneSourceNotReady"
	// WorktreeReasonCloneSizeTooSmall means an explicit size cannot contain
	// the source volume.
	WorktreeReasonCloneSizeTooSmall WorktreeReason = "CloneSizeTooSmall"
	// WorktreeReasonCloneStorageInvalid means the requested storage cannot
	// host a Worktree.
	WorktreeReasonCloneStorageInvalid WorktreeReason = "CloneStorageInvalid"
)

// Failure reasons of the CheckoutReady condition.
const (
	// WorktreeReasonBootstrapFailed means the bootstrap checkout failed.
	WorktreeReasonBootstrapFailed WorktreeReason = "BootstrapFailed"
	// WorktreeReasonBootstrapJobConflict means a Job with the bootstrap Job's
	// name belongs to something else.
	WorktreeReasonBootstrapJobConflict WorktreeReason = "BootstrapJobConflict"
)

// IsTerminal reports whether a Ready=False condition with reason r stays
// False until the user recreates the Worktree or fixes what it references, so
// a client waiting for the Worktree stops. The spec is immutable, so a
// rejected clone plan or a failed checkout is never retried.
func (r WorktreeReason) IsTerminal() bool {
	switch r {
	case WorktreeReasonCloneSizeTooSmall,
		WorktreeReasonCloneStorageInvalid,
		WorktreeReasonRepositoryNotFound,
		WorktreeReasonVolumeClaimConflict,
		WorktreeReasonVolumeClaimSpecChanged,
		WorktreeReasonVolumeClaimLost,
		WorktreeReasonBootstrapFailed,
		WorktreeReasonBootstrapJobConflict:
		return true
	default:
		return false
	}
}
