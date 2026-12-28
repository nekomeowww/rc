# Benchmarks

rc has two kinds of benchmarks: Go micro-benchmarks next to the code, and a
Workspace lifecycle benchmark that runs the manager in a Kind cluster.

## Go micro-benchmarks

A micro-benchmark is a `func BenchmarkX(b *testing.B)` in an ordinary
`_test.go` file. It measures one pure function, such as hashing a Pod's claims
or merging a RuntimeClass override. These packages have benchmarks today:

| Package | Benchmarks |
| --- | --- |
| `pkg/k8s/reconcilex` | `BenchmarkReconcileHooks` |
| `pkg/k8s/resourceclaim` | `BenchmarkBuildGPUTemplate`, `BenchmarkHashForPod` |
| `pkg/k8s/podresize` | `BenchmarkNonResizableResources`, `BenchmarkInPlaceResourcesEqual` |
| `pkg/k8s/runtimedef` | `BenchmarkResolveDefault`, `BenchmarkApplyOverride` |
| `pkg/needy` | `BenchmarkComposeLaunchProfiles`, `BenchmarkBridgeDialEndpoint` |

There is no make target for them. Run them with `go test`:

::: code-group

```sh [one package]
go test -run '^$' -bench . -benchmem ./pkg/k8s/resourceclaim/
```

```sh [one benchmark]
go test -run '^$' -bench '^BenchmarkHashForPod$' -benchmem ./pkg/k8s/resourceclaim/
```

```sh [repeat for comparison]
go test -run '^$' -bench . -benchmem -count 10 ./pkg/k8s/podresize/ > new.txt
```

:::

`-run '^$'` skips the ordinary tests. Write the loop with `b.Loop()`, as the
existing benchmarks do:

```go
func BenchmarkNonResizableResources(b *testing.B) {
	req := corev1.ResourceRequirements{
		// ...
	}

	for b.Loop() {
		_ = podresize.NonResizableResources(req)
	}
}
```

To compare two revisions, run the same command with `-count` on each, on the
same machine, and compare the two outputs with a tool such as
[benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat). The
repository does not pin benchstat or any other comparison tool.

## Workspace lifecycle benchmark

The lifecycle benchmark compares the reconcile cost of two manager revisions.
Its Ginkgo specs carry the `bench` label.
Its method is described in
[`2026-12-24-lifecycle-benchmark-note.md`](../../../../ai/references/workspaces/2026-12-24-lifecycle-benchmark-note.md).

| Spec file | Nodes | Isolates |
| --- | --- | --- |
| `test/e2e/kwok/bench_test.go` | kwok fake Nodes | Controller cost; Pods become Ready without a container |
| `test/e2e/bench_test.go` | The Kind Node | The full path with real runtime Pods |

The driver, metric and audit parsers, and the report writer are in
`test/utils/bench`. The specs run only when `RC_BENCH=1` is set, so the
ordinary e2e runs skip them. The make targets set it for you.

### Variants

| Variant | Workspaces | What it does |
| --- | --- | --- |
| `sequential` | 1 | `BENCH_CYCLES` loops of create, suspend, wake, delete |
| `concurrent` | `BENCH_CONCURRENCY` | The same loops, all Workspaces moving through each phase together |
| `steady` | `BENCH_STEADY_COUNT` | Ready Workspaces sit unchanged for `BENCH_STEADY_SECONDS` |

The defaults are 5 cycles, 5 concurrent Workspaces, and 3 Workspaces for 60
seconds.

### What it measures

- **Latency** from the API write to the state seen through a Workspace watch,
  as p50, p95, and max per phase.
- **Manager metrics**, scraped before and after each phase:
  `controller_runtime_reconcile_total`, reconcile errors and time, work queue
  adds, retries, depth, and queue time, and `rest_client_requests_total`.
- **API server requests** from the manager's ServiceAccount, read from the
  audit log of the benchmark cluster. An audited `get` or `list` is an
  uncached read, because cached reads never reach the API server.

### Run it

::: code-group

```sh [kwok]
make bench-e2e-kwok
```

```sh [Kind]
make bench-e2e-kind
```

```sh [short run, keep cluster]
BENCH_CYCLES=2 BENCH_STEADY_SECONDS=20 E2E_SKIP_CLEANUP=1 make bench-e2e-kwok
```

```sh [rerun on kept cluster]
E2E_SKIP_IMAGE_BUILD=1 E2E_SKIP_CLEANUP=1 make bench-e2e-kwok
```

:::

The targets create an audited Kind cluster from `test/e2e/bench/kind-audit.yaml`
(`rc-bench-kwok` or `rc-bench-kind`), run the specs with one Ginkgo process,
and delete the cluster unless `E2E_SKIP_CLEANUP` is set.
`make setup-bench-e2e-kwok` and `make setup-bench-e2e-kind` only create the
cluster and print how long that took.

Results go to `bin/bench/<kwok|kind>/results.json` and `results.md`.
`BENCH_OUTPUT_DIR` changes the base directory. The JSON has every phase with
its raw latencies and metric differences; the Markdown has summary tables.

### Compare two revisions

Run the same target on each revision, on the same machine, and compare the
two `results.json` files. Reconciles per operation, audited reads and writes
per operation, and the steady-state request count are more stable than
latency.

## Rules for performance claims

<Cards min="16rem">

<Card icon="i-lucide-map-pin-off" title="No environment numbers in the repo">

Counts or timings from one machine stay out of docs, comments, and fixtures,
unless the doc explains how to reproduce them. Keep results with the work
that produced them, such as the pull request.

</Card>

<Card icon="i-lucide-sigma" title="Show the spread">

Benchmark docs report sample size and spread (range, standard deviation, or
percentiles), and a relative delta for a before and after comparison.

</Card>

<Card icon="i-lucide-badge-check" title="Name the evidence level">

A public capability claim names its evidence level and links to current
evidence. A live probe is not a support claim, and compilation is not
behavior.

</Card>

</Cards>

The `docs/rigorous-benchmarks` [alint](../tools/alint.md) rule checks benchmark
docs for sample size, spread, relative deltas, and methodology folded into
`<details>` after the headline results. Machines are described as in
[Private data](../contributing.md#private-data).
