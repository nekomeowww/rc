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

本页帮助你在 Sysbox 上运行 <RcWorkspace />。Sysbox 是一种容器运行时，可以在不使用 `privileged: true` 的容器中运行 <TechDocker />。

<RuntimeHero logo="sysbox" kind="容器运行时，user namespace" :badges="['GA']" runtime="sysbox" runtime-class-label="RuntimeClass" runtime-class="`sysbox*`，例如 `sysbox-runc`" :items="items" :labels="markLabels" />

Sysbox 是 Nestybox 开发的 OCI 运行时（`sysbox-runc`）。它在 <TechLinux /> user namespace 中运行每个 <KubernetesPod />，所以容器内的 root 不是<KubernetesNode>节点</KubernetesNode>上的 root。因此 `dockerd` 可以在 Workspace 中运行，而不需要特权容器。进程仍然共享宿主机内核。

## 何时选择它 {#when-to-choose-it}

- 需要 <TechDocker /> 的 <RcWorkspace />，<KubernetesNode>节点</KubernetesNode>没有 `/dev/kvm`，[Kata](kata.md) 无法运行。
- 不允许在宿主机上使用特权容器的 Docker Workspace，而 [runc](runc.md) 需要特权容器。
- Docker 加 GPU：使用 <KubernetesDRA /> `HostDevice` GPU 和 `docker.lazy: true` 时，rc 会在 Docker sidecar 中写入 CDI spec，`docker run --device nvidia.com/gpu=all` 可以正常工作。见 [GPU](../features/gpu.md)。

rc 没有评估 Sysbox 是否适合不可信代码。对于你不信任的 Agent，请使用 [Kata](kata.md) 或 [gVisor](gvisor.md)，并阅读 Sysbox 文档中它自己的威胁模型。

## 前提条件 {#prerequisites}

- 一个满足[支持矩阵](../support-matrix.md)的集群，并且可以运行 `hostUsers: false` 的 <KubernetesPod />（<Kubernetes /> user namespace）。
- 在运行 Sysbox <RcWorkspace /> 的<KubernetesNode>节点</KubernetesNode>上安装 Sysbox。rc 和它的 <TechHelm>Helm chart</TechHelm> 都不安装它。见 Sysbox 的 [Kubernetes 指南](https://github.com/nestybox/sysbox/blob/v0.6.7/docs/user-guide/k8s.md)，预设引用的就是它。
- 一个名称以 `sysbox` 开头的 <KubernetesRuntimeClass />，这样 rc 才会选择 Sysbox 预设：

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: sysbox-runc
handler: sysbox-runc
```

## rc 应用的设置 {#what-rc-applies}

| 设置 | 预设值 | 含义 |
| --- | --- | --- |
| <KubernetesPod /> `hostUsers` | `false` | 每个 Sysbox <RcWorkspacePod /> 都运行在 user namespace 中。 |
| <TechDocker /> | `unprivileged` | `dockerd` sidecar 以 root 运行，但不带 `privileged: true`。Docker 存储不能使用 `Block`。 |
| GPU | `hostDevice` | 宿主机 GPU 设备节点。使用 <KubernetesDRA /> 时设置 `driverType: HostDevice`。 |
| datad 身份 | `CSI`、`PodCertificate` | 两种 SPIFFE 投递方式都可用。 |
| CPU 和内存调整 | `rebuild` | 资源变更会替换 Pod。 |
| home 卷模式 | `Filesystem` | 来自 <RcWorkspace /> spec、rollout 规则或已有 <KubernetesPVC /> 的 `Block` 模式会失败。 |
| <TechLXCFS /> | 不支持 | 即使设置了 `runtime.lxcfsDir`，rc 也不会挂载 LXCFS。 |

来源：[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)。每个字段的说明见 [RuntimeDefinition 参考](../../../configuration/runtime-definitions.md#capabilities)。

## 部署带 Docker 和 DRA GPU 的 Sysbox {#deploy-sysbox-with-docker-and-dra-gpus}

`charts/rc/examples/values-sysbox-dra-gpu.yaml` 是一份完整的预设。它把 <TechDocker /> <RcWorkspace /> 发往 Sysbox，默认开启 Docker，并通过 <KubernetesDRA /> 申请 GPU：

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

如果不使用 GPU，去掉 `gpu` 部分即可。这份预设还添加了一个 <RcRuntimeDefinition />，只把 GPU Workspace 调度到 GPU <KubernetesNode>节点</KubernetesNode>。见 [Sysbox 上的 GPU 工作负载](../../../configuration/runtime-definitions.md#gpu-workloads-on-sysbox)。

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

或者使用 `rcctl`：

```sh
rcctl -n team-a workspace create dev --runtime-class sysbox-runc --docker
```

`docker.runtimeClass: sysbox-runc` 会把所有开启 <TechDocker /> 且未设置 <KubernetesRuntimeClass /> 的 <RcWorkspace /> 发往 Sysbox。<RcWorkspaceWarmPool /> 以同样的方式使用 `spec.runtimeClassName`。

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

Sysbox 已 GA，并由维护者测试。在仓库中：

- [`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go) 中的单元测试检查预设：非特权 <TechDocker />、`hostUsers: false` 和宿主机设备 GPU。
- kwok e2e 测试 [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) 在模拟<KubernetesNode>节点</KubernetesNode>上创建 Sysbox <RcWorkspace />。它检查渲染出的 <KubernetesPod />（`runtimeClassName`、`hostUsers: false`、非特权的 `docker` sidecar）、通过 CEL `when` 匹配的 <RcRuntimeDefinition />，以及同时挂到运行时容器和 Docker sidecar 上的 <KubernetesDRA /> claim。

限制：

- 进程共享宿主机内核。rc 没有评估 Sysbox 是否适合不可信代码。
- 不支持 `Block` 卷，因此不支持 `ext4-block` 归档，也不支持 `Block` Docker 存储。
- [支持矩阵](../support-matrix.md)中暂时还没有它的一列，[性能](../../operate/performance.md)页也没有它的参考基线。

## 另请参阅 {#see-also}

- [选择运行时](README.md)
- [Docker（DinD）](../features/docker.md)
- [GPU](../features/gpu.md)
- [RuntimeDefinition](../../../configuration/runtime-definitions.md)
