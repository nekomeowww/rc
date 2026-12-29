# test

Verification suites beyond package-local unit tests: import-boundary enforcement, Kind end-to-end tests, KWOK scale/controller tests, and lifecycle benchmarks.

## Suites

| Directory | Build tag | Make target | What it verifies |
| --- | --- | --- | --- |
| `test/arch/` | *(none)* | `make lint-arch` | Enforces package and binary import zones across `linux`, `darwin`, and `windows` (`boundaries_test.go`). Fails on both new violations and stale exceptions. |
| `test/e2e/` | `e2e` | `make test-e2e` | Real-container suite on a disposable Kind cluster with CSI hostpath cloning: manager deployment, `rc-kube` injection, idle activity, resident services, `maxRunDuration`, resize, resume, and Data Plane (`e2e/dataplane`). |
| `test/e2e/kwok/` | `e2e_kwok` | `make test-e2e-kwok` | Controller-only suite on [KWOK](https://kwok.sigs.k8s.io) fake Nodes (no real containers or Pod exec): scheduling placement, metadata, admission, `maxRunDuration`, and high-fan-out Workspaces. |
| `test/bench/`, `test/e2e/bench/` | `e2e` / `e2e_kwok` | `make bench-e2e-kind`, `make bench-e2e-kwok` | Audited Workspace lifecycle latency benchmarks and report generation (`test/bench/report`). |
| `test/utils/` | *(shared)* | — | Shared cluster, Ginkgo, and benchmark helpers used by the E2E suites. |

## Running tests

```sh
# Fast, offline checks (no cluster or envtest required):
make test
make lint-arch

# Controller integration tests using envtest (Linux / macOS):
make test-integration

# Isolated Kind E2E suites (never run against a dev/prod cluster):
make test-e2e KIND_CLUSTER=rc-test-local
make test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

If an interrupted E2E run leaves a Kind cluster behind, remove it explicitly:

```sh
make cleanup-test-e2e KIND_CLUSTER=rc-test-local
make cleanup-test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

See [Testing Documentation](../docs/content/en/developer/testing/README.md) and [`CONTRIBUTING.md`](../CONTRIBUTING.md#run-tests) for full details.
