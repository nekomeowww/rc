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

Each run has three lifecycle variants and six interruption scenarios:

| Variant | Workspaces | What it does |
| --- | --- | --- |
| `sequential` | 1 | `BENCH_CYCLES` loops of create, suspend, wake, delete |
| `concurrent` | `BENCH_CONCURRENCY` | The same loops, with all Workspaces moving through each phase together |
| `steady` | `BENCH_STEADY_COUNT` | Ready Workspaces sit unchanged for `BENCH_STEADY_SECONDS` |

The interruption scenarios exercise suspend, wake, delete, and rapid
toggles during an unfinished transition. Their latency covers the final
transition. Request counts cover the whole round, including cleanup.
`BENCH_RACE_ROUNDS` defaults to 3.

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
  percentiles. For create and wake, the Pod watch records creation,
  binding (first nonempty `spec.nodeName`), and Ready. The creation-to-binding
  interval includes API and watch delivery. The report omits intervals whose
  endpoints arrived in the same observation. Compare segment sample counts
  before interpreting percentiles. For suspend and delete, compare the time
  to the deletion timestamp with the time from Pod disappearance to convergence.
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

## Continuous benchmarks

The [Go benchmark workflow](../../../../.github/workflows/bench-go.yml) runs on
[relevant pull requests](../../../../.github/workflows/bench-pr.yml),
[pushes to main](../../../../.github/workflows/bench-main.yml) and a
[daily UTC schedule](../../../../.github/workflows/bench.yml).
The job summary and artifact contain the report and samples. On same-repository
PRs, a separate job updates one bot comment after checking the current head SHA.
Fork and Dependabot PRs use the read-only summary.

### Reading the PR comment

- **Base and head.** The [comparison script](../../../../hack/bench/compare.sh)
  runs two batches of five samples per revision on one runner in base, head,
  head, base order. Each sample targets 200 ms. A timing is the median of
  sample means in time per operation. These are not request latency percentiles.
  When a PR predates the comparison script, CI uses the base revision’s
  benchmark tools. Each checkout still runs its own Go benchmarks. Cases
  added to main after the branch split can appear under “Missing from head”.
- **Signal.** The first table prioritizes possible slowdowns and noisy cases.
  A change needs at least six samples on each side, a significant benchstat
  comparison at 0.05 and at least 5% change to count as faster or slower.
  A coefficient of variation (sample standard deviation divided by mean)
  over 10% on either side takes precedence. These heuristics flag cases for
  retesting. They do not gate merges or adjust for multiple comparisons.
  New benchmarks have no base delta. Removed cases are listed separately.
- **Details.** Expand the data plane and other timing tables, sample counts,
  CV, head sample variance in ns², benchstat confidence ranges and p-values,
  or bytes and allocations per operation. The memory columns include both
  sides of a loopback request in the same test process.
- **Main history.** A scheduled run saves one daily snapshot. The reference
  is the median of daily medians over the previous seven complete UTC days.
  Match OS, architecture, CPU, Go version, benchmark profile and benchmark
  name including its parallelism suffix. Daily CV measures variation across
  those medians. Days without a comparable run stay empty. A history lookup
  failure leaves the same-runner comparison intact. The scheduled workflow
  requires main to be the default branch.

### Optional SVG history in PR comments

Scheduled main runs render [sparklines](../../../../test/bench/report/chart.go)
in the Go artifact for series with at least two matching days. The Main 7d
cell shows the numeric comparison. When both SVGs are published, click the
SVGo sparkline to open the Gonum plot with dates, daily timings and units.
Read left to right over seven UTC days. Each row has its own scale around
the dashed median. Lower is faster. A missing day breaks both lines.

To enable [publishing](../../../../hack/bench/publish.sh), use a dedicated
S3 or R2 bucket. Give the publisher write access only to chart objects and
allow anonymous HTTPS reads of the published files. Keep raw samples in
Actions. The `CB_DATA_` prefix identifies continuous benchmark storage.
Configure the following repository variables.

| Variable | Value |
| --- | --- |
| `CB_DATA_BUCKET` | Bucket name without a scheme |
| `CB_DATA_URL` | Public HTTPS bucket origin (CI appends `/benchmarks`) or explicit URL mapped to that prefix |
| `CB_DATA_REGION` | AWS region for S3, defaults to `auto` for R2 |
| `CB_DATA_ENDPOINT` | S3 API endpoint for R2, leave unset for AWS |

Restrict the `benchmark-charts` GitHub environment to main and set its
`CB_DATA_ACCESS_KEY_ID` and `CB_DATA_SECRET_ACCESS_KEY` secrets.
Repository secrets also work but lack the environment's branch restrictions.
Only the scheduled publisher in this workflow uses them. It uploads immutable SVGs, checks
one through the public URL and publishes `charts.txt` last. The PR job
matches filenames against the exact days, measurements, machine and SVG.
A missing index or match leaves the numeric table intact. Keep existing
objects for as long as old PR comments should display their charts.

### Data plane coverage

The benchmarks start real loopback servers with test identities and mTLS.
They exercise the Pod-side protocol without a Gateway, cluster or WAN.
The HTTP clients reuse connections. File transfers use 64 KiB payloads.

| Server | Measured operations |
| --- | --- |
| envd | Health, upload, download, filesystem Stat and ListDir, process start through successful exit |
| execd | Ping, upload, download, directory list, search, command through the SSE completion event |
| SSH | Fresh mTLS and SSH handshake, exec on an existing connection, SFTP stat, read and write |

Run [Benchmark (manual)](../../../../.github/workflows/bench-manual.yml) with
`go`, `profile`, `kwok`, `kind`, `archive`, or `all`. The [profile job](../../../../hack/bench/profile.sh) collects Go execution
traces, CPU, heap, blocking and mutex profiles for the three servers and
reconcilex. Timings under instrumentation stay out of the PR comparison.
Use `go tool trace trace.out` and `go tool pprof bench.test cpu.pprof`
in an extracted package directory. Profiles cover the benchmark process.

### Cluster and storage runs

The cluster jobs publish separate JSON and Markdown artifacts. Compare
`auditQPS` (total manager requests divided by the sum of measured window
seconds) with requests per operation. Faster completion can increase QPS
without increasing calls per operation. Short windows include instrumentation
overhead. Check Lease counts and controller queue wait before attributing
traffic to Workspace reconciliation.

The Kind job also runs [a CLI probe](../../../../test/bench/command/main.go)
after the audited windows. It measures one create and two wakes through
the first successful `rcctl exec true`, plus three hot commands each.
These samples include client startup and waiting for Ready. The probe
uses the suite's preloaded images and a retained home PVC.

The [archive probe](../../../../hack/bench-archive.sh) uses Docker to run
the Kopia push and restore scripts against an isolated SeaweedFS S3 service.
Each of five runs writes one 64 MiB random file to a fresh repository prefix,
clears the client cache, restores by snapshot ID and compares bytes. Timings
include repository setup and connection. They exclude fixture generation,
verification, Pod scheduling, PVC provisioning and controller transitions.
Measure incremental backups and many-small-file workloads separately before
extrapolating to user homes.

## How to run

```bash
# Go time, bytes and allocations per operation. Override BENCH_TIME or BENCH_COUNT.
bash hack/bench-go.sh
# Rebuild the Markdown and daily snapshot from a downloaded Go artifact.
GO_VERSION=$(go env GOVERSION) go run ./test/bench/report path/to/results

# File archive and restore on an isolated Docker network.
bash hack/bench-archive.sh

# Use Kind v0.32.0 for the audited kubeadm configuration.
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
