# Benchmarks

Performance work in rc uses two layers: <TechGo /> micro-benchmarks colocated with library code, and a <RcWorkspace /> lifecycle benchmark driving the <RcManager>manager</RcManager> inside an audited Kind cluster.

## Go micro-benchmarks {#go-micro-benchmarks}

Micro-benchmarks are standard `func BenchmarkX(b *testing.B)` functions in `_test.go` files measuring pure functions (such as hashing <KubernetesPod /> claims or merging <KubernetesRuntimeClass /> overrides):

| Package | Benchmarks |
| --- | --- |
| `pkg/k8s/reconcilex` | `BenchmarkReconcileHooks` |
| `pkg/k8s/resourceclaim` | `BenchmarkBuildGPUTemplate`, `BenchmarkHashForPod` |
| `pkg/k8s/podresize` | `BenchmarkNonResizableResources`, `BenchmarkInPlaceResourcesEqual` |
| `pkg/k8s/runtimedef` | `BenchmarkResolveDefault`, `BenchmarkApplyOverride` |
| `pkg/needy` | `BenchmarkComposeLaunchProfiles`, `BenchmarkBridgeDialEndpoint` |

No Make target wraps them—invoke `go test` directly (`-run '^$'` skips unit tests):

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

Write benchmark loops with `b.Loop()`, matching existing benchmarks:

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

To compare two revisions, run the same `-count` command on both revisions on the same machine and diff the outputs with a statistical tool such as [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) (not pinned in this repository).

## Workspace lifecycle benchmark {#workspace-lifecycle-benchmark}

The lifecycle benchmark measures reconcile cost across manager revisions using Ginkgo specs labeled `bench`. Methodology: [`2026-12-24-lifecycle-benchmark-note.md`](../../../../ai/references/workspaces/2026-12-24-lifecycle-benchmark-note.md).

| Spec file | Nodes | Isolates |
| --- | --- | --- |
| `test/e2e/kwok/bench_test.go` | kwok simulated <KubernetesNode>Nodes</KubernetesNode> | Controller overhead; <KubernetesPod>Pods</KubernetesPod> reach Ready without starting containers |
| `test/e2e/bench_test.go` | Real Kind <KubernetesNode /> | End-to-end path with real runtime <KubernetesPod>Pods</KubernetesPod> |

The driver, metric/audit parsers, and report writer live in `test/utils/bench`. Specs execute only when `RC_BENCH=1` is set (automatically set by the Make targets), so ordinary e2e runs skip them.

### Variants {#variants}

| Variant | Workspaces | Workload |
| --- | --- | --- |
| `sequential` | 1 | `BENCH_CYCLES` loops of create, suspend, wake, delete |
| `concurrent` | `BENCH_CONCURRENCY` | Same loops with all <RcWorkspace>Workspaces</RcWorkspace> advancing through each phase together |
| `steady` | `BENCH_STEADY_COUNT` | Ready <RcWorkspace>Workspaces</RcWorkspace> held unchanged for `BENCH_STEADY_SECONDS` |

Defaults: 5 cycles, 5 concurrent Workspaces, and 3 steady Workspaces for 60 seconds.

### What it measures {#what-it-measures}

- **Latency:** API write to observed target state on a <RcWorkspace /> watch—reported as p50, p95, and max per phase.
- **Manager metrics:** Scraped before and after each phase—`controller_runtime_reconcile_total`, reconcile errors and duration, work-queue adds/retries/depth/latency, and `rest_client_requests_total`.
- **API server requests:** Extracted from the benchmark cluster audit log for the manager's <KubernetesServiceAccount />. Any audited `get` or `list` is an uncached read, because cached reads never hit the API server.

### Run it {#run-it}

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

- **Cluster lifecycle:** Targets provision an audited Kind cluster from `test/e2e/bench/kind-audit.yaml` (`rc-bench-kwok` or `rc-bench-kind`), run specs with a single Ginkgo worker, and tear down the cluster unless `E2E_SKIP_CLEANUP` is set. `make setup-bench-e2e-kwok` and `make setup-bench-e2e-kind` only create the cluster and print setup time.
- **Artifacts:** Reports write to `bin/bench/<kwok|kind>/results.json` (per-phase raw latencies and metric deltas) and `results.md` (summary tables). Override the base path with `BENCH_OUTPUT_DIR`.

### Compare two revisions {#compare-two-revisions}

Run the identical target on each revision on the same host and diff the two `results.json` files. Reconciles per operation, audited reads/writes per operation, and steady-state request counts are far less noisy than wall-clock latency.

## Rules for performance claims {#rules-for-performance-claims}

<Cards min="16rem">

<Card icon="i-lucide-map-pin-off" title="No environment numbers in the repo">

Keep single-machine counts and timings out of docs, comments, and fixtures unless the doc explains how to reproduce them. Attach results to the pull request that produced them.

</Card>

<Card icon="i-lucide-sigma" title="Show the spread">

Benchmark reports state sample size and dispersion (range, standard deviation, or percentiles), plus relative deltas for before/after comparisons.

</Card>

<Card icon="i-lucide-badge-check" title="Name the evidence level">

Public capability claims specify their evidence level and link to current evidence. A live probe is not a support claim, and compilation is not runtime behavior.

</Card>

</Cards>

The `docs/rigorous-benchmarks` [alint](../tools/alint.md) rule verifies sample size, dispersion, relative deltas, and methodology folded inside `<details>` after headline results. Describe hardware following [Private data](../contributing.md#private-data).
