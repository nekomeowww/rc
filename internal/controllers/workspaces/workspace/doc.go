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

// Package workspacectrl implements the Workspace Kubernetes controller: Home
// storage, the runtime Pod, Worktree mounts, and the retention policy that
// suspends and deletes idle Workspaces.
//
// Each reconcile runs the phase table in controller.go from top to bottom.
// Each phase owns one status condition or one piece of housekeeping, and a
// phase waits until the conditions it needs are healthy.
//
// A new Workspace resolves its runtime, gets its dependencies ready, adopts a
// warm pool Pod or provisions a Home PVC, starts the runtime Pod, and then
// mounts its Worktrees. Suspend stops the runtime Pod and archives the Home.
// Wake restores the Home from the archive and starts a new Pod. Delete runs
// the finalizer, which stops executions, mounts, and the Pod before it
// releases the Worktree mount reservations.
//
// The idle clock is the time the last execution finished; retention uses it
// to decide when an idle Workspace is suspended or deleted. An executor-use
// lease is a short reservation an Actor holds on an executor Workspace, so
// the Workspace stays awake while the Actor uses it (see "Executor-use
// lease" in docs/TERMS_AND_CONCEPTS.md).
//
// Files are named by mechanism, then part. The standard files are:
//
//   - controller.go: the reconciler, conditions, phase table, and setup
//   - pass.go: the state one pass shares between phases
//   - watches.go: field indexes, watch mappers, and predicates
//   - metrics.go: lifecycle metrics
//   - finalizer.go: deletion cleanup
//
// The mechanism files and the phases they hold:
//
//   - runtime_definition.go: RuntimeResolved
//   - runtime_dependencies.go: DependenciesReady
//   - runtime_warm_pool.go: ClaimWarmPod
//   - runtime_pod.go: RuntimeReady and RecoverTerminalRuntime
//   - runtime_resize.go: ResourcesResizing
//   - runtime_update.go: Outdated
//   - storage_home.go: StorageReady
//   - storage_resize.go: StorageResizing
//   - mount_worktrees.go: MountsReady
//   - suspend_archive.go: Suspended
//   - retention_policy.go: Retention
//   - retention_idle_clock.go: IdleClock
//   - exec_history.go: HistoryPruning
//   - needy_leases.go: ExecutorUseLeases
package workspacectrl
