---
status: accepted
---

# ADR 0015: Keep resource decisions visible in controller entry points

The [Workspace refactor spec](../ai/references/workspaces/2026-12-19-workspace-reconcile-spec.md)
records the original scope and behavior. Moving queries alone left readers
tracing private calls to discover Pod deletion, PVC creation and Status writes.
This decision extends the design to both controller families. It describes the
target architecture during migration.

## Decision

Workspace selects running, suspension or deletion explicitly. Keep common
observations and recovery visible at dispatch. Each selected branch owns its
decisions through its return. WorkspaceWarmPool, WorkspaceExec,
WorkspaceEnvironment, both retention controllers, Repository, RepositorySync,
RepositoryExec, Worktree and WorktreeExec each have one business entry point.
Keep required framework callbacks such as finalizers. Show cleanup directly in
the callback. Do not delegate branch decisions to nested reconciliation steps.

- Keep simple comparisons, fallbacks and assignments local. Call configuration
  validation explicitly and reuse one configuration snapshot per pass.
- Queries own selection, identity checks and cache versus live reads. Models
  derive values from explicit inputs without I/O. A resource operation may
  protect a single write with identity and concurrency checks. The caller
  decides when to write, wait, retry or stop.
- Show each affected object, including Status, and the order of writes at the
  branch. Preserve durable checkpoints, ownership, live absence checks and
  recovery after partial success. Preserve reconcilex return semantics.
- Retire `ResolvedWorkspace` and its name from code and tests. Migrate
  consumers incrementally while keeping each change buildable. Use local
  results and immutable inputs tailored to real consumers. A renamed mutable
  aggregate, a callback chain or an action interpreter would hide the same
  decisions.

## Decisions across reconciliations

For each persisted field, identify its writer, the next reader and what that
reader may conclude. A pinned Environment revision records a Workspace choice.
Worktree usage reports what was observed. An empty usage list cannot authorize
release of a writer. Confirm consumer absence through a live read and verify
identity before mutation. Keep these distinctions visible at the decision.

Reuse existing fields and ownership evidence. Avoid copying child status
wholesale. If two interrupted histories leave indistinguishable observations
but require different actions, document the reproducer and propose a separate
CRD change. Include the identity, lifetime and recovery rule of any new record.

For WarmPool adoption, show the Pod update, PVC transfer and Workspace Status
write in order. Lose each response independently and reconcile again. Recover
the same objects without adopting a replacement by name or creating a second
runtime. This example imposes no prerequisite on unrelated controllers.

## Status on a missing ConfigMap

When a missing ConfigMap rejects a Workspace before DataPlane evaluation,
publish the rejection in Ready for the processed generation and explicitly
clear the published DataPlane reference. Clearing the reference does not
delete the Secret or guarantee revocation of all access.

Change Outdated separately from structural work. When comparison is incomplete,
preserve the previous condition including its observed generation and transition
time. Leave an absent condition absent. Publish a conclusive higher-priority
result when available, respecting EnvironmentAdvanced, ImageChangePending and
ManagerConfigChanged in that order. Publish Current only after completing the
applicable comparisons. Keep the Workspace observed generation distinct from
that of a preserved condition.

## Consequences

Longer branches are acceptable. A reviewer must be able to identify inputs,
guards, affected objects, committed fields and the next trigger without opening
private orchestration functions. Exercise interrupted writes and repeated
reconciliation through public entry points. Use envtest for API semantics
and a dedicated isolated Kind cluster for end-to-end acceptance.
