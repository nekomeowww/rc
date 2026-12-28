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

gVisor OCI 运行时（`runsc`）为每个 <KubernetesPod /> 运行独立的用户态内核（Sentry），在系统调用抵达宿主机内核前拦截处理，无需 `/dev/kvm` 即可为不可信 <RcWorkspace /> 提供多租户隔离。

<RuntimeHero logo="gvisor" kind="用户态内核" :badges="['GA（多租户）']" runtime="gvisor" runtime-class-label="RuntimeClass" runtime-class="`gvisor*` 或 `runsc*`" :items="items" :labels="markLabels" />

## 何时选择它 {#when-to-choose-it}

- 无需 <TechDocker /> 的不可信 Agent。
- 无 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>（如未开启嵌套虚拟化的普通云主机），无法运行 [Kata](kata.md)。
- 在同一集群中与 <TechKata>Kata</TechKata> Docker <RcWorkspace /> 混布的轻量沙箱（见[在一个集群中运行多种运行时](README.md#run-several-runtimes-in-one-cluster)）。

若 Workspace 需要 Docker、`buildx` 或完整 <TechLinux /> 内核兼容性，请选用 [Kata](kata.md)。

## 前提条件 {#prerequisites}

- 满足[支持矩阵](../support-matrix.md)的集群。
- 目标<KubernetesNode>节点</KubernetesNode>已安装 `runsc` 并配置 <TechContainerd /> shim。`rc` 及其 <TechHelm>Helm chart</TechHelm> 不安装 gVisor，安装步骤见 gVisor [containerd 快速入门](https://github.com/google/gvisor/blob/release-20250407.0/g3doc/user_guide/containerd/quick_start.md)。
- 名称以 `gvisor` 或 `runsc` 开头的 <KubernetesRuntimeClass />，确保 `rc` 命中 gVisor 预设：

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
```

部署前确认对象存在：

```sh
kubectl get runtimeclass gvisor
```

## rc 应用的设置 {#what-rc-applies}

| 能力 | 预设值 | 生效行为 |
| --- | --- | --- |
| <TechDocker /> | `disabled` | 启用 Docker 的 <RcWorkspace /> 以 `IncompatibleRuntimeCapabilities` 失败 |
| GPU | `nvproxy` | 通过 gVisor `nvproxy` 转发 CUDA 调用；搭配 <KubernetesDRA /> 时设置 `driverType: HostDevice` |
| <RcDatad /> 身份 | `CSI`、`PodCertificate` | 支持两种 SPIFFE 投递模式 |
| CPU 和内存调整 | `rebuild` | 资源变更通过替换 <KubernetesPod /> 生效 |
| home 卷模式 | `Filesystem` | 来自 Workspace spec、rollout 规则或已有 <KubernetesPVC /> 的 `Block` 模式将失败；继承默认值回退至 `Filesystem` |
| <TechLXCFS /> | 不支持 | gVisor 已提供沙箱范围的 `/proc` 与 `/sys`；不要为这些<KubernetesNode>节点</KubernetesNode>配置 `runtime.lxcfsDir` |

源码：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)；字段定义见 [RuntimeDefinition 能力参考](../../../configuration/runtime-definitions.md#capabilities)。

## 存储与归档 {#storage-and-archives}

使用 `Filesystem` <KubernetesPVC />。使用 `kopia` 将空闲 home 归档至 <TechS3 /> 时，应将恢复任务路由到独立的 `runc` <KubernetesJob /> 而非 gVisor <KubernetesPod /> 内部：Pod 内恢复需经过 Sentry，在[参考基线](../../operate/performance.md#reference-baselines)中耗时高出 2 倍以上。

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

上述片段摘自 `charts/rc/examples/values-eks-production.yaml`。其余归档选项见[存储归档](../../operate/storage-archive.md)。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

在 <RcWorkspace /> 中指定 `spec.runtimeClassName`：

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

或使用 <Rcctl />：

```sh
rcctl -n agents workspace create agent-1 --runtime-class gvisor
```

如需设为集群默认值（或用 `defaults.rules` 限定部分<KubernetesNamespace>命名空间</KubernetesNamespace>）：

```yaml
managerConfig:
  config:
    defaults:
      workspace:
        runtimeClassName: gvisor
```

对于 <RcWorkspaceWarmPool />，同样通过 `spec.runtimeClassName` 指定运行时。不要将 `docker.runtimeClass` 指向 `gvisor`：预设会拒绝 <TechDocker />。

## 调度到 gVisor 节点 {#place-it-on-gvisor-nodes}

若仅部分<KubernetesNode>节点</KubernetesNode>安装了 `runsc`，添加 <RcRuntimeDefinition /> 将 gVisor <RcWorkspace /> 调度到目标节点。内置预设已禁用 <TechDocker /> 并启用 `nvproxy`，因此定义中只需填写 `spec.pod` 调度规则。见 [gVisor 示例](../../../configuration/runtime-definitions.md#gvisor-route-to-gvisor-nodes)与[把每种运行时放到对应节点上](README.md#place-each-runtime-on-its-nodes)。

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

- **不支持 <TechDocker />：** kwok e2e 测试 [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) 验证了开启 Docker 的 gVisor <RcWorkspace /> 会以 `IncompatibleRuntimeCapabilities` 失败且不会创建 <KubernetesPod />。
- **不支持 `Block` 卷：** 无法使用 `ext4-block` 归档。
- **系统调用开销：** 系统调用密集负载（如大量小文件恢复）性能低于 `runc`。
- **验证覆盖范围：** [支持矩阵](../support-matrix.md)评级为 GA（多租户），[性能](../../operate/performance.md)提供参考基线；仓库内暂无真实 gVisor <KubernetesNode>节点</KubernetesNode>或 `nvproxy` GPU 的自动化 CI 测试。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [隔离](../../operate/security/isolation.md#gvisor)
- [GPU](../features/gpu.md#match-the-runtime)
- [存储归档](../../operate/storage-archive.md)
