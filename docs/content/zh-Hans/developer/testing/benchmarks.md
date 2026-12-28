# 基准测试

rc 的性能测试分为两层：紧邻库代码的 <TechGo /> 微基准，以及在开启审计的 Kind 集群中驱动 <RcManager>Manager</RcManager> 的 <RcWorkspace /> 生命周期基准。

## Go 微基准 {#go-micro-benchmarks}

微基准是普通 `_test.go` 文件中的 `func BenchmarkX(b *testing.B)`，用于测量纯函数开销（如计算 <KubernetesPod /> claim 哈希或合并 <KubernetesRuntimeClass /> 覆盖项）：

| 包 | 基准 |
| --- | --- |
| `pkg/k8s/reconcilex` | `BenchmarkReconcileHooks` |
| `pkg/k8s/resourceclaim` | `BenchmarkBuildGPUTemplate`、`BenchmarkHashForPod` |
| `pkg/k8s/podresize` | `BenchmarkNonResizableResources`、`BenchmarkInPlaceResourcesEqual` |
| `pkg/k8s/runtimedef` | `BenchmarkResolveDefault`、`BenchmarkApplyOverride` |
| `pkg/needy` | `BenchmarkComposeLaunchProfiles`、`BenchmarkBridgeDialEndpoint` |

微基准未封装 Make target，直接使用 `go test` 运行（`-run '^$'` 跳过单元测试）：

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

遵循既有写法，使用 `b.Loop()` 编写基准循环：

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

对比两个版本时，在同一台机器上用相同 `-count` 分别运行并输出到文件，再以 [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat) 等统计工具比对（仓库未固定比较工具版本）。

## Workspace 生命周期基准 {#workspace-lifecycle-benchmark}

生命周期基准通过带 `bench` 标签的 Ginkgo 用例对比不同 Manager 版本的调谐开销。方法论见 [`2026-12-24-lifecycle-benchmark-note.md`](../../../../ai/references/workspaces/2026-12-24-lifecycle-benchmark-note.md)。

| 用例文件 | Node | 隔离对象 |
| --- | --- | --- |
| `test/e2e/kwok/bench_test.go` | kwok 模拟 <KubernetesNode /> | 控制器开销；<KubernetesPod /> 不启动容器即变为 Ready |
| `test/e2e/bench_test.go` | 真实 Kind <KubernetesNode /> | 含真实运行时 <KubernetesPod /> 的端到端路径 |

基准驱动、指标/审计解析器与报告生成器位于 `test/utils/bench`。用例仅在 `RC_BENCH=1` 时执行（Make target 自动设置），普通 e2e 不会触发。

### 变体 {#variants}

| 变体 | Workspace 数 | 负载内容 |
| --- | --- | --- |
| `sequential` | 1 | `BENCH_CYCLES` 轮创建、挂起、唤醒、删除 |
| `concurrent` | `BENCH_CONCURRENCY` | 同上循环，所有 <RcWorkspace /> 同步推进各阶段 |
| `steady` | `BENCH_STEADY_COUNT` | Ready 状态的 <RcWorkspace /> 保持 `BENCH_STEADY_SECONDS` 秒无变更 |

默认参数：5 轮循环、5 个并发 Workspace，以及 3 个稳态 Workspace 持续 60 秒。

### 测量内容 {#what-it-measures}

- **延迟：** 从 API 写入到经由 <RcWorkspace /> watch 观测到目标状态的耗时，按阶段统计 p50、p95 与最大值。
- **Manager 指标：** 每阶段前后抓取 `controller_runtime_reconcile_total`、调谐错误与耗时、工作队列入队/重试/深度/排队时间，以及 `rest_client_requests_total`。
- **API server 请求：** 从基准集群审计日志中筛选 Manager <KubernetesServiceAccount /> 的请求；被审计到的 `get` 或 `list` 即非缓存读取（缓存命中不会到达 API server）。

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

- **集群生命周期：** Target 基于 `test/e2e/bench/kind-audit.yaml` 创建带审计的 Kind 集群（`rc-bench-kwok` 或 `rc-bench-kind`），以单个 Ginkgo 进程跑完用例后自动销毁，除非设置了 `E2E_SKIP_CLEANUP`。`make setup-bench-e2e-kwok` 与 `make setup-bench-e2e-kind` 仅创建集群并打印建群耗时。
- **输出产物：** 结果写入 `bin/bench/<kwok|kind>/results.json`（每阶段原始延迟与指标差值）和 `results.md`（汇总表），可通过 `BENCH_OUTPUT_DIR` 覆盖根目录。

### 比较两个版本 {#compare-two-revisions}

在同一台主机上对两个版本运行相同 target 并比对 `results.json`。每次操作的调谐次数、审计读写次数以及稳态请求数比端到端延迟更稳定、噪声更小。

## 性能结论的规则 {#rules-for-performance-claims}

<Cards min="16rem">

<Card icon="i-lucide-map-pin-off" title="仓库不留单机实测数">

单台机器测得的计数与耗时不写入文档、注释或 fixture，除非文档附带完整复现方法；将实测结果留在对应 Pull Request 中。

</Card>

<Card icon="i-lucide-sigma" title="给出离散程度">

基准报告须注明样本量与离散程度（范围、标准差或分位数），前后对比须提供相对变化幅度。

</Card>

<Card icon="i-lucide-badge-check" title="标明证据等级">

公开能力声明须标明证据等级并附当前证据链接。单次在线探测不等同于正式支持，编译通过也不代表运行时行为正确。

</Card>

</Cards>

[alint](../tools/alint.md) 的 `docs/rigorous-benchmarks` 规则会检查基准文档是否包含样本量、离散程度、相对变化，以及是否将方法说明折叠在主要结果之后的 `<details>` 中。测试机器描述遵循[隐私数据](../contributing.md#private-data)。
