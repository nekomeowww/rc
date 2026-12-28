<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: 'rc 未评定其能否运行不受信任的代码' },
  { id: 'docker', text: 'Docker 无需 `privileged: true`' },
  { id: 'gpu', text: 'GPU 以宿主机设备方式提供' },
  { id: 'block', text: '不支持 `Block` 卷' },
  { id: 'lxcfs', text: '不挂载 LXCFS' },
  { id: 'dataPlane', text: 'datad mTLS，`CSI` 或 `PodCertificate`' },
  { id: 'resize', text: '不能原地调整：修改资源会替换 Pod', mark: 'partial' },
  { id: 'noKvm', text: '不需要 `/dev/kvm`' },
  { id: 'warmPool', text: '预热池' },
]

const markLabels = { yes: '支持：', no: '不支持：', partial: '有条件：', unknown: 'rc 未说明：' }
</script>

# Sysbox

Sysbox（`sysbox-runc`）是 Nestybox 开发的 OCI 运行时，在 <TechLinux /> user namespace（`hostUsers: false`）中运行每个 <KubernetesPod />，使 <TechDocker />（`dockerd`）无需 `privileged: true` 即可在 <RcWorkspace /> 内运行，但进程仍共享宿主机内核。

<RuntimeHero logo="sysbox" kind="容器运行时，user namespace" :badges="['GA']" runtime="sysbox" runtime-class-label="RuntimeClass" runtime-class="`sysbox*`，例如 `sysbox-runc`" :items="items" :labels="markLabels" />

## 何时选择它 {#when-to-choose-it}

- 在无 `/dev/kvm` 的<KubernetesNode>节点</KubernetesNode>上需要 <TechDocker />，无法运行 [Kata](kata.md)。
- 安全策略禁止宿主机特权容器（[runc](runc.md) 所需）的 Docker <RcWorkspace />。
- Docker 搭配 GPU：使用 <KubernetesDRA /> `HostDevice` GPU 并开启 `docker.lazy: true` 时，`rc` 会在 Docker sidecar 内生成 CDI spec，`docker run --device nvidia.com/gpu=all` 可直接工作（见 [GPU](../features/gpu.md)）。

`rc` 未将 Sysbox 评定为适用于不可信代码。不可信 Agent 请选用 [Kata](kata.md) 或 [gVisor](gvisor.md)，并参阅 Sysbox 文档了解其自身威胁模型。

## 前提条件 {#prerequisites}

- 满足[支持矩阵](../support-matrix.md)并支持 <Kubernetes /> user namespace（<KubernetesPod /> 的 `hostUsers: false`）的集群。
- 目标<KubernetesNode>节点</KubernetesNode>已安装 Sysbox。`rc` 及其 <TechHelm>Helm chart</TechHelm> 不安装 Sysbox，安装步骤见预设引用的 Sysbox [Kubernetes 指南](https://github.com/nestybox/sysbox/blob/v0.6.7/docs/user-guide/k8s.md)。
- 名称以 `sysbox` 开头的 <KubernetesRuntimeClass />，确保 `rc` 命中 Sysbox 预设：

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: sysbox-runc
handler: sysbox-runc
```

## rc 应用的设置 {#what-rc-applies}

| 设置 | 预设值 | 生效行为 |
| --- | --- | --- |
| <KubernetesPod /> `hostUsers` | `false` | 所有 Sysbox <RcWorkspacePod /> 均在 user namespace 中运行 |
| <TechDocker /> | `unprivileged` | `dockerd` sidecar 以容器内 root 运行且不带 `privileged: true`；Docker 存储不支持 `Block` |
| GPU | `hostDevice` | 挂载宿主机 GPU 设备节点；搭配 <KubernetesDRA /> 时设置 `driverType: HostDevice` |
| <RcDatad /> 身份 | `CSI`、`PodCertificate` | 支持两种 SPIFFE 投递模式 |
| CPU 和内存调整 | `rebuild` | 资源变更通过替换 Pod 生效 |
| home 卷模式 | `Filesystem` | 来自 <RcWorkspace /> spec、rollout 规则或已有 <KubernetesPVC /> 的 `Block` 模式将失败 |
| <TechLXCFS /> | 不支持 | 即使设置了 `runtime.lxcfsDir`，`rc` 也不会挂载 LXCFS |

源码：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)；字段定义见 [RuntimeDefinition 能力参考](../../../configuration/runtime-definitions.md#capabilities)。

## 部署带 Docker 和 DRA GPU 的 Sysbox {#deploy-sysbox-with-docker-and-dra-gpus}

完整预设 `charts/rc/examples/values-sysbox-dra-gpu.yaml` 默认启用 Sysbox、<TechDocker /> 与 <KubernetesDRA /> GPU：

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
    docker:
      runtimeClass: sysbox-runc
      dindImage: docker:28-dind
      storageVolumeMode: filesystem
      defaultStorage: 20Gi
      # lazy: true is required for automatic CDI spec generation in the Docker sidecar.
      lazy: true
    gpu:
      mode: DRA
      dra:
        deviceClassName: gpu.example.com
        driverType: HostDevice
    defaults:
      workspace:
        runtimeClassName: sysbox-runc
        docker:
          enabled: true
        storage:
          storageClassName: standard
          volumeMode: Filesystem
```

不使用 GPU 时删除 `gpu` 段即可。该预设同时包含一个将 GPU Workspace 调度至 GPU <KubernetesNode>节点</KubernetesNode>的 <RcRuntimeDefinition />（见 [Sysbox 上的 GPU 工作负载](../../../configuration/runtime-definitions.md#gpu-workloads-on-sysbox)）。

## 为 Workspace 选择它 {#select-it-for-a-workspace}

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: team-a
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  runtimeClassName: sysbox-runc
  docker:
    enabled: true
  storage:
    size: 20Gi
```

或使用 <Rcctl />：

```sh
rcctl -n team-a workspace create dev --runtime-class sysbox-runc --docker
```

配置 `docker.runtimeClass: sysbox-runc` 后，所有启用 <TechDocker /> 且未显式指定 <KubernetesRuntimeClass /> 的 <RcWorkspace /> 都会自动路由至 Sysbox。对于 <RcWorkspaceWarmPool />，同样通过 `spec.runtimeClassName` 指定运行时。

## 验证 {#verify}

```sh
POD="$(kubectl -n team-a get workspace dev -o jsonpath='{.status.podName}')"

# The Pod runs on Sysbox in a user namespace
kubectl -n team-a get pod "$POD" -o jsonpath='{.spec.runtimeClassName} {.spec.hostUsers}{"\n"}'

# The docker sidecar is not privileged (prints nothing or false)
kubectl -n team-a get pod "$POD" \
  -o jsonpath='{.spec.initContainers[?(@.name=="docker")].securityContext.privileged}'

# Runtime features lists docker=Unprivileged
rcctl -n team-a workspace get dev

# Docker works inside the Workspace
rcctl -n team-a exec dev -- docker info --format '{{.ServerVersion}}'
```

## 依据与限制 {#evidence-and-limitations}

Sysbox 已达 GA 并由维护者实测。仓库中的自动化覆盖包括：

- **单元测试（[`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go)）：** 校验 Sysbox 预设（`unprivileged` <TechDocker />、`hostUsers: false` 与 `hostDevice` GPU）。
- **kwok e2e 测试（[`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go)）：** 在模拟<KubernetesNode>节点</KubernetesNode>上渲染 Sysbox <RcWorkspace />，校验 `runtimeClassName`、`hostUsers: false`、非特权 `docker` sidecar、通过 CEL `when` 匹配的 <RcRuntimeDefinition />，以及同时挂载到运行时容器与 Docker sidecar 的 <KubernetesDRA /> claim。

限制：

- **共享宿主机内核：** `rc` 未将其评定为适用于不可信代码。
- **不支持 `Block` 卷：** 无法使用 `ext4-block` 归档与 `Block` 模式 Docker 存储。
- **矩阵与基线：** [支持矩阵](../support-matrix.md)暂未单列，[性能](../../operate/performance.md)页暂无参考基线。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [Docker（DinD）](../features/docker.md)
- [GPU](../features/gpu.md)
- [RuntimeDefinition](../../../configuration/runtime-definitions.md)
