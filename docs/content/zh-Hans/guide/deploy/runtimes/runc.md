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

本页帮助你在 <Kubernetes /> 的默认容器运行时 `runc` 上运行 <RcWorkspace />。

<RuntimeHero logo="runc" kind="容器运行时，共享宿主机内核" :badges="['默认', 'GA（开发）']" runtime="runc" runtime-class-label="RuntimeClass" runtime-class="不设置，或名称不带已知前缀" :items="items" :labels="markLabels" />

`runc` 是 Open Container Initiative 的参考运行时。Workspace 进程通过 <TechLinux /> namespace、cgroup 和 seccomp 与<KubernetesNode>节点</KubernetesNode>隔开，但与节点上的所有其他 <KubernetesPod /> 共享宿主机内核。

## 何时选择它 {#when-to-choose-it}

- 本地开发，例如 Kind 集群。
- 单租户集群上的单个可信团队。
- 无法运行嵌套虚拟化的 GPU <KubernetesNode>节点</KubernetesNode>，并且代码可信。

不要用 `runc` 运行你不信任的代码。内核漏洞或同一节点上的特权容器都可能打破隔离。不可信代码请使用 [gVisor](gvisor.md) 或 [Kata Containers](kata.md)。

## 前提条件 {#prerequisites}

- 一个满足[支持矩阵](../support-matrix.md)的集群。`runc` 是 `containerd` 和 CRI-O 的默认运行时，无需另外安装。
- 可选：在<KubernetesNode>节点</KubernetesNode>上安装 <TechLXCFS />，让 <RcWorkspace /> 内的工具显示它自己的资源限制。见 [LXCFS](../features/lxcfs.md)。

## rc 应用的设置 {#what-rc-applies}

没有 <KubernetesRuntimeClass /> 的 <RcWorkspace /> 使用 `runc` 预设。名称不以 `kata`、`gvisor`、`runsc` 或 `sysbox` 开头的 RuntimeClass 也使用它，即使那个运行时实际运行的是虚拟机。请为这种运行时编写 [RuntimeDefinition](../../../configuration/runtime-definitions.md)。

| 能力 | 预设值 | 含义 |
| --- | --- | --- |
| <TechDocker /> | `unsafePrivileged` | 宿主机上的特权 `dockerd` sidecar。除非设置 `docker.allowUnsafeDefaultRuntime: true`，否则拒绝。 |
| GPU | `hostDevice` | 宿主机 GPU 设备节点，来自 device plugin 或 <KubernetesDRA /> `HostDevice` 驱动。 |
| datad 身份 | `CSI`、`PodCertificate` | 两种 SPIFFE 投递方式都可用。 |
| CPU 和内存调整 | `inPlace` | rc 原地调整运行中的 <KubernetesPod />。其他所有预设都会替换 Pod。 |
| home 卷模式 | `Filesystem`、`Block` | `Block` 会在宿主机上增加一个特权 `mount-block` sidecar，只在可信集群中使用。 |
| <TechLXCFS /> | 支持 | 设置了 `runtime.lxcfsDir` 时，rc 挂载 LXCFS。 |

来源：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)。每个字段的说明见 [RuntimeDefinition 参考](../../../configuration/runtime-definitions.md#capabilities)。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

不设置 <KubernetesRuntimeClass /> 即可。在没有 manager 默认值时，未设置 `spec.runtimeClassName` 的 <RcWorkspace /> 运行在 `runc` 上：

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

使用 `rcctl` 时，不要传 `--runtime-class`：

```sh
rcctl -n team-a workspace create dev
```

有两个 manager 设置会让 Workspace 离开 `runc`。`defaults.workspace.runtimeClassName`（以及匹配的 `defaults.rules`）为所有 Workspace 指定另一个 RuntimeClass。`docker.runtimeClass` 为所有开启 <TechDocker /> 且未设置 `spec.runtimeClassName` 的 Workspace 指定 RuntimeClass。只用 `runc` 的集群请把两者都留空。<RcWorkspaceWarmPool /> 遵循相同规则，并有自己的 `spec.runtimeClassName`。

## runc 上的 Docker {#docker-on-runc}

`runc` 预设只在开关打开时才允许 <TechDocker />。没有开关时，开启 Docker 的 <RcWorkspace /> 会以 `FeatureGateRefused` 失败：

```yaml
managerConfig:
  config:
    docker:
      # Privileged dockerd on the host kernel. Trusted, single-tenant clusters only.
      allowUnsafeDefaultRuntime: true
```

> [!WARNING]
> 如果集群中的 Workspace 会运行你不信任的代码，不要设置 `docker.allowUnsafeDefaultRuntime: true`。`runc` 上的特权容器可以接管<KubernetesNode>节点</KubernetesNode>及其上的所有 <KubernetesPod />。要安全地运行 Docker，请把 `docker.runtimeClass` 设为 [Kata](kata.md) 的 <KubernetesRuntimeClass />。

Kind e2e 测试套件测试了这种模式：[`workspace_docker_test.go`](../../../../../../test/e2e/workspace_docker_test.go) 检查 `docker=UnsafePrivileged` Feature，通过 Docker socket 运行容器，并设置内存限制。sidecar 及其设置见 [Docker（DinD）](../features/docker.md)。

如果希望即使有人打开开关，`runc` 上也拒绝 Docker，可以编写一个对 `runtimeClasses: [""]` 设置 `docker: {disabled: {}}` 的 <RcRuntimeDefinition />。见[示例](../../../configuration/runtime-definitions.md#runc-keep-docker-off-the-host-kernel)。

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

在 `rcctl workspace get` 的输出中，`Runtime resolved` 为 `True`，`Runtime features` 列出每个 Feature 及其模式，例如 `docker=UnsafePrivileged`。开启 <TechLXCFS /> 后，<RcWorkspace /> 内的 `nproc` 和 `free` 显示 Workspace 的限制，而不是<KubernetesNode>节点</KubernetesNode>的。

## 限制 {#limitations}

- 对不可信代码而言不是安全边界。见[隔离](../../operate/security/isolation.md#runc)。
- Docker 和 `Block` 卷都会在宿主机上增加一个特权 sidecar。
- 没有参考性能基线。[性能](../../operate/performance.md)页的基线只覆盖 <TechGvisor /> 和 <TechKata>Kata</TechKata>。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [LXCFS](../features/lxcfs.md)
- [Docker（DinD）](../features/docker.md)
- [隔离](../../operate/security/isolation.md)
