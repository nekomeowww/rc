# 单元与集成测试

rc 有两个不需要集群的测试层级：普通测试和 envtest 集成测试。Kind e2e 测试见[端到端测试](e2e.md)。

| 层级 | 命令 | 依赖 | Build tag | 覆盖率文件 |
| --- | --- | --- | --- | --- |
| 普通 | `make test` | 只需 Go | 无 | `cover.out`（以及 `enva/cover.out`） |
| 集成 | `make test-integration` | envtest 二进制，Linux 或 macOS | `integration` | `cover-integration.out` |

覆盖率文件匹配 `.gitignore` 中的 `*.out`，所以不会被提交。

## 普通测试 {#ordinary-tests}

::: code-group

```sh [make]
make test
```

```sh [go test]
go test ./...
cd enva && go test ./...
```

```sh [单个包]
go test ./internal/objects/workspaces/...
go test -run TestRegistryEntries ./apis/kubernetes/metadata/
```

:::

`make test` 先在根 module 中运行 `go test ./... -coverprofile cover.out`，再在 `enva/` 中运行一次，因为一个 module 中的 `./...` 不会覆盖另一个 module。这些测试可以在 Linux、macOS 和 Windows 上运行，不需要 Kubernetes 二进制。使用 fake client 的控制器测试也在这一层。

`pkg/` 下的包应当用竞态检测器测试。Makefile 不会加 `-race`，所以修改 `pkg/` 包时请自己加上：

```sh
go test -race ./pkg/syncx/...
```

## 用 envtest 运行集成测试 {#integration-tests-with-envtest}

需要启动真实 Kubernetes API server 和 etcd 的控制器测试使用 `integration` build tag 和 [envtest](https://book.kubebuilder.io/reference/envtest.html)。

::: code-group

```sh [完整]
make test-integration
```

```sh [跳过代码生成]
make test-integration-run
```

:::

`make test-integration` 会先运行 `manifests`、`generate`、`fmt` 和 `vet`；`make test-integration-run` 跳过这些步骤。两者都会用 `setup-envtest` 把 envtest 二进制下载到 `bin/`，然后运行：

```sh
go test -tags=integration ./internal/controllers/... ./pkg/k8s/reconcilex/... -coverprofile cover-integration.out
```

这些二进制的 Kubernetes 版本（`ENVTEST_K8S_VERSION`）取自 `go.mod` 中 `k8s.io/api` 的版本。该 module 没有 tag 时，需要手动设置。

## Ginkgo、Gomega 与 testify {#ginkgo-gomega-and-testify}

仓库中两种风格都有。沿用所在包已有的风格。

- **testify**（`assert`、`require`）是单元测试的默认选择。`.agents/skills/` 中的 `use-testify` 技能说明了何时用 `require`、何时用 `assert`，以及如何得到有用的失败输出。
- **Ginkgo 与 Gomega** 驱动 envtest 套件。套件在 `suite_test.go` 中启动 API server，例如 `internal/controllers/workspaces/suite_test.go`。e2e 套件同样使用 Ginkgo。

共享 fixture 位于 `internal/testutil/`（`k8stest` 提供 scheme、fake client 和调用计数器；还有 `nettest` 和 `workspacetest`）。要测试控制器的单个阶段，可以用 `reconcilextest.NewPass` 在 fake client 上构造一次 pass；见 [reconcilex](../tools/reconcilex.md#test-a-controller)。

## 测试文件布局 {#test-file-layout}

`make lint` 会运行 `hack/check-test-layout.sh`（也可以用 `make check-test-layout`）。任何没有对应源文件的测试文件都会让它失败。

| 文件 | 允许条件 |
| --- | --- |
| `x_test.go` | 同目录下有 `x.go` |
| `x_integration_test.go` | 同目录下有 `x.go` |
| `x_unix_test.go`、`x_windows_test.go`、`x_linux_test.go`、`x_darwin_test.go` | 同目录下有 `x.go` 或 `x_<os>.go` |
| `suite_test.go`、`main_test.go`、`helpers_test.go`、`helpers_integration_test.go`、`example_test.go`、`export_test.go`、`doc_test.go` | 始终允许 |
| 任意名称 | 目录中没有非测试的 Go 文件（例如 `test/e2e` 这样的纯测试套件） |

`testdata/`、`fixtures/` 目录和 `.alint/` 不在检查范围内。`x.go` 的所有单元测试都放进 `x_test.go`，即使测试位于另一个包；不要按主题拆分测试文件。脚本维护一份允许清单，每个条目都必须附带说明原因的注释。

## 测试命名 {#test-names}

测试函数以被测单元或行为组命名。具体用例写在 `t.Run` 的名称或表格条目中，用一句简短的话描述。

```go
func TestOverlayMountPath(t *testing.T) {
	t.Run("rejects a nested mount path", func(t *testing.T) {
		// ...
	})
}
```

避免用整句话作为测试函数名。

## 回归测试 {#regression-tests}

修 bug 时，先写测试，并确认它因所报告的原因而失败，然后再修代码。在测试上方记录根因，让测试日后依然能自我解释：

```go
// ROOT CAUSE:
//
// What went wrong, and in which code path.
// Behavior before the fix.
//
// How the fix changes it.
// Reference: issue, PR, or review link when one exists.
```

## CI 运行的内容 {#what-ci-runs}

**Tests** 工作流（`.github/workflows/test.yml`）在每个 Pull Request 和推送到 `main` 时运行：

| Job | Runner | 运行内容 |
| --- | --- | --- |
| Run on Windows | `windows-2025` | 构建 `rc-kube` 和 `rcctl`，运行 `go test ./...`，以及 `enva` 的 `go vet` 和部分测试 |
| Run on Ubuntu | `ubuntu-latest` | 检查 `cfval` 生成文件是否最新，然后 `make test` |
| Controller integration tests | `ubuntu-latest` | 使用缓存的 envtest 二进制运行 `make test-integration-run` |

**Lint** 工作流运行 `make lint-config` 和 `make lint`。
