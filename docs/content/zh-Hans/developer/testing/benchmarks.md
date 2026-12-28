# 基准测试

rc 有两类基准：与代码放在一起的 Go 微基准，以及在 Kind 集群中运行 Manager 的 Workspace 生命周期基准。

## Go 微基准 {#go-micro-benchmarks}

微基准是位于普通 `_test.go` 文件中的 `func BenchmarkX(b *testing.B)`，测量单个纯函数，例如对 Pod 的 claim 求哈希，或合并 RuntimeClass 覆盖项。目前包含基准的包：

| 包 | 基准 |
| --- | --- |
| `pkg/k8s/reconcilex` | `BenchmarkReconcileHooks` |
| `pkg/k8s/resourceclaim` | `BenchmarkBuildGPUTemplate`、`BenchmarkHashForPod` |
| `pkg/k8s/podresize` | `BenchmarkNonResizableResources`、`BenchmarkInPlaceResourcesEqual` |
| `pkg/k8s/runtimedef` | `BenchmarkResolveDefault`、`BenchmarkApplyOverride` |
| `pkg/needy` | `BenchmarkComposeLaunchProfiles`、`BenchmarkBridgeDialEndpoint` |

它们没有 make target，直接用 `go test` 运行：

::: code-group

```sh [单个包]
go test -run '^$' -bench . -benchmem ./pkg/k8s/resourceclaim/
```

```sh [单个基准]
go test -run '^$' -bench '^BenchmarkHashForPod$' -benchmem ./pkg/k8s/resourceclaim/
```

```sh [重复运行以便比较]
go test -run '^$' -bench . -benchmem -count 10 ./pkg/k8s/podresize/ > new.txt
```

:::

`-run '^$'` 会跳过普通测试。像现有基准一样，用 `b.Loop()` 编写循环：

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

比较两个版本时，在同一台机器上对每个版本用 `-count` 运行相同命令，再用 [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) 之类的工具比较两份输出。仓库没有固定 benchstat 或其他比较工具的版本。

## Workspace 生命周期基准 {#workspace-lifecycle-benchmark}

生命周期基准用于比较两个 Manager 版本的调谐开销，它的 Ginkgo 用例带有 `bench` 标签。方法说明见 [`2026-12-24-lifecycle-benchmark-note.md`](../../../../ai/references/workspaces/2026-12-24-lifecycle-benchmark-note.md)。

| 用例文件 | Node | 隔离的对象 |
| --- | --- | --- |
| `test/e2e/kwok/bench_test.go` | kwok 模拟 Node | 控制器开销；Pod 不启动容器就变为 Ready |
| `test/e2e/bench_test.go` | Kind Node | 带真实运行时 Pod 的完整路径 |

驱动、指标与审计解析器以及报告生成器位于 `test/utils/bench`。用例只在设置了 `RC_BENCH=1` 时运行，所以普通 e2e 会跳过它们。make target 会替你设置。

### 变体 {#variants}

| 变体 | Workspace 数 | 内容 |
| --- | --- | --- |
| `sequential` | 1 | `BENCH_CYCLES` 轮创建、挂起、唤醒、删除 |
| `concurrent` | `BENCH_CONCURRENCY` | 同样的循环，所有 Workspace 同时经历每个阶段 |
| `steady` | `BENCH_STEADY_COUNT` | Ready 的 Workspace 保持不变 `BENCH_STEADY_SECONDS` 秒 |

默认值是 5 轮、5 个并发 Workspace，以及 3 个 Workspace 持续 60 秒。

### 测量内容 {#what-it-measures}

- **延迟**：从 API 写入到通过 Workspace watch 观察到目标状态的时间，按阶段给出 p50、p95 和最大值。
- **Manager 指标**：在每个阶段前后抓取：`controller_runtime_reconcile_total`、调谐错误与耗时、工作队列的加入数、重试数、深度和排队时间，以及 `rest_client_requests_total`。
- **API server 请求**：从基准集群的审计日志中读取 Manager ServiceAccount 发出的请求。被审计到的 `get` 或 `list` 就是非缓存读取，因为缓存读取不会到达 API server。

### 运行 {#run-it}

::: code-group

```sh [kwok]
make bench-e2e-kwok
```

```sh [Kind]
make bench-e2e-kind
```

```sh [短跑并保留集群]
BENCH_CYCLES=2 BENCH_STEADY_SECONDS=20 E2E_SKIP_CLEANUP=1 make bench-e2e-kwok
```

```sh [在保留的集群上重跑]
E2E_SKIP_IMAGE_BUILD=1 E2E_SKIP_CLEANUP=1 make bench-e2e-kwok
```

:::

这些 target 会根据 `test/e2e/bench/kind-audit.yaml` 创建一个开启审计的 Kind 集群（`rc-bench-kwok` 或 `rc-bench-kind`），用单个 Ginkgo 进程运行用例，并在未设置 `E2E_SKIP_CLEANUP` 时删除集群。`make setup-bench-e2e-kwok` 和 `make setup-bench-e2e-kind` 只创建集群，并打印耗时。

结果写入 `bin/bench/<kwok|kind>/results.json` 和 `results.md`。`BENCH_OUTPUT_DIR` 可以修改基础目录。JSON 包含每个阶段的原始延迟和指标差值；Markdown 包含汇总表。

### 比较两个版本 {#compare-two-revisions}

在同一台机器上对每个版本运行相同的 target，再比较两份 `results.json`。每次操作的调谐次数、每次操作被审计的读写次数，以及稳态请求数，比延迟更稳定。

## 性能结论的规则 {#rules-for-performance-claims}

<Cards min="16rem">

<Card icon="i-lucide-map-pin-off" title="仓库里不放环境数据">

在某台机器上测得的数量或耗时不写进文档、注释或 fixture，除非文档说明了如何复现。结果和产生它的工作放在一起，例如 Pull Request。

</Card>

<Card icon="i-lucide-sigma" title="给出离散程度">

基准文档要写明样本量和离散程度（范围、标准差或分位数），前后对比时给出相对变化。

</Card>

<Card icon="i-lucide-badge-check" title="写明证据等级">

公开的能力声明要写明证据等级并链接到当前证据。一次在线探测不等于支持声明，能编译也不等于行为正确。

</Card>

</Cards>

`docs/rigorous-benchmarks` 这条 [alint](../tools/alint.md) 规则会检查基准文档是否写明样本量、离散程度、相对变化，以及是否把方法说明折叠在 `<details>` 中、放在主要结果之后。机器的描述方式见[隐私数据](../contributing.md#private-data)。
