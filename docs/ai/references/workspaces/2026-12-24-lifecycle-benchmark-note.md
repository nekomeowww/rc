# Workspace lifecycle benchmark

This note describes the lifecycle benchmark: what it measures, how it
measures, and how to run it. Use it to compare the reconcile cost of two
revisions of the manager. It holds no results. Results depend on the machine,
so keep them with the work that produced them.

## What it runs

The benchmark is a set of Ginkgo specs with the `bench` label. They run only
when `RC_BENCH=1` is set, so the ordinary e2e suites skip them.

- `test/e2e/kwok/bench_test.go` runs on kwok fake Nodes. Runtime Pods become
  Ready without running a container. This isolates controller cost.
- `test/e2e/bench_test.go` runs on Kind with real runtime Pods.
- `test/utils/bench` holds the driver, the metric and audit parsers, and the
  report writer.

Each run has three variants:

| Variant | Workspaces | What it does |
| --- | --- | --- |
| `sequential` | 1 | `BENCH_CYCLES` loops of create, suspend, wake, delete |
| `concurrent` | `BENCH_CONCURRENCY` | The same loops, with all Workspaces moving through each phase together |
| `steady` | `BENCH_STEADY_COUNT` | Ready Workspaces sit unchanged for `BENCH_STEADY_SECONDS` |

The defaults are 5 cycles, 5 concurrent Workspaces, and 3 Workspaces for 60
seconds. A Workspace name is never reused, so a home volume claim from an
earlier cycle that is still being deleted cannot slow a later create.

## What it measures

- **Latency.** The time from the API write to the state that the benchmark
  observes through a Workspace watch:
  - create: `Ready=True` for the created generation
  - suspend: Ready reason `Suspended` for the patched generation
  - wake: `Ready=True` for the patched generation
  - delete: the Workspace is gone

  The report gives p50, p95, and max for each phase, as nearest-rank
  percentiles.
- **Manager metrics.** The benchmark scrapes the manager before and after each
  phase and takes the difference:
  - `controller_runtime_reconcile_total` by controller and result
  - `controller_runtime_reconcile_errors_total`
  - `controller_runtime_reconcile_time_seconds` (mean, and p95 as a bucket
    bound)
  - `workqueue_adds_total`, `workqueue_retries_total`, `workqueue_depth`, and
    `workqueue_queue_duration_seconds`
  - `rest_client_requests_total` by method and code
- **API server view.** The benchmark cluster's API server writes an audit log.
  The policy records only the manager ServiceAccount, at Metadata level. The
  benchmark counts each request once: a watch when its response starts, and
  any other request when its response completes. Counts are by verb and
  resource, and by user agent. Audit events are assigned to a phase by their
  byte offset in the log, so the host clock and the node clock never need to
  agree. `apiserver_request_total` is recorded too, but it has no user label,
  so it counts every client, including kwok.

Audit was chosen over `apiserver_request_total` because only audit can tell
the manager's requests apart from other clients. An audited `get` or `list` is
an uncached read, because cached reads never reach the API server.

## Method details that affect the numbers

- `PrepareManager` adds `--metrics-secure=false` to the manager and waits for
  the new Pod to become leader. The secure endpoint authenticates each scrape
  with a TokenReview and a SubjectAccessReview from the manager itself, which
  would count as manager traffic. Scrapes go through the API server's Service
  proxy.
- Phase windows touch each other and do not overlap. Work that the controller
  finishes after the benchmark sees the target state is counted in the next
  phase. The `total` row is exact.
- Leader election renews the lease about every 2 seconds. The `leases` column
  shows this cost apart from the rest.
- The kwok suite's static PersistentVolumes use the Retain policy. Before each
  create phase, the kwok benchmark clears `claimRef` on Released volumes,
  outside the measured window.
- kwok has no Worktree-mount variant. A Worktree volume is a CSI clone pinned
  to the Kind Node, so a Pod on a fake Node cannot mount it. The Kind
  benchmark has no mount variant yet either: the e2e runner image has no git,
  and the suite has no in-cluster Git remote. `test/e2e/bench_test.go` has a
  `TODO:` marker for this.

## How to run

```bash
# kwok: creates the audited cluster rc-bench-kwok, builds and loads the
# manager image, runs the benchmark, and deletes the cluster.
make bench-e2e-kwok

# Kind with real Pods: also builds the rc-kube and e2e runner images and
# installs the CSI hostpath driver.
make bench-e2e-kind

# Fewer cycles, a shorter steady window, and a cluster kept for a rerun:
BENCH_CYCLES=2 BENCH_STEADY_SECONDS=20 E2E_SKIP_CLEANUP=1 make bench-e2e-kwok
# Rerun against the kept cluster without rebuilding the image:
E2E_SKIP_IMAGE_BUILD=1 E2E_SKIP_CLEANUP=1 make bench-e2e-kwok
```

Results go to `bin/bench/<kwok|kind>/results.json` and `results.md`
(`BENCH_OUTPUT_DIR` changes the base directory). The JSON has every phase
window with its raw latencies and metric differences. The Markdown has the
summary tables. `make setup-bench-e2e-kwok` and `make setup-bench-e2e-kind`
print how long cluster setup took.

To compare two revisions, run the same target on each revision on the same
machine, then compare `results.json`. Use reconciles per operation, audited
reads and writes per operation, and the steady-state request count. These
numbers are more stable than latency.
