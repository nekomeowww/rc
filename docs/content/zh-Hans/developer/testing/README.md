# 单元与集成测试

无需集群即可在本地运行两级测试：普通单元测试与 `envtest` 集成测试。Kind 集群测试见[端到端测试](e2e.md)。

| 层级 | 命令 | 依赖 | Build tag | 覆盖率文件 |
| --- | --- | --- | --- | --- |
| 普通测试 | `make test` | 仅需 <TechGo /> | 无 | `cover.out`（及 `enva/cover.out`） |
| 集成测试 | `make test-integration` | `envtest` 二进制（<TechLinux /> 或 <TechMacOS />） | `integration` | `cover-integration.out` |

覆盖率产物匹配 `.gitignore` 中的 `*.out`，不会被提交。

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

- **双 module 覆盖：** `make test` 依次在根 module 与 `enva/`（<RcEnva />）执行 `go test ./... -coverprofile cover.out`；单 module 内的 `./...` 不会跨越到另一 module。
- **跨平台运行：** 在 <TechLinux />、<TechMacOS /> 和 <TechWindows /> 上均无需 <Kubernetes /> 二进制；基于 fake client 的控制器测试也归属此层。
- **`pkg/` 竞态检测：** Makefile 默认不附加 `-race`，修改 `pkg/` 共享包时请显式开启：

```sh
go test -race ./pkg/syncx/...
```

## 用 envtest 运行集成测试 {#integration-tests-with-envtest}

需要启动真实 <Kubernetes /> API server 与 etcd 的控制器测试使用 `integration` build tag 和 [envtest](https://book.kubebuilder.io/reference/envtest.html)。

::: code-group

```sh [完整]
make test-integration
```

```sh [跳过代码生成]
make test-integration-run
```

:::

- **目标差异：** `make test-integration` 先执行 `manifests`、`generate`、`fmt` 与 `vet`；`make test-integration-run` 跳过前置步骤。
- **二进制准备：** 两者都会通过 `setup-envtest` 将 `envtest` 二进制下载至 `bin/`，随后运行：

```sh
go test -tags=integration ./internal/controllers/... ./pkg/k8s/reconcilex/... -coverprofile cover-integration.out
```

- **版本来源：** `ENVTEST_K8S_VERSION` 默认取自 `go.mod` 中的 `k8s.io/api` 版本；该依赖无 tag 时需手动指定。

## Ginkgo、Gomega 与 testify {#ginkgo-gomega-and-testify}

仓库同时使用两套测试框架，按目标包既有风格保持一致即可：

- **testify**（`assert`、`require`）：单元测试默认选型。何时用 `require` 与 `assert` 及断言诊断写法见 `.agents/skills/` 中的 `use-testify` 技能。
- **Ginkgo 与 Gomega**：驱动 `envtest` 套件（在 `suite_test.go` 中拉起 API server，如 `internal/controllers/workspaces/suite_test.go`）及 e2e 套件。
- **共享 fixture：** `internal/testutil/` 提供 `k8stest`（scheme、fake client 与调用计数器）、`nettest` 及 `workspacetest`。单阶段控制器测试可用 `reconcilextest.NewPass` 基于 fake client 构造 pass（[reconcilex](../tools/reconcilex.md#test-a-controller)）。

## 测试文件布局 {#test-file-layout}

`make lint` 通过 `hack/check-test-layout.sh`（亦可运行 `make check-test-layout`）强制校验源文件与测试文件的配对关系，未配对文件会触发报错：

| 文件 | 允许条件 |
| --- | --- |
| `x_test.go` | 同目录存在 `x.go` |
| `x_integration_test.go` | 同目录存在 `x.go` |
| `x_unix_test.go`、`x_windows_test.go`、`x_linux_test.go`、`x_darwin_test.go` | 同目录存在 `x.go` 或 `x_<os>.go` |
| `suite_test.go`、`main_test.go`、`helpers_test.go`、`helpers_integration_test.go`、`example_test.go`、`export_test.go`、`doc_test.go` | 始终允许 |
| 任意名称 | 目录内无非测试 <TechGo /> 文件（如 `test/e2e` 等纯测试套件） |

配对细则：

- **一源一测：** `x.go` 的全部单元测试统一放入 `x_test.go`（包括外部包测试），不要按主题拆分成多个测试文件。
- **豁免与白名单：** `testdata/`、`fixtures/` 与 `.alint/` 不受检查；脚本白名单中每条豁免必须附带原因注释。

## 测试命名 {#test-names}

测试函数以被测单元或行为组命名，具体场景以短句写在 `t.Run` 名称或表格用例中，避免将整句话塞进函数名：

```go
func TestOverlayMountPath(t *testing.T) {
	t.Run("rejects a nested mount path", func(t *testing.T) {
		// ...
	})
}
```

## 回归测试 {#regression-tests}

修复 bug 时，先编写回归测试并确认其因目标缺陷失败，再修改实现代码。在测试函数上方记录根因，确保后续维护者能直接理解上下文：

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

**Tests** 工作流（`.github/workflows/test.yml`）在每次 Pull Request 及推送至 `main` 时触发：

| Job | Runner | 运行内容 |
| --- | --- | --- |
| Run on Windows | `windows-2025` | 构建 <RcKube /> 与 <Rcctl />，运行 `go test ./...`，并执行 <RcEnva /> 的 `go vet` 及部分测试 |
| Run on Ubuntu | `ubuntu-latest` | 校验 `cfval` 生成文件是否为最新，随后执行 `make test` |
| Controller integration tests | `ubuntu-latest` | 复用缓存的 `envtest` 二进制运行 `make test-integration-run` |

**Lint** 工作流执行 `make lint-config` 与 `make lint`。
