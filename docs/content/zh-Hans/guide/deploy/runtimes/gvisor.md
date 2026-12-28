<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: '可运行不受信任的代码：每个 Pod 一个用户态内核' },
  { id: 'docker', text: 'Workspace 内不能运行 Docker' },
  { id: 'gpu', text: 'GPU 通过 `nvproxy` 提供' },
  { id: 'block', text: '不支持 `Block` 卷' },
  { id: 'lxcfs', text: '不使用 LXCFS：gVisor 自带 `/proc` 视图' },
  { id: 'dataPlane', text: 'datad mTLS，`CSI` 或 `PodCertificate`' },
  { id: 'resize', text: '不能原地调整：修改资源会替换 Pod', mark: 'partial' },
  { id: 'noKvm', text: '不需要 `/dev/kvm`' },
  { id: 'warmPool', text: '预热池' },
]

const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }
</script>

# gVisor

本页帮助你在 gVisor 上运行 <RcWorkspace />。gVisor 在宿主机内核前面放了一个用户态内核。

<RuntimeHero logo="gvisor" kind="用户态内核" :badges="['GA（多租户）']" runtime="gvisor" runtime-class-label="RuntimeClass" runtime-class="`gvisor*` 或 `runsc*`" :items="items" :labels="markLabels" />

gVisor 为每个 <KubernetesPod /> 运行一个用户态内核，称为 Sentry。Sentry 自己处理大部分系统调用，所以 Workspace 进程只能通过 gVisor 接触宿主机内核。它的 OCI 运行时叫 `runsc`。

## 何时选择它 {#when-to-choose-it}

- 不需要 <TechDocker /> 的不可信 Agent。
- 没有 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>，例如不支持嵌套虚拟化的普通云虚拟机。[Kata](kata.md) 无法在这种节点上运行。
- 在同一集群中，与 <TechKata>Kata</TechKata> Docker <RcWorkspace /> 并存的轻量沙箱。见[运行多种运行时](README.md#run-several-runtimes-in-one-cluster)。

如果 Workspace 需要 Docker、`buildx` 或完整的 <TechLinux /> 内核兼容性，请改用 [Kata](kata.md)。

## 前提条件 {#prerequisites}

- 一个满足[支持矩阵](../support-matrix.md)的集群。
- 在运行 gVisor <RcWorkspace /> 的<KubernetesNode>节点</KubernetesNode>上安装 gVisor（`runsc`），并配置好 `containerd` shim。rc 和它的 <TechHelm>Helm chart</TechHelm> 都不安装 gVisor。请按照 gVisor 的 [containerd 快速入门](https://github.com/google/gvisor/blob/release-20250407.0/g3doc/user_guide/containerd/quick_start.md)操作。
- 一个名称以 `gvisor` 或 `runsc` 开头的 <KubernetesRuntimeClass />，这样 rc 才会选择 gVisor 预设：

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
```

部署前先检查：

```sh
kubectl get runtimeclass gvisor
```

## rc 应用的设置 {#what-rc-applies}

| 能力 | 预设值 | 含义 |
| --- | --- | --- |
| <TechDocker /> | `disabled` | 开启 Docker 的 <RcWorkspace /> 会以 `IncompatibleRuntimeCapabilities` 失败。 |
| GPU | `nvproxy` | gVisor 的 `nvproxy` 转发 CUDA 调用。使用 <KubernetesDRA /> 时设置 `driverType: HostDevice`。 |
| datad 身份 | `CSI`、`PodCertificate` | 两种 SPIFFE 投递方式都可用。 |
| CPU 和内存调整 | `rebuild` | 资源变更会替换 <KubernetesPod />。 |
| home 卷模式 | `Filesystem` | 来自 Workspace spec、rollout 规则或已有 <KubernetesPVC /> 的 `Block` 模式会失败。继承来的默认值会回退到 `Filesystem`。 |
| <TechLXCFS /> | 不支持 | gVisor 已经提供沙箱范围的 `/proc` 和 `/sys`。不要为这些<KubernetesNode>节点</KubernetesNode>设置 `runtime.lxcfsDir`。 |

来源：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)。每个字段的说明见 [RuntimeDefinition 参考](../../../configuration/runtime-definitions.md#capabilities)。

## 存储与归档 {#storage-and-archives}

使用 `Filesystem` <KubernetesPVC />。如果用 `kopia` 把空闲的 home 归档到 <TechS3 />，请在单独的 `runc` <KubernetesJob /> 中恢复，而不是在 gVisor <KubernetesPod /> 内恢复。在 Pod 内进行的 Kopia 恢复要经过 Sentry，在[参考基线](../../operate/performance.md#reference-baselines)中慢了两倍以上：

```yaml
managerConfig:
  config:
    storageArchive:
      restoreParallel: 16
    rollouts:
      archiveRestoreMode:
        default: pod
        rules:
          # Run restore-home in a standalone runc Job for gVisor Pods,
          # before the Workspace Pod starts.
          - name: gvisor-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
```

这段配置来自 `charts/rc/examples/values-eks-production.yaml`。其他归档设置见[存储归档](../../operate/storage-archive.md)。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

在 <RcWorkspace /> 上设置 <KubernetesRuntimeClass />：

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: agent-1
  namespace: agents
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  runtimeClassName: gvisor
  storage:
    size: 20Gi
```

或者使用 `rcctl`：

```sh
rcctl -n agents workspace create agent-1 --runtime-class gvisor
```

要让 gVisor 成为所有 Workspace 的默认运行时，在 manager 配置中设置它。如果只想用于部分<KubernetesNamespace>命名空间</KubernetesNamespace>，请使用 `defaults.rules`：

```yaml
managerConfig:
  config:
    defaults:
      workspace:
        runtimeClassName: gvisor
```

WorkspaceWarmPool 以同样的方式使用 `spec.runtimeClassName`。不要把 `docker.runtimeClass` 指向 gVisor：预设会拒绝 <TechDocker />。

## 调度到 gVisor 节点 {#place-it-on-gvisor-nodes}

如果只有部分<KubernetesNode>节点</KubernetesNode>安装了 `runsc`，请添加一个 <RcRuntimeDefinition />，把 gVisor <RcWorkspace /> 调度到这些节点。预设已经禁用 <TechDocker /> 并使用 `nvproxy`，所以这个定义只需要调度设置。见 [gVisor 示例](../../../configuration/runtime-definitions.md#gvisor-route-to-gvisor-nodes)和[把每种运行时放到对应节点上](README.md#place-each-runtime-on-its-nodes)。

## 验证 {#verify}

```sh
rcctl -n agents workspace create smoke-gvisor --runtime-class gvisor

# gVisor reports its own kernel, and rc-kube comes from the ImageVolume
rcctl -n agents exec smoke-gvisor -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

# Runtime resolved is True; no docker Feature is listed
rcctl -n agents workspace get smoke-gvisor

rcctl -n agents workspace delete smoke-gvisor
```

## 限制 {#limitations}

- 不支持 <TechDocker />。kwok e2e 测试 [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) 检查了开启 Docker 的 gVisor <RcWorkspace /> 会以 `IncompatibleRuntimeCapabilities` 失败，并且不会创建 <KubernetesPod />。
- 不支持 `Block` 卷，因此也不支持 `ext4-block` 归档。
- 系统调用比 `runc` 慢。恢复大量小文件是最明显的例子（见上文）。
- 依据：[支持矩阵](../support-matrix.md)把 gVisor 标为 GA（多租户），[性能](../../operate/performance.md)页有它的参考基线。仓库中没有在真实 gVisor <KubernetesNode>节点</KubernetesNode>上运行的自动化测试，也没有 `nvproxy` GPU 的测试。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [隔离](../../operate/security/isolation.md#gvisor)
- [GPU](../features/gpu.md#match-the-runtime)
- [存储归档](../../operate/storage-archive.md)
