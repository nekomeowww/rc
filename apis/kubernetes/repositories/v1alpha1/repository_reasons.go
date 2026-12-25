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

// RepositoryStorageReason is a reason of the StorageReady condition of a
// Repository. Ready copies it while StorageReady is not True.
type RepositoryStorageReason string

// Reasons of the StorageReady condition.
const (
	// RepositoryStorageReasonPending means the controller has not reconciled
	// the parent volume for the current generation.
	RepositoryStorageReasonPending RepositoryStorageReason = "Pending"
	// RepositoryStorageReasonProvisioning means the parent volume is being
	// created or bound.
	RepositoryStorageReasonProvisioning RepositoryStorageReason = "Provisioning"
	// RepositoryStorageReasonInitializing means the bootstrap checkout runs.
	RepositoryStorageReasonInitializing RepositoryStorageReason = "Initializing"
	// RepositoryStorageReasonExpanding means the parent volume is growing to
	// the requested size.
	RepositoryStorageReasonExpanding RepositoryStorageReason = "Expanding"
	// RepositoryStorageReasonRepositoryReady means the parent volume holds the
	// checkout of the current spec.
	RepositoryStorageReasonRepositoryReady RepositoryStorageReason = "RepositoryReady"
	// RepositoryStorageReasonVolumeClaimTerminating means an earlier parent
	// PersistentVolumeClaim with the same name is still being deleted.
	RepositoryStorageReasonVolumeClaimTerminating RepositoryStorageReason = "VolumeClaimTerminating"
	// RepositoryStorageReasonVolumeClaimConflict means a PersistentVolumeClaim
	// with the parent volume's name belongs to something else.
	RepositoryStorageReasonVolumeClaimConflict RepositoryStorageReason = "VolumeClaimConflict"
	// RepositoryStorageReasonStorageClassChangeUnsupported means the spec
	// changed the storage class of an existing parent volume.
	RepositoryStorageReasonStorageClassChangeUnsupported RepositoryStorageReason = "StorageClassChangeUnsupported"
	// RepositoryStorageReasonVolumeShrinkUnsupported means the spec asks for a
	// smaller parent volume.
	RepositoryStorageReasonVolumeShrinkUnsupported RepositoryStorageReason = "VolumeShrinkUnsupported"
	// RepositoryStorageReasonCredentialNotFound means the referenced
	// Credential does not exist.
	RepositoryStorageReasonCredentialNotFound RepositoryStorageReason = "CredentialNotFound"
	// RepositoryStorageReasonBootstrapFailed means the bootstrap checkout of
	// the current generation failed.
	RepositoryStorageReasonBootstrapFailed RepositoryStorageReason = "BootstrapFailed"
	// RepositoryStorageReasonBootstrapJobConflict means a Job with the
	// bootstrap Job's name belongs to something else.
	RepositoryStorageReasonBootstrapJobConflict RepositoryStorageReason = "BootstrapJobConflict"
	// RepositoryStorageReasonSyncRunning means a RepositorySync is resetting
	// the parent volume.
	RepositoryStorageReasonSyncRunning RepositoryStorageReason = "SyncRunning"
	// RepositoryStorageReasonSyncFailed means the last RepositorySync failed
	// and left the parent volume partly reset.
	RepositoryStorageReasonSyncFailed RepositoryStorageReason = "SyncFailed"
)

// BlocksSync reports whether a StorageReady=False condition with reason r
// stays false until the Repository spec or its cluster state changes, so a
// new RepositorySync cannot run. SyncFailed does not block a sync: a new
// sync retries the reset that failed.
func (r RepositoryStorageReason) BlocksSync() bool {
	switch r {
	case RepositoryStorageReasonVolumeClaimConflict,
		RepositoryStorageReasonStorageClassChangeUnsupported,
		RepositoryStorageReasonVolumeShrinkUnsupported,
		RepositoryStorageReasonCredentialNotFound,
		RepositoryStorageReasonBootstrapFailed,
		RepositoryStorageReasonBootstrapJobConflict:
		return true
	default:
		return false
	}
}

// BlocksConsumers reports whether a StorageReady=False condition with reason
// r waits for a user action, so a Worktree or exec that needs the parent
// volume fails fast instead of waiting. It is BlocksSync plus SyncFailed: a
// failed sync left the volume partly reset, and only a new sync, which the
// user starts, makes it usable again. Other False reasons describe
// provisioning, bootstrap, sync, or expansion in progress.
func (r RepositoryStorageReason) BlocksConsumers() bool {
	return r.BlocksSync() || r == RepositoryStorageReasonSyncFailed
}
