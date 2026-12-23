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

### Prove the steady state

A Ready object with nothing to do causes no writes, no uncached reads, and no
`RequeueAfter`. Call-budget tests cover this for every controller, including
Workspaces with Worktree mounts.

## Considered options

- **Backoff polling instead of fixed polling.** This makes fewer requests,
  but it still wakes on timers. It also hides missing watches.
- **Only cached reads.** This is the fewest requests, but expectations alone
  cannot rule out a double mount when the cache misses a Pod deletion.
- **No write-ahead records.** This is simplest, but some protocols, such as
  adopting a warm Pod, cannot always be designed so that every step can be
  found again from the cluster.

## Consequences

- Watch mappers must use field indexes instead of listing all objects of a
  namespace. Watches that the planner does not read must be removed.
- A cache of a whole kind, such as Secrets in the cluster, must be filtered by
  label.
- The 2-second dependency polls and the per-mount uncached reads go away. The
  call-budget tests on `test/pin-workspace-behavior` record today's numbers as
  the baseline.
