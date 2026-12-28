<script setup>
import PlatformGrid from '../../../../../.vitepress/components/platforms/PlatformGrid.vue'

// 内置运行时预设的 Docker 模式，来自 `pkg/k8s/runtimedef/defaults.go`。
const runtimes = [
  {
    icon: 'i-mingcute-chip-line',
    title: 'Kata CLH',
    badges: ['推荐'],
    tags: ['Privileged'],
    summary: '`dockerd` 在 microVM 的客户机内核中以特权模式运行，虚拟机边界依然有效。',
    facts: [
      { label: '存储', value: '裸 `Block` Docker 卷（`virtio-blk`），或客户机 tmpfs' },
      { label: '验证情况', value: '“运行时”页面有冒烟测试步骤；不在 Kind e2e 套件中' },
    ],
  },
  {
    icon: 'i-mingcute-box-2-line',
    title: 'Sysbox',
    tags: ['Unprivileged'],
    summary: '运行时的用户命名空间让 `dockerd` 以 root 运行，但不需要 `privileged: true`。',
    facts: [
      { label: '存储', value: '只支持 `Filesystem`；会拒绝 Block Docker 存储' },
      { label: '验证情况', value: '预设和 Pod 渲染有单元测试；预设文件 `values-sysbox-dra-gpu.yaml`' },
    ],
  },
  {
    icon: 'i-mingcute-box-3-line',
    title: 'runc',
    badges: ['不安全'],
    tags: ['UnsafePrivileged'],
    summary: '在宿主机内核上运行的特权 sidecar。除非设置 `docker.allowUnsafeDefaultRuntime: true`，否则会被拒绝。只适合可信的单租户集群。',
    facts: [
      { label: '存储', value: '`Filesystem` 或 `Block` Docker 卷，或 tmpfs' },
      { label: '验证情况', value: 'Kind e2e 套件会通过 Docker socket 运行一个容器' },
    ],
  },
  {
    icon: 'i-mingcute-safe-shield-line',
    title: 'gVisor',
    badges: ['不可用'],
    tags: ['Disabled'],
    summary: '预设禁用了 Docker。在 gVisor 上开启 Docker 的 Workspace 会因 `IncompatibleRuntimeCapabilities` 失败。',
  },
]
</script>

# Docker（DinD）

启用 <TechDocker /> 后，<TechLinux /> <RcWorkspace /> 会运行独立的 `dockerd` sidecar，供工作负载执行 `docker build`、`docker run`、`docker compose` 与 `buildx`。运维人员在 <RcManager>manager</RcManager> 配置中统一选定运行时与存储策略，各 Workspace 按需开启或继承集群默认值。Docker 仅支持 Linux Workspace。

## 前提条件 {#prerequisites}

运维人员在本机完成一次集群级检查。

<Prerequisites check="kubectl get runtimeclass
kubectl get storageclass
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'
rcctl doctor">
<Prerequisite title="具备可运行 dockerd 的 RuntimeClass" command="kubectl get runtimeclass">

需准备 <TechKata>Kata</TechKata> CLH（`kata*`）或 <TechSysbox />（`sysbox*`）的 <KubernetesRuntimeClass />（如 `kata-clh-runtime-rs`）。<TechRunc /> 仅在开启 `docker.allowUnsafeDefaultRuntime: true` 时可用；<TechGvisor /> 不支持。见[运行时兼容性](#runtime-compatibility)。

</Prerequisite>
<Prerequisite title="Docker 卷的 StorageClass（可选）" command="kubectl get storageclass">

仅在设置 `docker.storageClass` 时需要。Kata 应选用支持 `Block` 卷的 <KubernetesStorageClass />；不设置时 `/var/lib/docker` 使用基于内存的 `emptyDir`。

</Prerequisite>
<Prerequisite title="检查 manager 的 Docker 配置" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'">

查看 `rc-manager-config` 的 `docker` 段，见[为集群开启 Docker](#turn-on-docker-for-the-cluster)。

</Prerequisite>
<Prerequisite title="未残留已移除的 Docker 调度字段" command="rcctl doctor">

确认 `rc-manager-config` 未设置已移除的 `docker.nodeSelector` 或 `docker.tolerations`。见 [Doctor](../../operate/doctor.md)。

</Prerequisite>
<Prerequisite title="仅限 Linux Workspace">

`spec.os` 非 `linux` 的 <RcWorkspace /> 提交 `spec.docker` 时会被 API 拒绝。

</Prerequisite>
</Prerequisites>

## 工作原理 {#how-it-works}

设置 `Workspace.spec.docker.enabled: true` 后，控制器会在 <RcWorkspacePod /> 中注入名为 `docker` 的原生 sidecar（[`internal/k8s/podspec/docker.go`](../../../../../../internal/k8s/podspec/docker.go)）：

- **Sidecar 与模块：** 以 root 在 `rc-kube run` 下运行 `docker.dindImage`。`docker` <RcModule>模块</RcModule>（[`internal/rckube/dockerd`](../../../../../../internal/rckube/dockerd/)）校验 Docker 模式，带有限重试地完成 cgroup 嵌套配置，拉起 `dockerd` 并在其退出时自动重启。
- **Socket 与 CLI：** `dockerd` 监听 `/run/rc/docker/docker.sock`（位于与运行时容器共享的小容量 tmpfs）。所有进程自动获得 `DOCKER_HOST=unix:///run/rc/docker/docker.sock`，`docker` CLI 开箱即用。
- **独立数据卷：** `/var/lib/docker` 始终挂载在独立卷上，不占用 home 卷（见[存储](#storage)）。
- **资源配额：** 未启用 Pod 级资源时，sidecar 从 <RcWorkspace /> 的 CPU 与内存中划出四分之一（区间为 `100m`–`2` CPU、`256Mi`–`4Gi`，且不超过总量一半）；启用 `runtime.podLevelResources: true` 后，运行时容器与 `dockerd` 共享同一份 Pod 级 cgroup 预算。

```mermaid
flowchart LR
  subgraph pod["Workspace Pod"]
    rt["运行时容器<br/>rc-kube + 你的进程<br/>DOCKER_HOST=unix:///run/rc/docker/docker.sock"]
    sock["/run/rc/docker<br/>(tmpfs)"]
    dk["docker sidecar<br/>rc-kube run → dockerd"]
  end
  data[("/var/lib/docker 卷")]
  rt -- "docker CLI" --> sock
  sock --> dk
  dk --> data
  class rt workspace
  class dk,sock env
  class data storage
```

### 延迟启动 {#lazy-start}

启用 `docker.lazy: true` 后，`docker` <RcModule>模块</RcModule>会立即绑定 `/run/rc/docker/docker.sock`，直到首个客户端连接才启动 `dockerd`：

- **加速 Pod 启动：** sidecar 不挂启动探针，运行时容器无需等待 `dockerd` 即可就绪。
- **降低空闲内存：** 未调用 Docker 的 Workspace 几乎不产生 `dockerd` 内存占用。
- **触发后常驻：** `dockerd` 一旦拉起便持续运行至容器停止，`docker compose up -d` 等后台容器保持存活。

## 运行时兼容性 {#runtime-compatibility}

sidecar 是否以特权运行取决于运行时的 Docker 模式。内置预设（[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)）按 <KubernetesRuntimeClass /> 名称前缀匹配，可通过 [RuntimeDefinition](../../../configuration/runtime-definitions.md) 覆盖。

<PlatformGrid :platforms="runtimes" min="14rem" />

安全边界见[隔离](../../operate/security/isolation.md#docker-in-docker)，其余运行时能力见[支持矩阵](../support-matrix.md)。

::: warning 不可信代码
在运行不可信代码的集群中切勿设置 `docker.allowUnsafeDefaultRuntime: true`。`runc` 上的特权容器可接管<KubernetesNode>节点</KubernetesNode>及其上的所有 <KubernetesPod />。
:::

## 为集群开启 Docker {#turn-on-docker-for-the-cluster}

在 [`rc-manager-config`](../../../configuration/manager-config.md) 中配置 `docker` 段。多租户安全方案是将 Docker <RcWorkspace /> 路由到 <TechKata>Kata</TechKata> CLH，配合裸 `Block` 卷与延迟启动（同 `charts/rc/examples/values-baremetal-kata.yaml`）：

```yaml
managerConfig:
  config:
    runtime:
      # 运行时容器和 dockerd 共享同一份 Pod cgroup 预算。
      podLevelResources: true
    docker:
      runtimeClass: kata-clh-runtime-rs
      storageClass: <block-storage-class>
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        docker:
          enabled: true   # 可选：默认开启 Docker
```

| 字段 | 默认值 | 含义 |
| --- | --- | --- |
| `docker.runtimeClass` | `""` | 启用 Docker 且未指定 `spec.runtimeClassName` 的 <TechLinux /> Workspace 使用的 <KubernetesRuntimeClass />，优先级高于 `defaults.workspace.runtimeClassName`。 |
| `docker.allowUnsafeDefaultRuntime` | `false` | 允许宿主机内核 `UnsafePrivileged` Docker（`runc`）的开关；关闭时此类 Workspace 因 `FeatureGateRefused` 失败。 |
| `docker.dindImage` | 见下文 | Docker-in-Docker sidecar 镜像。 |
| `docker.storageClass` | `""` | 临时 `/var/lib/docker` <KubernetesPVC /> 使用的 <KubernetesStorageClass />；留空则使用基于内存的 `emptyDir`。 |
| `docker.storageVolumeMode` | `filesystem` | `filesystem` 或 `block`；`block` 适配 Kata `virtio-blk`。 |
| `docker.defaultStorage` | `20Gi` | Workspace 未显式指定时的默认 Docker 卷大小。 |
| `docker.registryMirror` | `""` | 通过 `--registry-mirror` 传给 `dockerd` 的拉取镜像代理。 |
| `docker.lazy` | `false` | 延迟至首次 socket 连接时启动 `dockerd`。 |
| `defaults.workspace.docker.enabled` | 未设置 | 为未声明 `spec.docker` 的 Linux Workspace 默认开启 Docker；需同时配置 `docker.runtimeClass` 或 `docker.allowUnsafeDefaultRuntime`。 |

完整字段见 [manager 配置参考](../../../reference/manager-config.md#docker)。`docker.nodeSelector` 与 `docker.tolerations` 已经移除，调度规则请改写到匹配该 Docker RuntimeClass 的 <RcRuntimeDefinition /> 中。

### 各层的默认 `dindImage` 不同 {#dind-image}

| 层级 | 取值 | 来源 |
| --- | --- | --- |
| <RcManager>manager</RcManager> 内置默认值 | `docker:28-dind` | [`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go) 中的 `DefaultDockerDinDImage` |
| <TechHelm>Helm chart</TechHelm> | `docker:29-dind` | [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) 中的 `managerConfig.config.docker.dindImage` |
| `values-kind.yaml` 预设 | `docker:28-dind` | `charts/rc/examples/values-kind.yaml` |

- **Helm 与裸 manager 差异：** 未覆盖的 Helm 安装运行 `docker:29-dind`；未设置 `docker.dindImage` 启动的 manager（如不含 `docker` 段的 Kustomize 清单）回退到 `docker:28-dind`。
- **显式固定与灰度：** 建议显式固定 `docker.dindImage`；使用私有镜像仓库时同步该镜像（见[镜像仓库与升级](../../operate/registries-and-upgrades.md)），后续版本变更可通过 `rollouts.dockerDinDImage` 分批发布。

## 存储 {#storage}

控制器按以下优先级决定 `/var/lib/docker` 卷（[`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go)）：

| 情况 | 卷类型 | 生命周期 |
| --- | --- | --- |
| <RcWorkspace /> 设置了 `spec.docker.volume` | 归属该 Workspace 的 <KubernetesPVC /> `<workspace>-docker`（<KubernetesStorageClass /> 默认取 `docker.storageClass`，大小默认取 `docker.defaultStorage`） | 跨挂起与重启保留，记录于 `status.dockerVolumeClaimName` |
| 设置了 `docker.storageClass` | 预创建的临时 PVC `<workspace>-docker-ephemeral`，模式取 `docker.storageVolumeMode` | Workspace 挂起时删除；开启<RcStorageArchive>存储归档</RcStorageArchive>时在归档完成后删除 |
| 两者均未设置 | 基于内存的 `emptyDir`（客户机 tmpfs），上限为 `docker.defaultStorage` | <KubernetesPod /> 停止时丢失 |

::: tip 为什么在 Kata 上不用普通 emptyDir
在 <TechKata>Kata</TechKata> 下，磁盘 `emptyDir` 经由 `virtio-fs`，`overlay2` 无法工作并会回退至 `vfs`。裸 `Block` PVC（`virtio-blk`，由 `mount-docker-data` sidecar 在客户机内格式化为 ext4）或客户机 tmpfs 可保留原生 `overlay2`。采用 tmpfs 时需为 Kata <KubernetesNode>节点</KubernetesNode>预留对应内存。
:::

持久 Docker 卷示例：

```yaml
spec:
  docker:
    enabled: true
    volume:
      size: 50Gi
      storageClassName: <storage-class>
```

::: warning Block 模式仅适用于临时 Docker 卷
`mount-docker-data` sidecar 仅在控制器将卷标记为 `Block` 时执行格式化与挂载。当前实现仅对临时卷（`docker.storageVolumeMode: block`）和<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>卷设置该标记，不包含持久化的 `spec.docker.volume`（[`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go) 中的 `syncPersistentDockerPVC`）。持久 Docker 卷请保持 `Filesystem` 模式。
:::

## 在 Workspace 中使用 Docker {#use-docker-in-a-workspace}

通过 `rcctl workspace create --docker` 启用；集群默认开启时，可用 `--docker=false` 显式关闭：

```sh
rcctl -n development workspace create builder \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --docker
rcctl -n development exec builder -- docker run --rm hello-world
```

等效清单写法：

```yaml
spec:
  docker:
    enabled: true
```

若目标运行时不支持 Docker，Workspace 会阻塞并在状态条件中报告原因：

- **`IncompatibleRuntimeCapabilities`：** 运行时禁用了 Docker（如 <TechGvisor />）。
- **`FeatureGateRefused`：** 使用 <TechRunc /> 但未开启 `docker.allowUnsafeDefaultRuntime: true`。
- **`DockerUnavailable`：** 非 <TechLinux /> Workspace（`spec.os` 非 `linux`）。

## 验证 {#verify}

在 <TechKata>Kata</TechKata> CLH 上校验客户机内核、块设备与延迟启动的 `dockerd`：

```sh
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker
rcctl -n smoke-test exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'
```

完整的 Kata 配置与<KubernetesNode>节点</KubernetesNode>规格规划见 [Kata Containers](../runtimes/kata.md#deploy-kata-clh-with-lazy-docker-in-docker)。

## 下一步 {#next-steps}

- [GPU](gpu.md)：在 Docker-in-Docker 容器中使用 GPU。
- [部署指南](../README.md)：将 Docker 与存储、归档及 <RcDatad /> 组合部署。
