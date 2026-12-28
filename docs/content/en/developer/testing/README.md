# Unit & Integration Tests

rc has two test levels that run without a cluster: ordinary tests and envtest
integration tests. Kind e2e tests are on [End-to-End Tests](e2e.md).

| Level | Command | Needs | Build tag | Coverage file |
| --- | --- | --- | --- | --- |
| Ordinary | `make test` | Go only | none | `cover.out` (and `enva/cover.out`) |
| Integration | `make test-integration` | envtest binaries, Linux or macOS | `integration` | `cover-integration.out` |

Coverage files match `*.out` in `.gitignore`, so they are never committed.

## Ordinary tests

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

`make test` runs `go test ./... -coverprofile cover.out` in the root module
and again in `enva/`, because `./...` in one module never reaches the other.
These tests run on Linux, macOS, and Windows without Kubernetes binaries.
Controller tests that use a fake client stay in this suite.

`pkg/` packages are meant to be tested with the race detector. The Makefile
does not add `-race`, so pass it yourself when you change a `pkg/` package:

```sh
go test -race ./pkg/syncx/...
```

## Integration tests with envtest

Controller tests that start a real Kubernetes API server and etcd use the
`integration` build tag and
[envtest](https://book.kubebuilder.io/reference/envtest.html).

::: code-group

```sh [full]
make test-integration
```

```sh [skip codegen]
make test-integration-run
```

:::

`make test-integration` runs `manifests`, `generate`, `fmt`, and `vet` first.
`make test-integration-run` skips them. Both download the envtest binaries
into `bin/` with `setup-envtest` and run:

```sh
go test -tags=integration ./internal/controllers/... ./pkg/k8s/reconcilex/... -coverprofile cover-integration.out
```

The Kubernetes version of the binaries (`ENVTEST_K8S_VERSION`) comes from the
`k8s.io/api` version in `go.mod`. Set it yourself when that module has no
tag.

## Ginkgo, Gomega, and testify

Both styles are in the repository. Pick the one the package already uses.

- **testify** (`assert`, `require`) is the default for unit tests. The
  `use-testify` skill in `.agents/skills/` explains when to use `require`
  versus `assert` and how to get useful failure output.
- **Ginkgo and Gomega** drive the envtest suites. A suite starts the API
  server in `suite_test.go`, for example
  `internal/controllers/workspaces/suite_test.go`. The e2e suites use Ginkgo
  too.

Shared fixtures live in `internal/testutil/` (`k8stest` for a scheme, fake
client, and call counters; `nettest`; `workspacetest`). To test one phase of a
controller, `reconcilextest.NewPass` builds a pass over a fake client; see
[reconcilex](../tools/reconcilex.md#test-a-controller).

## Test file layout

`make lint` runs `hack/check-test-layout.sh` (also `make check-test-layout`).
It fails on any test file that does not pair with a source file.

| File | Allowed when |
| --- | --- |
| `x_test.go` | `x.go` is in the same directory |
| `x_integration_test.go` | `x.go` is in the same directory |
| `x_unix_test.go`, `x_windows_test.go`, `x_linux_test.go`, `x_darwin_test.go` | `x.go` or `x_<os>.go` is in the same directory |
| `suite_test.go`, `main_test.go`, `helpers_test.go`, `helpers_integration_test.go`, `example_test.go`, `export_test.go`, `doc_test.go` | Always |
| Any name | The directory has no non-test Go files (a test-only suite such as `test/e2e`) |

`testdata/` and `fixtures/` directories and `.alint/` are not checked. Put
every unit test of `x.go` in `x_test.go`, even when the test is in another
package; do not split tests into topic files. The script keeps an allowlist,
and every entry needs a comment with its reason.

## Test names

Name the test function after the unit or behavior group. Put the specific
case in the `t.Run` name or the table entry, as a short sentence.

```go
func TestOverlayMountPath(t *testing.T) {
	t.Run("rejects a nested mount path", func(t *testing.T) {
		// ...
	})
}
```

Avoid test function names that are whole sentences.

## Regression tests

For a bug, write the test first and watch it fail for the reported reason.
Then fix the code. Above the test, record the root cause so the test still
explains itself later:

```go
// ROOT CAUSE:
//
// What went wrong, and in which code path.
// Behavior before the fix.
//
// How the fix changes it.
// Reference: issue, PR, or review link when one exists.
```

## What CI runs

The **Tests** workflow (`.github/workflows/test.yml`) runs on every pull
request and on pushes to `main`:

| Job | Runner | Runs |
| --- | --- | --- |
| Run on Windows | `windows-2025` | Builds `rc-kube` and `rcctl`, `go test ./...`, and `go vet` plus a subset of `enva` tests |
| Run on Ubuntu | `ubuntu-latest` | Checks that the `cfval` generated files are current, then `make test` |
| Controller integration tests | `ubuntu-latest` | `make test-integration-run` with cached envtest binaries |

The **Lint** workflow runs `make lint-config` and `make lint`.
