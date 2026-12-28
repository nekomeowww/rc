<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# 端到端测试

端到端套件会创建隔离的 Kind 集群，从当前工作区部署 rc 并执行用例，结束后销毁集群。

> [!WARNING]
> 仅在套件自动创建的隔离 Kind 集群中运行 e2e 测试，切勿指向共享、开发或生产集群。套件会安装与卸载 <KubernetesCRD>CRD</KubernetesCRD>、RBAC 与 <RcManager>Manager</RcManager>，删除 CRD 会清空所有对应自定义资源。

## 两套测试 {#two-suites}

<Cards min="18rem">

<Card icon="i-lucide-container" title="运行时套件" :badges="['make test-e2e']">

`test/e2e`，build tag 为 `e2e`。在真实 Kind <KubernetesNode /> 上运行真实容器。

覆盖 Manager 部署与指标、空闲活动、常驻服务、最长运行时间、<KubernetesPod /> 元数据、优先级、准入拒绝、恢复运行、<TechDocker /> sidecar 与 <RcDevice />。

</Card>

<Card icon="i-lucide-ghost" title="kwok 套件" :badges="['make test-e2e-kwok']">

`test/e2e/kwok`，build tag 为 `e2e_kwok`。通过 [kwok](https://kwok.sigs.k8s.io) 模拟 <KubernetesNode />。

仅覆盖控制器行为：调度放置、<KubernetesPod /> 元数据、优先级、准入拒绝、无 supervisor 时的最长运行时间、<RcRuntimeDefinition /> 与 <KubernetesDRA /> claim，以及大规模并发 <RcWorkspace />。

</Card>

</Cards>

两套套件的边界差异：

- **运行时套件：** 构建 <RcManager>Manager</RcManager>、<RcKube /> 及仅含 shell 的最小 <RcRunnerImage>runner 镜像</RcRunnerImage>（`test/e2e/Dockerfile.runner`），并安装 <KubernetesCSI /> hostpath 驱动以支持 <KubernetesCSIVolumeClone />。Manager 会将当前工作区的 `rc-kube` 与 `tini` 注入每个运行时 <KubernetesPod />，因此每条用例同时验证了二进制注入；采用压缩时钟后全量耗时数分钟。
- **kwok 套件：** 在不带 CSI 驱动的 Kind 集群中安装固定版本的 kwok（`KWOK_VERSION`）。kwok 仅将运行时 <KubernetesPod /> 标为 `Running` 与 `Ready` 而不真正启动容器，无法使用 Pod exec，因此不覆盖依赖 `rc-kube` 的能力（活动追踪、服务、<RcWorkspaceExec /> 与进程历史）。

## 运行套件 {#run-a-suite}

<Steps>

<Step title="安装工具" icon="i-lucide-wrench">

需要 <TechDocker />、<KubernetesKubectl /> 与 [Kind](https://kind.sigs.k8s.io/)。Ginkgo 通过 `go run` 启动，无需单独安装。

</Step>

<Step title="保持 kubeconfig 干净" icon="i-lucide-shield">

`kind create cluster` 会将新 context 写入 `KUBECONFIG` 所指文件。将 `KUBECONFIG` 指向临时文件即可避免污染默认 kubeconfig。套件基于 `config/` 的临时副本部署，不会改动 `config/manager/kustomization.yaml`。

</Step>

<Step title="运行套件" icon="i-lucide-play">

::: code-group

```sh [运行时]
make test-e2e
# 指定其他隔离集群名：
make test-e2e KIND_CLUSTER=rc-test-local
```

```sh [kwok]
make test-e2e-kwok
# 指定其他隔离集群名：
make test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

:::

`make test-e2e` 与 `make test-e2e-kwok` 先运行 `manifests`、`generate`、`fmt` 和 `vet`；带 `-run` 的变体（`make test-e2e-run`、`make test-e2e-kwok-run`）跳过这些前置步骤。

</Step>

<Step title="失败后清理" icon="i-lucide-trash-2">

运行失败或中断可能遗留 Kind 集群，按对应名称精准删除：

::: code-group

```sh [运行时]
make cleanup-test-e2e KIND_CLUSTER=rc-test-local
```

```sh [kwok]
make cleanup-test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

:::

</Step>

</Steps>

## 变量 {#variables}

| 变量 | 默认值 | 作用 |
| --- | --- | --- |
| `KIND_CLUSTER` | `rc-test-e2e` | 运行时套件集群名 |
| `KWOK_KIND_CLUSTER` | `rc-test-e2e-kwok` | kwok 套件集群名 |
| `E2E_PROCS` | `3` | 并行 Ginkgo 进程数 |
| `E2E_SKIP_CLEANUP` | 未设置 | `1` 或 `true` 时结束后保留集群 |
| `E2E_SKIP_IMAGE_BUILD` | 未设置 | `1` 或 `true` 时复用已构建镜像 |
| `E2E_IMAGE_TAG` | 短 commit SHA | 构建并加载的镜像 tag；工作区有未提交改动时追加差异哈希 |
| `KIND_CONFIG` | 空 | 传给 `kind create cluster` 的集群配置文件 |
| `KWOK_VERSION` | `v0.8.0` | kwok 套件安装的 kwok 版本 |
| `CERT_MANAGER_INSTALL_SKIP` | 未设置 | `true` 时跳过 cert-manager 安装 |
| `KUBECTL_KUBERC` | 未设置 | `true` 时重新启用 `kubectl` kuberc（默认禁用以保持隔离） |

超时配置：运行时套件为 `--timeout=45m`，kwok 套件为 `--timeout=30m`。

## CI 运行的内容 {#what-ci-runs}

**E2E Tests** 工作流（`.github/workflows/test-e2e.yml`）在每次 Pull Request 及推送至 `main` 时触发，包含两个 `ubuntu-latest` job：

| Job | 构建 | 运行 |
| --- | --- | --- |
| Run on Ubuntu | 通过 Buildx 构建 controller、<RcKube /> 与 e2e runner 镜像 | `make test-e2e-run` |
| Run on kwok fake Nodes | controller 镜像 | `make test-e2e-kwok-run` |

两个 job 均安装最新版 Kind，并设置 `E2E_SKIP_IMAGE_BUILD=1`、`E2E_IMAGE_TAG=v0.0.1` 与 `E2E_SKIP_CLEANUP=1`——镜像已在前置步骤构建完成，且临时 runner 任务结束后即销毁。

## datad SDK 测试 {#data-plane-sdk-tests}

`test/e2e/dataplane/` 提供无集群模拟器与 SDK 一致性测试套件：

- **本地数据面栈：** 不依赖 <Kubernetes />，直接拉起 Supervisor、`execdserver`、`envdserver` 与 <RcSandboxGateway />（<RcDatad />）。
- **TypeScript 校验：** `test/e2e/dataplane/run.sh` 执行 `pnpm typecheck` 与 `pnpm test:run`。

## 何时运行 e2e {#when-to-run-e2e}

改动涉及控制器、RBAC、部署清单或集群集成时，提交 Pull Request 前必须运行 `make test-e2e`；其余改动通过 lint、单元测试与 `envtest` 集成测试即可。<RcWorkspace /> 生命周期基准同样基于这两套套件运行（[基准测试](benchmarks.md)）。
