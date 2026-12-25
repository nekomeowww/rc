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
// Package environmentctrl reconciles WorkspaceEnvironments: their revisions,
// builds, commits, draft editor, and history retention.
//
// Start reading at the condition set and the phase table in controller.go.
// Each reconcile runs the phases from top to bottom.
//
// An Environment with an Environment Spec is built first: a build Pod
// replays the spec and the result becomes a revision. The current revision
// lives on the current PVC, which Workspaces clone. A user edits the draft
// PVC in an editor Pod; a commit promotes the draft into a new revision. The
// editor stops after it has been idle for spec.editorIdleTimeout, and old
// unpinned revisions are pruned. The idle clock is the time the last process
// in the editor finished.
//
// Files are named by mechanism, then part. The standard files are:
//
//   - controller.go: the reconciler, conditions, phase table, and setup
//   - pass.go: the state one pass shares between phases
//   - watches.go: field indexes, watch mappers, and predicates
//
// The mechanism files and the phases they hold:
//
//   - runtime_platform.go: RuntimeResolved
//   - build_envspec.go: Built
//   - revision_commit.go: Committed
//   - revision_current.go: RevisionReady
//   - revision_system_changes.go: SystemChangesNeedImage
//   - revision_prune.go: PruneRevisions
//   - storage_current.go: StorageReady
//   - storage_resize.go: ResizeStorage
//   - editor_draft.go: DraftReady
//   - editor_resize.go: ResizeEditor
//   - editor_idle_clock.go: ExecutionClock
//   - editor_idle_stop.go: StopIdleEditor
//   - exec_history.go: PruneHistory
//
// See "Workspace Environment" and the terms after it in
// docs/TERMS_AND_CONCEPTS.md.
package environmentctrl
