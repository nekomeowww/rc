<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: '不能隔离不受信任的代码：Pod 共享宿主机内核' },
  { id: 'docker', text: 'Docker 需打开 `docker.allowUnsafeDefaultRuntime`，在宿主机上特权运行' },
  { id: 'gpu', text: 'GPU 以宿主机设备方式提供' },
  { id: 'block', text: '`Block` 卷，每个卷带一个特权 `mount-block` sidecar' },
  { id: 'lxcfs', text: 'LXCFS 资源视图' },
  { id: 'dataPlane', text: 'datad mTLS，`CSI` 或 `PodCertificate`' },
  { id: 'resize', text: '原地调整 CPU 和内存' },
  { id: 'noKvm', text: '不需要 `/dev/kvm`' },
  { id: 'warmPool', text: '预热池' },
]

const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }
</script>

# runc

作为 <Kubernetes /> 默认的 OCI 容器运行时，`runc` 通过 <TechLinux /> namespace、cgroup 与 seccomp 隔离 <RcWorkspace /> 进程，但与<KubernetesNode>节点</KubernetesNode>上的所有其他 <KubernetesPod /> 共享宿主机内核。

<RuntimeHero logo="runc" kind="容器运行时，共享宿主机内核" :badges="['默认', 'GA（开发）']" runtime="runc" runtime-class-label="RuntimeClass" runtime-class="不设置，或名称不带已知前缀" :items="items" :labels="markLabels" />

## 何时选择它 {#when-to-choose-it}

- 本地开发集群（如 Kind）。
- 单个可信团队使用的单租户集群。
- 无法开启嵌套虚拟化的 GPU <KubernetesNode>节点</KubernetesNode>（且运行代码可信）。

不要在 `runc` 上运行不可信代码：内核漏洞或同节点上的特权容器均可突破容器隔离。不可信负载请选用 [gVisor](gvisor.md) 或 [Kata Containers](kata.md)。

## 前提条件 {#prerequisites}

- 满足[支持矩阵](../support-matrix.md)的集群。`runc` 是 <TechContainerd /> 与 CRI-O 的默认运行时，节点侧无需额外安装。
- 可选：在<KubernetesNode>节点</KubernetesNode>部署 <TechLXCFS />，使 <RcWorkspace /> 内的工具显示自身资源配额（见 [LXCFS](../features/lxcfs.md)）。

## rc 应用的设置 {#what-rc-applies}

未指定 <KubernetesRuntimeClass /> 的 <RcWorkspace />，或 RuntimeClass 小写前缀不属于 `kata`、`gvisor`、`runsc`、`sysbox` 的工作负载（即便底层是虚拟机），都会命中 `runc` 预设。自定义名称的运行时应通过 <RcRuntimeDefinition /> 显式声明能力。

| 能力 | 预设值 | 生效行为 |
| --- | --- | --- |
| <TechDocker /> | `unsafePrivileged` | 宿主机特权 `dockerd` sidecar；未开启 `docker.allowUnsafeDefaultRuntime: true` 时拒绝 |
| GPU | `hostDevice` | 通过 device plugin 或 <KubernetesDRA /> `HostDevice` 驱动挂载宿主机 GPU 设备节点 |
| <RcDatad /> 身份 | `CSI`、`PodCertificate` | 支持两种 SPIFFE 投递模式 |
| CPU 和内存调整 | `inPlace` | 原地调整运行中的 <KubernetesPod />；其余所有预设均通过替换 Pod 生效 |
| home 卷模式 | `Filesystem`、`Block` | `Block` 会在宿主机增加特权 `mount-block` sidecar，仅限可信集群 |
| <TechLXCFS /> | 支持 | 配置 `runtime.lxcfsDir` 后自动挂载 |

源码：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)；字段定义见 [RuntimeDefinition 能力参考](../../../configuration/runtime-definitions.md#capabilities)。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

在未配置 manager 默认运行时覆盖的情况下，省略 `spec.runtimeClassName` 即可：

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: team-a
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  storage:
    size: 20Gi
```

使用 <Rcctl /> 时不传 `--runtime-class`：

```sh
rcctl -n team-a workspace create dev
```

以下两项 manager 配置会将 Workspace 切换至其他运行时：

- **`defaults.workspace.runtimeClassName`（及匹配的 `defaults.rules`）：** 为匹配的 Workspace 指定非 `runc` 的 <KubernetesRuntimeClass />。
- **`docker.runtimeClass`：** 为开启 <TechDocker /> 且未显式指定 `spec.runtimeClassName` 的 Workspace 指定运行时。

纯 `runc` 集群应将两项留空。<RcWorkspaceWarmPool /> 遵循相同规则，依据自身 `spec.runtimeClassName` 解析。

## runc 上的 Docker {#docker-on-runc}

`runc` 预设默认关闭 <TechDocker />，启用 Docker 的 <RcWorkspace /> 会以 `FeatureGateRefused` 失败，需显式开启不安全开关：

```yaml
managerConfig:
  config:
    docker:
      # Privileged dockerd on the host kernel. Trusted, single-tenant clusters only.
      allowUnsafeDefaultRuntime: true
```

> [!WARNING]
> 切勿在运行不可信代码的集群中开启 `docker.allowUnsafeDefaultRuntime: true`。`runc` 上的特权容器可接管<KubernetesNode>节点</KubernetesNode>及同节点所有 <KubernetesPod />。如需安全运行 Docker，应将 `docker.runtimeClass` 指向 [Kata](kata.md)。

Kind e2e 套件中的 [`workspace_docker_test.go`](../../../../../../test/e2e/workspace_docker_test.go) 覆盖了该模式（校验 `docker=UnsafePrivileged`、通过 Docker socket 运行容器及内存限制）。sidecar 参数见 [Docker（DinD）](../features/docker.md)。

若希望即便开启开关也在 `runc` 上禁止 Docker，可创建匹配 `runtimeClasses: [""]` 且设置 `docker: {disabled: {}}` 的 <RcRuntimeDefinition />（见[示例](../../../configuration/runtime-definitions.md#runc-keep-docker-off-the-host-kernel)）。

## 验证 {#verify}

```sh
# The Pod has no RuntimeClass
kubectl -n team-a get pod "$(kubectl -n team-a get workspace dev -o jsonpath='{.status.podName}')" \
  -o jsonpath='{.spec.runtimeClassName}'

# rc resolved the runc preset, and which Features are on
rcctl -n team-a workspace get dev

# The host kernel version, shared with the node
rcctl -n team-a exec dev -- uname -r
```

在 `rcctl workspace get` 输出中确认 `Runtime resolved` 为 `True`，并核对 `Runtime features`（如 `docker=UnsafePrivileged`）。启用 <TechLXCFS /> 后，<RcWorkspace /> 内的 `nproc` 与 `free` 将反映 Workspace 配额而非<KubernetesNode>节点</KubernetesNode>总量。

## 限制 {#limitations}

- 对不可信代码不构成安全隔离边界（见[隔离](../../operate/security/isolation.md#runc)）。
- 启用 <TechDocker /> 或 `Block` 卷都会在宿主机侧增加特权 sidecar。
- 无参考性能基线（[性能](../../operate/performance.md)仅覆盖 <TechGvisor /> 与 <TechKata>Kata</TechKata>）。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [LXCFS](../features/lxcfs.md)
- [Docker（DinD）](../features/docker.md)
- [隔离](../../operate/security/isolation.md)
