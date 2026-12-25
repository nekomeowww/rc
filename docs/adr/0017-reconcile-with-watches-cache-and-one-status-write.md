---
status: proposed
date: 2026-12-24
---

# ADR 0017: Reconcile with watches, the cache, and one status write

rc must reconcile quickly and send as few requests to the Kubernetes API
server as possible. Today the Workspace controller does three things that work
against this:

- It polls dependencies every 2 seconds (`DefaultDependencyRequeue`, used in
  about 70 places).
- It reads each Worktree mount from the API server, uncached, on every pass.
- It writes status in the middle of a pass, through checkpoint callbacks that
  domain code receives.

Watches on its own writes then wake it again. These rules apply to every rc
controller. `reconcilex` is the building block that makes them the easy path.

## Decision

### Wait with watches, not timers

A controller that waits for an object watches that object and returns without
a requeue. `RequeueAfter` is allowed for only two cases:

- A real deadline, such as an idle timeout, a maximum run time, or a grace
  period.
- A system that cannot be watched.

Each use carries a `NOTICE:` comment that names the deadline or the system.

### Read from the cache

Controllers read from the informer cache. For objects they wrote themselves,
they use expectations, so a stale cache does not cause a second create or
delete. They read from the API server, uncached, only right before an
irreversible action, where a stale cache could cause harm. An example is
confirming that no Workspace Pod exists before creating one, so a
ReadWriteOnce volume is never mounted twice.

### Write status once

A pass computes status from what it observed and writes it once, at the end.
Domain code never writes status and never receives a callback that does.

A mid-pass write, a write-ahead record, is allowed only when both of these are
true:

- The fact could not be found again from the cluster, through labels, owner
  references, or deterministic names.
- A crash between two side effects would lose it.

It is an explicit, named step with a `NOTICE:` comment that names the crash it
prevents.

### A pass is a table of phases that own conditions

Each object kind has one controller. Its pass is a table of phases. Each phase
declares the condition it owns and the conditions it needs. A phase has two
steps. Its observe step always runs and reads only from the cache. Its act step
runs only when its needs are True. A phase's condition comes from what it
observed: a healthy Workspace Pod keeps `RuntimeReady=True` even while another
phase waits. When the needs are not True and the observation is not healthy,
the condition reports that it is blocked on the named condition. A phase owns
at most one condition. Housekeeping phases, such as history pruning, own none.
A wait in one phase therefore does not stop phases that
do not depend on it. A wait is an unhealthy observation; an error is not a
wait, and it ends the pass (see Consequences). A phase that reads a value an
earlier phase left in the pass state names that phase in `After`. `After` only orders the table: it never
stops a step, so the value must be safe to read when the earlier phase did not
write it. The table is checked when the controller starts: every owned
condition has one owner, every need names a condition that exists, and every
`After` entry names an earlier phase.

`Ready` is derived from the other conditions. It copies the reason and message
of the first one that is not satisfied, and it is True only when the pass
observed the current generation.

Retention, which covers idle suspension, deletion after expiry, and history
pruning, is a set of phases in the same table, for both Workspaces and
Environments. It is not a second controller on the same object. Idle
suspension still sets `spec.desiredState` to `Suspended`, so waking a Workspace
and resuming it are the same act. The call that reads activity from the
Supervisor has a timeout, and its deadline requeue carries a `NOTICE:`, because
the Supervisor cannot be watched.

The controller package holds only the condition set and the phase table, with
one file for each phase. A phase is a few lines that call packages named after
the object they model, such as `runtimeplan.Resolve` and
`workspacepod.Render`. Package names must not shadow a standard library or
apimachinery package, or a common local variable: no package named `runtime`
or `pod`. AGENTS.md describes this layout and replaces the
`controllers`/`objects`/`models` tier rules in the same change. Those packages hold pure logic that can be
tested without a controller. `reconcilex` provides the runner, the condition
set, the phase table and its check, expectations, and the guard against stale
reads.

The shape was chosen by building four reconcile patterns in a toy operator
with the same scenarios, and reviewing each against one rubric: desired state
with apply helpers, effects as data, an ordered phase list, and phases that
own conditions. Only the last kept independent work running while one phase
waits, and only it kept `reconcilex` as a shared foundation.

### Prove the steady state

A Ready object with nothing to do causes no writes and no uncached reads. Its
only `RequeueAfter` is a declared deadline, such as the idle timeout or the
Supervisor activity read, and the call-budget test asserts that the requeue
equals that deadline. Call-budget tests cover this for every controller, including
Workspaces with Worktree mounts.

## Considered options

- **Backoff polling instead of fixed polling.** This makes fewer requests,
  but it still wakes on timers. It also hides missing watches.
- **Only cached reads.** This is the fewest requests, but expectations alone
  cannot rule out a double mount when the cache misses a Pod deletion.
- **No write-ahead records.** This is simplest, but some protocols, such as
  adopting a warm Pod, cannot always be designed so that every step can be
  found again from the cluster.
- **An ordered phase list that stops at the first wait.** This is the easiest
  to read top to bottom, but a wait for a Worktree claim would also stop
  certificate rotation and retention.
- **A pure planner that returns actions.** This gives the fewest writes and
  the easiest tests, but every controller would rebuild its own runner. Its
  expectations and pure decision tables are kept inside phases.
- **Retention as a second controller.** This keeps calls to the Supervisor
  out of the main pass, but two controllers then write one status.

## Consequences

- Watch mappers must use field indexes instead of listing all objects of a
  namespace. Watches that the planner does not read must be removed.
- A cache of a whole kind, such as Secrets in the cluster, must be filtered by
  label. A kind that rc does not write and cannot label, such as Events, is
  filtered by a field selector instead.
- Before a controller uses or deletes a child object found by name, it checks
  the owner reference, so a PVC or Pod that rc did not create is never mounted
  or deleted.
- Changes to a definition or a Feature Gate enqueue only the workloads that
  used them, through an index, not every workload.
- Finalizer patches carry an optimistic lock.
- An error from a phase ends the pass. Status is still written, unless the
  pass lost an optimistic lock, `Ready` is not True, and the error goes to the
  work queue, which retries it with backoff. The later phases do not run, not
  even their observe step, because they may act on state the failed phase did
  not finish: Retention could suspend a Workspace whose executor leases the
  failed phase did not read, and a Device could write its Workspace
  attachments with the empty token of a failed credentials phase.
- So a condition that lasts until a person or another system changes
  something, such as a refused RBAC request or an invalid object, must be
  reported as an unhealthy observation (`conditions.BlockedError` or
  `reconcilex.Unhealthy`), never as an error. As an error, it would stop
  Retention and every later phase on each retry, for as long as it lasts.
  Only a failure that a retry can fix, such as an unavailable API server,
  is an error.
- The 2-second dependency polls and the per-mount uncached reads go away. The
  call-budget tests on `test/pin-workspace-behavior` record today's numbers as
  the baseline.
