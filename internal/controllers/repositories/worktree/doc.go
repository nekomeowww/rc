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
// Package worktreectrl reconciles Worktree: one independent child volume
// cloned from its Repository's parent volume, the isolated Git checkout in
// it, and the hold set mirror that tells which Workspaces and WorktreeExecs
// use it.
//
// Start reading at the phase table in controller.go. Each reconcile runs the
// phases from top to bottom.
//
// A new Worktree clones its child volume from the Repository, then a
// bootstrap Job checks out Git in it. Pods that mount the volume get a
// label, and status.usedBy mirrors the hold set. On delete, the finalizer
// closes the hold set and waits until no holder, Workspace mount, Pod, or
// pending clone still uses the child volume. The hold set is the record of
// who may use the volume now (see "Hold Set" in docs/TERMS_AND_CONCEPTS.md).
//
// Files are named by mechanism, then part. The standard files are:
//
//   - controller.go: the reconciler, conditions, phase table, and setup
//   - pass.go: the state one pass shares between phases
//   - watches.go: watch mappers
//   - finalizer.go: the finalizer
//
// The mechanism files and the phases they hold:
//
//   - holdset_sweep.go: SweepHolders
//   - holdset_usage.go: InUse
//   - storage_volume.go: VolumeReady
//   - storage_clone.go: the clone reservation on the Repository
//   - storage_pod_labels.go: LabelPods
//   - storage_cleanup.go: deletion waits shared by VolumeReady and the
//     finalizer
//   - checkout_job.go: CheckoutReady and ExpireBootstrapJob
package worktreectrl
