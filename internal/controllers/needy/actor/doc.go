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
// Package actorctrl reconciles Actors: one needy run per Actor, on an
// ephemeral actor runner Pod, with commands routed to executor Workspaces or
// per-Actor bridge Pods. See ADR 0013.
//
// Start reading at the condition set and the phase table in controller.go.
// Each reconcile runs the phases from top to bottom.
//
// An Actor waits for the namespace's needy daemon, then gets its executors
// ready: it takes an executor-use lease on each executor Workspace and
// creates its bridge Pods. It then starts the runner Pod, creates the run in the daemon,
// and follows the run until it ends or reaches a deadline. An ended Actor
// releases what it still holds and is deleted after spec.deleteAfterCompleted.
// An executor-use lease is a short reservation that keeps an executor
// Workspace awake while the Actor uses it (see "Executor-use lease" in
// docs/TERMS_AND_CONCEPTS.md).
//
// Files are named by mechanism, then part. The standard files are:
//
//   - controller.go: the reconciler, conditions, phase table, and setup
//   - pass.go: the state one pass shares between phases
//   - watches.go: field indexes, watch mappers, and predicates
//   - finalizer.go: the CleanUp phase and the finalizer
//
// The mechanism files and the phases they hold:
//
//   - daemon_deployment.go: DaemonReady
//   - executor_workspaces.go: ExecutorsReady
//   - executor_leases.go: the executor-use leases ExecutorsReady takes
//   - runner_pod.go: RunnerReady
//   - run_create.go: RunCreated
//   - run_follow.go: Running
package actorctrl
