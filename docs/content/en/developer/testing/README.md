# Unit & Integration Tests

Two cluster-free test suites cover rc locally: ordinary unit tests and `envtest` integration tests. For Kind cluster suites, see [End-to-End Tests](e2e.md).

| Level | Command | Needs | Build tag | Coverage file |
| --- | --- | --- | --- | --- |
| Ordinary | `make test` | <TechGo /> only | none | `cover.out` (and `enva/cover.out`) |
| Integration | `make test-integration` | `envtest` binaries (<TechLinux /> or <TechMacOS />) | `integration` | `cover-integration.out` |

Coverage outputs match `*.out` in `.gitignore` and are never committed.

## Ordinary tests {#ordinary-tests}

::: code-group

```sh [make]
make test
```

```sh [go test]
go test ./...
cd enva && go test ./...
```

```sh [one package]
go test ./internal/objects/workspaces/...
go test -run TestRegistryEntries ./apis/kubernetes/metadata/
```

:::

- **Module coverage:** `make test` runs `go test ./... -coverprofile cover.out` in the root module and again in `enva/` (<RcEnva />), because `./...` never crosses module boundaries.
- **Portability:** Runs on <TechLinux />, <TechMacOS />, and <TechWindows /> with no <Kubernetes /> binaries; fake-client controller tests live here too.
- **Race detector for `pkg/`:** The Makefile omits `-race`; pass it explicitly whenever modifying shared packages under `pkg/`:

```sh
go test -race ./pkg/syncx/...
```

## Integration tests with envtest {#integration-tests-with-envtest}

Controller tests that require a real <Kubernetes /> API server and etcd use the `integration` build tag and [envtest](https://book.kubebuilder.io/reference/envtest.html).

::: code-group

```sh [full]
make test-integration
```

```sh [skip codegen]
make test-integration-run
```

:::

- **Target difference:** `make test-integration` runs `manifests`, `generate`, `fmt`, and `vet` first; `make test-integration-run` skips them.
- **Binary provisioning:** Both download `envtest` binaries into `bin/` via `setup-envtest` and execute:

```sh
go test -tags=integration ./internal/controllers/... ./pkg/k8s/reconcilex/... -coverprofile cover-integration.out
```

- **Version pinning:** `ENVTEST_K8S_VERSION` defaults to the `k8s.io/api` version in `go.mod`; override it explicitly if that module is untagged.

## Ginkgo, Gomega, and testify {#ginkgo-gomega-and-testify}

Both test frameworks exist in the repository—match whatever the target package already uses:

- **testify** (`assert`, `require`): default for unit tests. See the `use-testify` skill in `.agents/skills/` for `require` vs `assert` guidance and diagnostic assertions.
- **Ginkgo and Gomega**: drives `envtest` suites (booting the API server in `suite_test.go`, e.g., `internal/controllers/workspaces/suite_test.go`) as well as the e2e suites.
- **Shared fixtures:** `internal/testutil/` provides `k8stest` (scheme, fake client, call counters), `nettest`, and `workspacetest`. For single-phase controller tests, `reconcilextest.NewPass` builds a pass over a fake client ([reconcilex](../tools/reconcilex.md#test-a-controller)).

## Test file layout {#test-file-layout}

`make lint` enforces source-to-test pairing via `hack/check-test-layout.sh` (`make check-test-layout`). Unpaired test files fail lint:

| File | Allowed when |
| --- | --- |
| `x_test.go` | `x.go` exists in the same directory |
| `x_integration_test.go` | `x.go` exists in the same directory |
| `x_unix_test.go`, `x_windows_test.go`, `x_linux_test.go`, `x_darwin_test.go` | `x.go` or `x_<os>.go` exists in the same directory |
| `suite_test.go`, `main_test.go`, `helpers_test.go`, `helpers_integration_test.go`, `example_test.go`, `export_test.go`, `doc_test.go` | Always |
| Any name | Directory has no non-test <TechGo /> files (test-only suites like `test/e2e`) |

Pairing rules:

- **One test file per source file:** Place all unit tests for `x.go` in `x_test.go`, even for external-package tests; do not split tests into topic files.
- **Exclusions & allowlist:** `testdata/`, `fixtures/`, and `.alint/` are skipped. Any entry added to the script's allowlist must carry an explanatory comment.

## Test names {#test-names}

Name test functions after the unit or behavior group; put individual cases in `t.Run` names or table entries as short sentences instead of writing sentence-long function names:

```go
func TestOverlayMountPath(t *testing.T) {
	t.Run("rejects a nested mount path", func(t *testing.T) {
		// ...
	})
}
```

## Regression tests {#regression-tests}

When fixing a bug, write the failing test first and verify it reproduces the reported failure before changing implementation code. Document the root cause above the test so it remains self-explanatory:

```go
// ROOT CAUSE:
//
// What went wrong, and in which code path.
// Behavior before the fix.
//
// How the fix changes it.
// Reference: issue, PR, or review link when one exists.
```

## What CI runs {#what-ci-runs}

The **Tests** workflow (`.github/workflows/test.yml`) runs on every pull request and push to `main`:

| Job | Runner | Runs |
| --- | --- | --- |
| Run on Windows | `windows-2025` | Builds <RcKube /> and <Rcctl />, runs `go test ./...`, and runs `go vet` plus a subset of <RcEnva /> tests |
| Run on Ubuntu | `ubuntu-latest` | Verifies `cfval` generated files are up to date, then runs `make test` |
| Controller integration tests | `ubuntu-latest` | Runs `make test-integration-run` with cached `envtest` binaries |

The **Lint** workflow runs `make lint-config` and `make lint`.
