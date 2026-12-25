# Reconcile and runtime redesign

Status: implemented. Every controller runs on the `reconcilex` phase tables,
and the Runner, Scope, and Session model is deleted. The durable rules live in
ADR 0017, the [reconcilex README](../../../../pkg/k8s/reconcilex/README.md),
and "Reconcile Rules" in `AGENTS.md`; read this spec as the history of the
change. Owner decisions are recorded in
[ADR 0016](../../../adr/0016-resolve-one-runtime-definition-per-workload.md)
and [ADR 0017](../../../adr/0017-reconcile-with-watches-cache-and-one-status-write.md).
Vocabulary follows [`docs/TERMS_AND_CONCEPTS.md`](../../../TERMS_AND_CONCEPTS.md).

## Problem Statement

rc is hard to read and review, even for an engineer who knows Kubernetes
operators well.

- A maintainer cannot tell when a Workspace's status changes. Status is
  written in the middle of a pass, through checkpoint callbacks that domain
  code receives, and several fields are derived from reason strings. About 60
  reasons live in 17 files.
- No file says where to start reading. One Workspace pass touches 25 to 35
  files, and state is passed between steps through hidden pass structs.
- Two controllers write the status of one Workspace. Retention runs as a
  second controller next to the Workspace controller, and the same holds for
  Environments.
- A change to a Runtime Definition cannot be reviewed by reading it. Every
  matching definition is stacked in (priority, name) order. The result is then
  merged with the Workspace by three different rules. Legacy Docker placement
  in manager config fills empty fields. A `when` expression that does not
  compile silently matches nothing. Stacking replaces `nodeSelector` and
  `tolerations` wholesale, so values are lost. Devices and Workspaces resolve
  their runtime in different ways. Nothing records which definitions applied
  or why a Workspace Pod looks the way it does.
- rc is meant to be fast and light on the API server, but it is not:
  - It polls dependencies every 2 seconds in about 70 places.
  - It reads each Worktree mount from the API server, uncached, on every pass.
    A Workspace with two writable Worktree mounts and one Repository mount
    makes 13 uncached GETs per pass, where the target is 0.
  - It watches every Secret in the cluster.
  - Its watch mappers list whole namespaces.
- There are known bugs:
  - A `VolumeSnapshotFallback` StorageReady write is dropped.
  - Invalid CEL is ignored without a trace.
  - A condition error that wraps a real failure can skip backoff.

## Solution

Every rc controller is rebuilt on one shape, and runtime resolution becomes a
small, visible compiler.

- Each object kind has one controller. Its pass is a table of phases, and
  each phase owns one condition. A maintainer reads the table to know what the
  controller does, and reads one file per condition to know how.
- Status is computed from what the pass observed and written once, at the end.
  `Ready` is derived from the other conditions and copies the first unhappy
  one's reason and message.
- A wait in one phase does not stop phases that do not depend on it.
- Waits use watches. Timed requeues exist only for real deadlines and for the
  Supervisor, which cannot be watched. Reads come from the cache. Uncached
  reads happen only right before an irreversible action.
- A Ready object with nothing to do causes no writes, no uncached reads, and
  no requeues. Tests prove this.
- Exactly one Runtime Definition applies to a workload. Conflicts with the
  workload, and Feature Gate refusals, fail resolution with a field path.
  Workspaces and Devices use the same resolver. Its result, the Resolved
  Runtime, is visible in `status.runtime`.
- Edits to the applied definition, or to a Feature Gate the Workspace Plan
  used, reach running Workspaces through the definition's update policy.
- `reconcilex` becomes the shared foundation that makes this shape the easy
  path for every future controller.

This is an in-place breaking change to `v1alpha1`, with no conversion and no
deprecation window. Legacy paths are removed.

## User Stories

### Reading and reviewing the code

1. As a maintainer, I want each controller to have one file that lists its
   conditions and its phase table, so that I know where to start reading.
2. As a maintainer, I want one file per owned condition, so that I can find
   the code that sets any condition by its name.
3. As a maintainer, I want each phase to declare the condition it owns and the
   conditions it needs, so that the order and the dependencies are visible
   without tracing calls.
4. As a maintainer, I want phases to call packages named after the object they
   model (`runtimeplan.Resolve`, `workspacepod.Render`), so that the controller
   reads as domain steps, and I want no package named `runtime` or `pod`,
   so that it never shadows the standard library, apimachinery, or a local
   variable.
5. As a maintainer, I want no packages named after a concern such as
   lifecycle or retention, so that every package name tells me what it models.
6. As a maintainer, I want domain packages to hold pure logic, so that I can
   test decisions without a controller or a cluster.
7. As a maintainer, I want status written once per pass, so that I can predict
   when status changes.
8. As a maintainer, I want domain code to never write status or receive a
   callback that does, so that side effects stay in the controller.
9. As a reviewer, I want golden fixtures of resolved Workspace Plans and
   rendered Pods, so that a change to runtime behavior shows as a diff I can
   review.
10. As a reviewer, I want every timed requeue to carry a `NOTICE:` naming its
    deadline or unwatchable system, so that I can reject a poll that hides a
    missing watch.
11. As a reviewer, I want every write-ahead status record to be an explicit,
    named step with a `NOTICE:` naming the crash it prevents, so that mid-pass
    writes stay rare and justified.
12. As a reviewer, I want the refactor delivered as one PR with many small
    commits, so that I can review and annotate it step by step.

### Status and conditions

13. As a Workspace user, I want `Ready` to copy the reason and message of the
    first condition that is not satisfied, so that I see the real cause at a
    glance.
14. As a Workspace user, I want `Ready` to be True only when the controller
    observed the current generation, so that a partial pass never shows a
    stale Ready.
15. As a Workspace user, I want a blocked phase to report that it is blocked
    on a named condition, so that I know what it waits for.
16. As a Workspace user, I want a waiting Worktree claim not to stop
    unrelated work such as retention, so that my Workspace keeps its other
    guarantees.
17. As a Workspace user, I want `status.podName` to name my Workspace Pod, so
    that the field matches the shared vocabulary.
18. As a Workspace user, I want a healthy running Pod not to be reported as
    pending while another phase waits, so that status reflects reality.
19. As an operator, I want condition polarity (whether True is good) to be
    separate from whether the condition counts toward Ready, so that negative
    conditions such as `Outdated` and `Suspended` read correctly.

### Runtime Definitions

20. As an operator, I want exactly one Runtime Definition to apply to a
    workload, chosen by highest priority, so that I can predict the result.
21. As an operator, I want fields the applied definition leaves empty to come
    only from the built-in preset of its runtime build, so that no other
    definition leaks in.
22. As an operator, I want a tie at the highest priority to fail resolution
    and name the tied definitions, so that I fix the ambiguity instead of
    relying on name order.
23. As an operator, I want `nodeSelector` keys joined, with the same key
    holding different values reported as a conflict, so that placement is
    never silently overwritten.
24. As an operator, I want tolerations joined and deduplicated, so that both
    sides keep their tolerations.
25. As an operator, I want `affinity` and `hostUsers` owned by whichever side
    sets them, with both sides setting them reported as a conflict, so that
    no side silently wins.
26. As a Workspace user, I want a conflict to set `RuntimeResolved=False` with
    the field path and both values, so that I know which setting to change.
27. As an operator, I want a RuntimeDefinition controller to compile each
    definition's `when` expression and set `Accepted` on the definition, so
    that an invalid definition is visible where I wrote it.
28. As an operator, I want `Accepted` shown as a printer column, so that
    `kubectl get runtimedefinitions` shows broken definitions.
29. As an operator, I want a definition that becomes invalid after a manager
    upgrade to be marked `Accepted=False`, so that changes to the CEL
    environment are caught.
30. As an operator, I want only accepted definitions to be candidates, so
    that one bad definition never stops Workspaces in the whole cluster.
31. As a Workspace user, I want definitions that were skipped as unaccepted
    listed in `status.runtime`, with a Warning Event, so that I can see why my
    runtime differs from what I expected.
32. As an operator, I want to set `spec.updatePolicy` on a definition to
    `ReplaceWhenIdle` (default) or `Pin`, so that I choose how edits reach
    running Workspaces.
33. As an operator, I want `ReplaceWhenIdle` to mark affected Workspaces
    `Outdated` with reason `RuntimeDefinitionAdvanced` and replace their Pod
    when they have no active processes, so that fixes reach long-lived
    Workspaces safely.
34. As an operator, I want `Pin` to mark Workspaces `Outdated` but keep their
    Pod, so that sensitive Workspaces change only when they restart for
    another reason.
35. As an operator, I want "changed" to mean the Workspace Plan fingerprint
    changed, not the rendered Pod, so that a change in rc's renderer does not
    restart every Workspace.
36. As a Workspace user, I want image changes to keep ADR 0011's rule, so that
    an image update never replaces my running Pod.
37. As an operator who used several definitions as layers, I want
    `rcctl doctor` to report ties, conflicts, and stacking before I upgrade,
    so that I can merge them first.
38. As an operator, I want legacy Docker placement in manager config removed,
    so that a Runtime Definition is the only source of placement.
39. As an operator, I want resize behavior to come only from Capabilities, not
    from RuntimeClass names, so that renaming a RuntimeClass changes nothing.

### Features and Feature Gates

40. As a Workspace user, I want to ask for a Feature with a mode (for example
    Docker, rootless or privileged), so that I state what I need.
41. As an operator, I want Feature Gates to use the same mechanism as manager
    config rollout flags, either for the whole cluster or for a selected subset
    of Workspaces, so that I roll out risky modes gradually.
42. As a Workspace user, I want a request for a mode my gate does not allow to
    fail resolution with the field path and the gate name, so that I never run
    silently with less than I asked for.
43. As an operator, I want a Feature Gate change to follow the applied
    definition's update policy, so that gates and definitions reach running
    Workspaces the same way.
44. As a Workspace user, I want a Workspace whose request a gate now refuses
    to report the refusal instead of getting a replacement Pod, so that the
    failure is visible in status.

### Resolved Runtime visibility

45. As a Workspace user, I want `status.runtime` to show the applied
    definition by name and generation, so that I know which one I got.
46. As a Workspace user, I want `status.runtime` to show the Workspace Plan
    fingerprint, so that I can tell whether two Workspaces run the same plan.
47. As a Workspace user, I want `status.runtime` to list each enabled Feature
    and its mode, so that I know what my Workspace can do.
48. As an operator, I want a Normal Event when the applied definition or the
    fingerprint changes, so that I can trace rollouts.

### Devices

49. As an operator, I want Devices to resolve their runtime through the same
    resolver as Workspaces, so that a definition behaves the same for both.
50. As an operator, I want Devices to request only the Features they need, so
    that sharing the resolver does not give them Workspace-only behavior.

### Retention

51. As a Workspace user, I want idle suspension, deletion after expiry, and
    history pruning to be phases of the Workspace pass, so that only one
    controller writes my Workspace's status.
52. As an Environment user, I want Environment retention to work the same
    way, so that every object kind follows one rule.
53. As a Workspace user, I want idle suspension to keep setting
    `spec.desiredState` to `Suspended`, so that waking a Workspace is the same
    act as resuming it.
54. As an operator, I want the Supervisor activity read to have a timeout and
    a `NOTICE:` deadline requeue, so that a slow Supervisor cannot hold the
    pass.
55. As an operator, I want retention clocks to survive manager restarts, so
    that a restart does not reset a deadline.
56. As an operator, I want deletion after expiry to read live state right
    before it deletes, so that a stale cache never deletes a Workspace that is
    in use.

### Performance and API server load

57. As a cluster operator, I want controllers to wait with watches instead of
    2-second polls, so that idle clusters cause no load.
58. As a cluster operator, I want Worktree mounts read from the cache, so that
    a Workspace with mounts makes no uncached reads in steady state.
59. As a cluster operator, I want expectations for objects a controller wrote
    itself, so that a stale cache never causes a second create or delete.
60. As a cluster operator, I want an uncached read only right before an
    irreversible action, such as confirming no Workspace Pod exists before
    creating one, so that a ReadWriteOnce volume is never mounted twice.
61. As a cluster operator, I want the Secret cache filtered by label, so that
    rc does not cache every Secret in the cluster.
62. As a cluster operator, I want watch mappers to use field indexes, so that
    one event does not list a whole namespace.
63. As a cluster operator, I want a definition or Feature Gate change to
    enqueue only the workloads that used it, so that one edit does not wake
    every Workspace.
64. As a cluster operator, I want watches the planner does not read removed,
    so that the controller does not wake for nothing.
65. As a cluster operator, I want a Ready object with nothing to do to cause
    zero writes, zero uncached reads, and no requeue other than a declared
    deadline, so that steady-state cost is zero.

### Safety

66. As an operator, I want a controller to check the owner reference before
    it uses or deletes a child it found by name, so that a PVC or Pod rc did
    not create is never mounted or deleted.
67. As an operator, I want finalizer patches to carry an optimistic lock, so
    that concurrent writers never lose a finalizer.
68. As an operator, I want finalizer cleanup ordering not to depend on cache
    freshness, so that a home volume is never deleted while a just-created Pod
    still uses it.
69. As an operator, I want a real API failure inside a condition error to
    still use backoff, so that failures are not retried in a tight loop.
70. As an operator, I want a status write conflict not to cause a second
    conflicting patch, so that conflicts resolve on the next pass.

### reconcilex as a foundation

71. As a controller author, I want `reconcilex` to give me a runner, a
    condition set, a phase table, a table check, expectations, and a stale-read
    guard, so that a new controller follows rc's rules by default.
72. As a controller author, I want the phase table checked when the
    controller starts, so that a missing owner, a duplicate owner, or a need on
    an unknown condition fails fast.
73. As a controller author, I want `reconcilex` to have one programming model,
    so that I do not choose between overlapping APIs.
74. As a future maintainer of a standalone `reconcilex`, I want it free of rc
    domain types, so that it can leave the repository later.

### Upgrade and change safety

75. As an operator, I want a running Workspace with no recorded fingerprint to
    record its current plan and keep its Pod, so that upgrading rc does not
    restart every Workspace.
76. As a Workspace user, I want my running Pod kept, without falling back to
    another definition, when my applied definition becomes unaccepted or
    deleted, a tie appears, or a gate now refuses my request, so that a
    cluster-wide change never silently downgrades my runtime.
77. As an operator, I want a change of applied definition to use `Pin` when
    either the old or the new definition says `Pin`, so that pinned Workspaces
    stay pinned.
78. As a cluster operator, I want a new or edited definition to wake the
    workloads its `match` selects, and a gate change to wake the workloads it
    refused, so that a newly allowed or newly matched workload is not missed.
79. As a maintainer, I want each phase to observe before it acts, and its
    condition to reflect what it observed, so that a blocked phase never hides
    a healthy child.

## Implementation Decisions

### Vocabulary

- Terms follow the shared glossary: Runtime Definition (candidates per runtime
  build), Resolved Runtime (the computed result), Workspace Plan (the compiled
  result with its fingerprint), Workspace Pod, Supervisor (rc-kube), Capability
  (what a runtime can do), Feature (what a Workspace turns on, with a mode),
  Feature Gate (what the operator allows), and Dev Container Feature (always
  written in full).
- `status.runtimePodName` is renamed to `status.podName`.
- Workspace Setups are superseded by Environment Builds and are not ported.

### Reconcile shape (ADR 0017)

- One controller per object kind. Retention controllers for Workspaces and
  Environments are folded into their kind's controller as phases.
- A pass runs a phase table. Each phase declares at most one condition it
  owns, the conditions it needs, an observe step that always runs from the
  cache, and an act step that runs only when its needs are True. Its
  condition comes from what it observed; it reports blocked on the named
  condition only when its observation is not healthy.
- The table is checked at controller start: each owned condition has exactly
  one owner, every need names a known condition, and there are no cycles.
- A condition set declares, for each condition, its polarity and whether it
  counts toward `Ready`, as two separate properties. `Ready` copies the first
  unsatisfied counted condition's reason and message, and is True only when
  `observedGeneration` equals the current generation.
- Status is written once, at the end of the pass, by the runner. Write-ahead
  records are explicit named steps, used only when the fact cannot be found
  again from the cluster and a crash between two side effects would lose it.
  Adopting a warm Pod is the known case.
- `RequeueAfter` is used only for deadlines (idle timeout, maximum run,
  grace periods) and the Supervisor activity read. Each use carries a
  `NOTICE:`.
- Reads use the cache. Expectations cover objects the controller created or
  deleted. Uncached reads happen only before irreversible acts.
- Children found by name are used or deleted only after their owner reference
  is confirmed. Finalizer patches use an optimistic lock.
- Watch mappers use field indexes. A definition or Feature Gate change
  enqueues the workloads that recorded it in their Resolved Runtime. The
  Secret cache is filtered by label.

### Layout

- The controller package holds only the condition set, the phase table, and
  one file per owned condition. Phases are short and call domain packages.
- Domain packages are named after what they model and expose `noun.Verb`
  operations, for example `runtime.Resolve`, `workspace.Plan`, `pod.Render`.
  No concern-named packages (lifecycle, retention) and no util buckets.
- Domain packages do not import `reconcilex` or the controller's pass state.

### reconcilex

- Keeps four purposes: pass runner, condition set, typed Kubernetes access,
  and a library that could stand alone.
- Gains a phase table with a start-time check, a condition set with separate
  polarity and Ready participation, expectations, and a stale-read guard.
- Is cut to one programming model. Exports not used by the new controllers
  are removed. `Scope.RequeueAfter` (a hint) and `reconcilex.RequeueAfter`
  (short-circuits) are merged into one clearly named concept.
- Must not import rc domain packages.
- The shape came from a toy-operator bake-off of four patterns. Condition-owned
  phases scored best on extensibility, performance, and as a foundation.
  Expectations and pure decision tables were taken from the effects-as-data
  candidate. A spec-aware apply helper for desired children was taken from the
  hybrid candidate.

### Change safety (ADR 0016)

- A first fingerprint is recorded without replacing the Pod.
- A resolution failure keeps a running Pod and its recorded Resolved Runtime.
  There is no fallback to the next candidate.
- `Pin` wins when the applied definition changes and either side pins.
- Definition and gate changes enqueue recorded workloads plus the workloads
  their selectors match, through field indexes.
- `status.runtimePodName` is renamed with `rcctl` in the same commit. Older
  `rcctl` binaries are not supported.

### Runtime resolution (ADR 0016)

- The resolver is pure. Its input is a workload view: namespace, labels,
  annotations, RuntimeClass, and requested Features with modes. Workspaces and
  Devices both build this view. The other inputs are the accepted Runtime
  Definitions, the built-in preset of the runtime build, and the Feature Gate
  decisions for the workload. Its output is either a Workspace Plan with a
  fingerprint, or a rejection with a field path and a reason.
- Selection: among the accepted definitions whose `match` selects the
  workload, the highest `priority` wins. A tie at the top is a rejection
  naming the tied definitions.
- Merge with the workload, one rule per field: `nodeSelector` join, same key
  with different values is a conflict; `tolerations` join and dedupe;
  `affinity` and `hostUsers` owner-or-conflict.
- Feature decisions: each Feature takes the requested mode, the runtime's
  Capabilities, and the gate, and returns either an enabled mode with its Pod
  contributions or a rejection with a field path. A Feature never downgrades
  a mode.
- The Workspace Plan fingerprint covers the plan, not the rendered Pod. The
  renderer has a version, and changing it on purpose is the only way renderer
  changes reach running Pods.
- The RuntimeClass stays explicit: `spec.runtimeClassName` or the manager
  default.

### API changes (v1alpha1, in place)

- RuntimeDefinition: `spec.updatePolicy` is a string enum, `ReplaceWhenIdle`
  (default) or `Pin`. `status.conditions` gets an `Accepted` condition, set by
  a new RuntimeDefinition controller, with a printer column.
- Workspace: `status.runtimePodName` is renamed to `status.podName`. A new
  `status.runtime` holds the applied definition name and generation, the
  Workspace Plan fingerprint, enabled Features with modes, and skipped
  definitions with reasons.
- An `Outdated` condition with reason `RuntimeDefinitionAdvanced` reports
  plan drift.
- Device status gains the same Resolved Runtime summary.
- Removed: definition stacking, Docker placement in manager config, resize
  detection by RuntimeClass name, silent invalid CEL, legacy Worktree write
  Leases.

### RuntimeDefinition controller

- New controller. It compiles `when` against the manager's CEL environment and
  sets `Accepted`. It re-validates when the manager starts, so changes to the
  CEL environment are caught.
- There is no admission webhook. rc does not require cert-manager.

### Update policy

- On a fingerprint change for a Workspace with a Pod, the Workspace becomes
  `Outdated`. Under `ReplaceWhenIdle`, the Pod is replaced when the Workspace
  has no active processes. Under `Pin`, the Pod is kept.
- A Feature Gate change that alters the plan is handled the same way. If the
  new plan is a rejection, no replacement Pod is created.
- Image changes follow ADR 0011.

### Retention

- Idle suspension, deletion after expiry, and history pruning are phases in
  the Workspace table. Environment retention works the same way.
- Idle suspension writes `spec.desiredState=Suspended` with an optimistic lock
  that also records wake permission.
- Retention clocks are persisted in status.
- The Supervisor activity read has a timeout. Deletion re-reads live state
  first.

### Delivery

- One big local PR with many commits, in this order:
  1. Reshape `reconcilex`.
  2. RuntimeDefinition controller and resolver.
  3. Workspace controller, with retention folded in.
  4. The remaining controllers, one per commit: Environment, warm pools,
     Devices, Repositories and Worktrees, Configs, needy.
- Each commit keeps `make fmt vet test lint` green and updates the pinned
  golden fixtures and tables where ADR 0016 or 0017 changes behavior on
  purpose.
- `rcctl doctor` gains the pre-upgrade checks.
- Nothing is pushed until the owner asks.

## Testing Decisions

- A good test checks external behavior through the highest seam: conditions
  and their reasons, status fields, created and deleted children, Events, and
  API call counts. It does not check which private helper ran or in what
  order. Test function names name the unit, and cases are short sentences in
  subtests.
- Seam 1, the controller seam (primary). envtest against each controller,
  through its manager setup, with a counting client wrapper. Each controller
  has:
  - scenario tests for its conditions
  - a steady-state call budget of zero writes, zero uncached reads, and zero
    requeues
  - fault injection after writes, to prove crash safety for write-ahead steps
    and expectations
  Prior art: the pinned Workspace call-budget test and the existing
  controller integration suites. The bake-off harness (call counting, fault
  injection after write, call budgets) is the model for the counting wrapper.
- Seam 2, the resolver seam. Golden fixture directories, each holding input
  objects and the expected Workspace Plan, rendered Pod, or rejection, with an
  `-update` flag. Cases cover:
  - ties and conflicts on each field
  - Feature Gate refusals
  - skipped unaccepted definitions
  - Device workloads
  - fingerprint stability
  Prior art: the pinned runtime resolution golden test and its 14 cases. The 6
  cases marked as pinning behavior that ADR 0016 changes are updated on
  purpose, in the commit that changes the behavior.
- Seam 3, the reconcilex seam. Tests of the public API through a tiny fake
  controller in the library's own package. They cover:
  - the phase-table check (missing owner, duplicate owner, unknown need)
  - blocked phases
  - Ready derivation, including the observed-generation rule
  - polarity separate from Ready participation
  - expectations under a stale cache
  - one status write per pass
  - backoff on wrapped errors
  - no second patch after a conflict
- The pinned status table for `applyWorkspaceStatus` becomes scenario tests at
  seam 1 when that function is removed. Its "pins bug" subtest becomes a
  regression test with a `ROOT CAUSE:` comment.
- Tests use testify, and Ginkgo where the existing suite does. Race detection
  is on for `reconcilex`.

## Out of Scope

- Choosing a runtime build automatically from requested Features (filter,
  then score). This needs its own ADR.
- An `rcctl` command that explains every candidate and merge decision on the
  client side.
- An admission webhook for Runtime Definitions, and cert-manager as a
  dependency.
- Moving `cfval` and `metadatagen` to top-level modules. That is a separate
  later PR.
- Conversion webhooks, deprecation windows, or compatibility shims for the
  removed `v1alpha1` behavior.
- Extra pacing for rollouts beyond the update policy.
- New Features or Capabilities beyond those rc supports today.

## Further Notes

- Baselines for the work are on the local branch that pins Workspace behavior:
  - runtime golden fixtures
  - the status outcome table
  - a call budget for a Workspace with mounts (cached: 9 GETs, 4 LISTs, 0
    writes; uncached: 13 GETs)
- The bake-off ran in a local scratch repository that is not published. Its
  findings are summarized in ADR 0017's considered options.
- An existing owner branch about status conflicts in `reconcilex` may already
  fix user story 70. Check it before porting.
- Candidate next slices, not part of this spec:
  - Feature Gate rollout UX in `rcctl`.
  - Extracting `reconcilex` as a standalone module once a second consumer
    exists.
