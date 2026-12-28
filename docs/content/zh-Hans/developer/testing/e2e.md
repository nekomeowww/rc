<script setup>
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'
</script>

# 端到端测试

e2e 套件把 rc 部署到一个全新的 Kind 集群中进行测试。每个套件都会创建自己的集群，使用完后删除。

> [!WARNING]
> 只在套件自己创建的隔离 Kind 集群上运行 e2e 测试，绝不要对开发或生产集群运行。套件会安装 CRD、RBAC 和 Manager，而删除 CRD 会删除所有对应的自定义资源。

## 两套测试 {#two-suites}

<Cards min="18rem">

<Card icon="i-lucide-container" title="运行时套件" :badges="['make test-e2e']">

`test/e2e`，build tag `e2e`。在真实的 Kind Node 上运行真实容器。

覆盖 Manager 部署与指标、空闲活动、常驻服务、最长运行时间、Pod 元数据、优先级、准入拒绝、恢复运行、Docker sidecar 以及 Device。

</Card>

<Card icon="i-lucide-ghost" title="kwok 套件" :badges="['make test-e2e-kwok']">

`test/e2e/kwok`，build tag `e2e_kwok`。使用 [kwok](https://kwok.sigs.k8s.io) 模拟的 Node。

只覆盖控制器行为：调度、Pod 元数据、优先级、准入拒绝、没有 supervisor 时的最长运行时间、RuntimeDefinition 与 DRA claim，以及同时运行大量 Workspace。

</Card>

</Cards>

**运行时套件**会构建 Manager 镜像、`rc-kube` 镜像，以及基于 `test/e2e/Dockerfile.runner` 的最小 runner 镜像（里面只有一个 shell）。Manager 会把当前检出中的 `rc-kube` 和 `tini` 注入每个运行时 Pod，所以每个用例也顺带测试了注入。套件会安装 CSI hostpath 驱动以支持 PVC 克隆。用例使用很短的时钟，整套需要几分钟。

**kwok 套件**把固定版本的 kwok（`KWOK_VERSION`）安装到一个不带 CSI 驱动的 Kind 集群中。kwok 会把运行时 Pod 标记为 Running 和 Ready，但不会启动任何容器，Pod exec 也不可用。因此它无法测试依赖 `rc-kube` 的功能：活动、服务、WorkspaceExec 或历史。

## 运行套件 {#run-a-suite}

<Steps>

<Step title="安装工具" icon="i-lucide-wrench">

需要 Docker、`kubectl` 和 [Kind](https://kind.sigs.k8s.io/)。Ginkgo 通过 `go run` 运行，无需安装。

</Step>

<Step title="保持 kubeconfig 干净" icon="i-lucide-shield">

`kind create cluster` 会把新 context 写入 `KUBECONFIG` 选中的 kubeconfig。如果不想改动默认 kubeconfig，运行命令时把 `KUBECONFIG` 指向一个临时文件。套件从 `config/` 的临时副本部署，所以一次运行不会修改 `config/manager/kustomization.yaml`。

</Step>

<Step title="运行套件" icon="i-lucide-play">

::: code-group

```sh [运行时]
make test-e2e
# 使用另一个隔离集群名：
make test-e2e KIND_CLUSTER=rc-test-local
```

```sh [kwok]
make test-e2e-kwok
# 使用另一个隔离集群名：
make test-e2e-kwok KWOK_KIND_CLUSTER=rc-test-kwok-local
```

:::

`make test-e2e` 和 `make test-e2e-kwok` 会先运行 `manifests`、`generate`、`fmt` 和 `vet`。带 `-run` 的版本（`make test-e2e-run`、`make test-e2e-kwok-run`）跳过这一步。

</Step>

<Step title="失败后清理" icon="i-lucide-trash-2">

运行失败或被中断时，集群可能会残留。删除那个确切的集群：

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
| `KIND_CLUSTER` | `rc-test-e2e` | 运行时套件的集群名 |
| `KWOK_KIND_CLUSTER` | `rc-test-e2e-kwok` | kwok 套件的集群名 |
| `E2E_PROCS` | `3` | 并行的 Ginkgo 进程数 |
| `E2E_SKIP_CLEANUP` | 未设置 | `1` 或 `true` 时运行后保留集群 |
| `E2E_SKIP_IMAGE_BUILD` | 未设置 | `1` 或 `true` 时使用已构建好的镜像 |
| `E2E_IMAGE_TAG` | 短 commit SHA | 套件构建并加载的镜像 tag；工作区有未提交改动时会追加改动的哈希 |
| `KIND_CONFIG` | 空 | 传给 `kind create cluster` 的 Kind 集群配置文件 |
| `KWOK_VERSION` | `v0.8.0` | kwok 套件使用的 kwok 版本 |
| `CERT_MANAGER_INSTALL_SKIP` | 未设置 | `true` 时跳过 cert-manager 安装 |
| `KUBECTL_KUBERC` | 未设置 | `true` 时重新启用 kubectl kuberc；套件为了隔离默认关闭它 |

运行时套件使用 `--timeout=45m`，kwok 套件使用 `--timeout=30m`。

## CI 运行的内容 {#what-ci-runs}

**E2E Tests** 工作流（`.github/workflows/test-e2e.yml`）在每个 Pull Request 和推送到 `main` 时运行，包含两个 `ubuntu-latest` job：

| Job | 构建 | 运行 |
| --- | --- | --- |
| Run on Ubuntu | 用 Buildx 构建 controller、`rc-kube` 和 e2e runner 镜像 | `make test-e2e-run` |
| Run on kwok fake Nodes | controller 镜像 | `make test-e2e-kwok-run` |

两个 job 都会安装最新的 Kind，并设置 `E2E_SKIP_IMAGE_BUILD=1`、`E2E_IMAGE_TAG=v0.0.1` 和 `E2E_SKIP_CLEANUP=1`，因为镜像已经构建好，而 runner 用完即弃。

## datad SDK 测试 {#data-plane-sdk-tests}

`test/e2e/dataplane/` 包含一个模拟器和 SDK 一致性测试。模拟器在没有 Kubernetes 集群的情况下启动本地 datad 栈（Supervisor、`execdserver`、`envdserver` 和 Sandbox Gateway）。`test/e2e/dataplane/run.sh` 用 `pnpm typecheck` 和 `pnpm test:run` 运行 TypeScript 检查。

## 何时运行 e2e {#when-to-run-e2e}

提交涉及控制器、RBAC、部署或集群集成的 Pull Request 之前，运行 `make test-e2e`。其他改动跑 lint、单元测试和集成测试就够了。Workspace 生命周期基准也基于这些套件运行，见[基准测试](benchmarks.md)。
