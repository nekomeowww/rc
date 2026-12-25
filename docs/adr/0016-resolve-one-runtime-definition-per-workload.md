---
status: proposed
date: 2026-12-24
---

# ADR 0016: Resolve exactly one Runtime Definition per workload

A Runtime Definition describes how workloads run on one container runtime
build, such as gVisor, Kata, sysbox, or runc. Today every matching
`RuntimeDefinition` is applied in (priority, name) order, and a later
definition overrides an earlier one field by field. The result is then merged
with the Workspace by three different rules:

- For `nodeSelector`, the definition overwrites a Workspace key.
- Tolerations are joined.
- For `affinity`, the Workspace wins.

Legacy Docker settings in manager config also fill empty fields. A `when`
expression that does not compile silently matches nothing. An edit to a
definition changes the topology hash, and the controller deletes the
Workspace Pod when the Workspace is idle. Nothing records which definitions
applied or why the Pod looks the way it does. Reviewers cannot predict the
result of a change.

## Decision

### One definition wins

The candidates for a workload are the definitions whose `match` selects it.
Exactly one candidate applies: the one with the highest `priority`. Fields it
leaves empty come only from the built-in preset of its runtime build. They
never come from other definitions.

When two or more candidates share the highest priority, resolution fails.
`RuntimeResolved` becomes False, and its message names the definitions.

A RuntimeDefinition controller validates each definition and sets its
`Accepted` condition. The condition is shown as a printer column. A definition
whose `when` expression does not compile gets `Accepted=False`, with the
compile error in the message. Only accepted definitions are candidates. Each
workload that an unaccepted definition would have matched lists it as skipped
in `status.runtime` and gets a Warning Event. One bad definition does not stop
Workspaces in the whole cluster, and the workloads it skipped can see why.

The controller also covers a definition that becomes invalid without an edit,
for example after a manager upgrade changes the CEL environment.

### A collision is an error, not a precedence

The applied definition and the workload's own scheduling settings are combined
by one rule per field:

| Field | Rule |
| --- | --- |
| `nodeSelector` | Join the keys. The same key with different values is a conflict. |
| `tolerations` | Join and remove duplicates. Never a conflict. |
| `affinity` | Whoever sets it owns it. Set on both sides is a conflict. |
| `hostUsers` | Whoever sets it owns it. Different values on both sides is a conflict. |

A conflict fails resolution. `RuntimeResolved` becomes False with the field
path, for example `spec.nodeSelector[example.com/pool]`, and the value from
each side. This matches the admission rule of Kubernetes `RuntimeClass` for
`scheduling.nodeSelector`, and KubeVirt's conflicts between instance types and
VMs.

The same rule covers Feature Gates. When a Workspace asks for a Feature mode
that a Feature Gate does not allow, for example privileged Docker while the
gate allows only rootless Docker, resolution fails. `RuntimeResolved` becomes
False with the field path, for example `spec.docker.mode`, and the name of the
gate. The controller does not choose a weaker mode for the user, because a
Workspace that silently runs with less than it asked for fails later, inside
the Workspace, where the cause is hard to see.

### Edits reach running Workspaces through an update policy

`RuntimeDefinition.spec.updatePolicy` is a string enum. It decides what a
change to the applied definition, or to a Feature Gate that the Workspace Plan
used, does to a Workspace that already has a Workspace Pod:

- `ReplaceWhenIdle` (default): the Workspace becomes `Outdated` with reason
  `RuntimeDefinitionAdvanced`. The controller replaces the Workspace Pod when
  the Workspace has no active processes.
- `Pin`: the Workspace becomes `Outdated` and keeps its Pod. The change applies
  the next time a Workspace Pod is created for another reason.

The comparison uses the fingerprint of the Workspace Plan, not the rendered
Pod. A change in how rc renders a Pod reaches running Workspaces only when the
renderer version changes on purpose.

When a Feature Gate change makes the Workspace's request invalid, the
replacement Pod is not created: resolution fails with the gate's field path, as
described above.

Image changes keep the rule of
[ADR 0011](0011-workspace-image-upgrades.md): they never replace a running Pod.

### Running Workspaces never fall back

A resolution failure never changes a Workspace Pod that already runs. These
rules keep a cluster-wide change, such as an upgrade, a new definition, or an
invalid one, from restarting or downgrading running Workspaces:

- **First fingerprint.** A Workspace that has a Workspace Pod but no recorded
  fingerprint, for example on the first pass after a manager upgrade, records
  the fingerprint of its current plan and keeps its Pod. It does not become
  `Outdated`.
- **No fallback to another candidate.** When the applied definition becomes
  `Accepted=False` or is deleted, when a tie appears at the top priority, or
  when a Feature Gate now refuses the request, `RuntimeResolved` becomes False
  with the reason. A Workspace that has a Pod keeps it and keeps the Resolved
  Runtime it recorded. A Workspace without a Pod does not start, with one
  exception: when the recorded definition was deleted, nothing is running to
  protect and the deletion was an explicit act, so the Workspace resolves
  fresh and records a Warning Event naming the old and new definition. The
  controller never switches to the next candidate on its own, because that
  could silently run a Workspace on a weaker runtime build.
- **Changing winner.** When a different definition becomes the applied one,
  the update policy is `Pin` if either the old or the new definition says
  `Pin`. Otherwise it is `ReplaceWhenIdle`.

### Which workloads a change wakes

A change to a Runtime Definition enqueues the workloads that recorded it in
`status.runtime`, as applied or skipped, and the workloads its `match` selects.
A change to a Feature Gate enqueues the workloads its rollout rule selects and
the workloads that recorded the gate, including those whose request it
refused. Both lookups use field indexes on the cached workloads, never a full
list per event.

### One resolver for every workload, and its result is visible

Workspaces and Devices resolve their runtime through the same resolver. It
reads only what every workload has: namespace, labels, annotations,
RuntimeClass, and the Features it requests. Devices request fewer Features.

The resolver's result is published in `status.runtime`:

- the applied definition, by name and generation
- the fingerprint of the Workspace Plan
- each enabled Feature and its mode
- each skipped definition and the reason

A Normal Event is recorded when the applied definition or the fingerprint
changes.

### What this removes

- Stacking definitions and the name tie-break.
- Docker `nodeSelector` and `tolerations` in manager config as a placement
  source. Express them as a Runtime Definition for the Docker runtime build.
- Detecting resize behavior from RuntimeClass names. Only Capabilities
  describe it.
- Ignoring `when` expressions that fail to compile.

This is a breaking change to `v1alpha1` with no conversion and no deprecation
window. `rcctl doctor` reports clusters that have ties, conflicts, or
definitions that rely on stacking, before an upgrade.

### What does not change

- The RuntimeClass still comes from `spec.runtimeClassName` or the manager
  config default. Choosing a runtime build automatically from the Features a
  Workspace requests (filter, then score, like the Kubernetes scheduler) is not
  part of this decision and needs its own ADR.
- A client-side `rcctl` command that explains every candidate and merge
  decision is not part of this decision.

## Considered options

- **Keep stacking and record provenance.** This keeps layered reuse, but a
  reviewer still has to fold several definitions in their head. A per-field
  policy cannot be defined when the fields come from several definitions.
- **The definition always wins** or **the workload always wins**. Both are
  silent precedences. They keep today's review problem in a smaller form.
- **Reject invalid definitions with an admission webhook.** This reports the
  error at apply time, but rc would need cert-manager. A controller is still
  needed for definitions that become invalid after a manager upgrade.
- **Pin every edit as in ADR 0011.** This is safe, but cluster-wide runtime
  fixes, for example security settings, would never reach long-lived
  Workspaces.

## Consequences

- Operators who used several definitions as layers must merge them into one
  definition for each target.
- `kubectl apply` accepts an invalid definition. The error appears on the
  definition's status a moment later, not at apply time.
- Golden tests of resolved plans and Pods
  (`internal/objects/workspaces/testdata/runtime/`) show each intended
  behavior change as a reviewed diff.
