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

本页说明 <RcWorkspace /> 中的 <TechDocker /> 如何工作，以及集群运维人员如何开启它。开启 Docker 后，<TechLinux /> Workspace 中的进程可以在属于自己的隔离 Docker 守护进程上运行 `docker build`、`docker run`、`docker compose` 和 `buildx`。

Docker 是一项集群功能：运维人员在 <RcManager>manager</RcManager> 配置中选好安全的运行时和存储，然后由每个 Workspace 自行开启（或由集群默认开启）。Docker 只支持 Linux Workspace。

## 前提条件 {#prerequisites}

集群运维人员在本机检查一次以下内容。

<Prerequisites check="kubectl get runtimeclass
kubectl get storageclass
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'
rcctl doctor">
<Prerequisite title="一个能运行 dockerd 的 RuntimeClass" command="kubectl get runtimeclass">

Kata CLH（`kata*`）或 <TechSysbox />（`sysbox*`）的 <KubernetesRuntimeClass />，例如 `kata-clh-runtime-rs`。`runc` 只有在 `docker.allowUnsafeDefaultRuntime: true` 时可用；<TechGvisor /> 不可用。见[运行时兼容性](#runtime-compatibility)。

</Prerequisite>
<Prerequisite title="Docker 卷的 StorageClass（可选）" command="kubectl get storageclass">

只有设置了 `docker.storageClass` 才需要。Kata 请使用提供 `Block` 卷的 StorageClass。不设置时，`/var/lib/docker` 是基于内存的 `emptyDir`。

</Prerequisite>
<Prerequisite title="manager 的 Docker 配置" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'">

即 `rc-manager-config` 中的 `docker` 配置，见[为集群开启 Docker](#turn-on-docker-for-the-cluster)。

</Prerequisite>
<Prerequisite title="没有已移除的 Docker 调度字段" command="rcctl doctor">

如果 <RcManager>manager</RcManager> 配置仍设置了 `docker.nodeSelector` 或 `docker.tolerations`，`rcctl doctor` 会报告出来。见 [Doctor](../../operate/doctor.md)。

</Prerequisite>
<Prerequisite title="Linux Workspace">

API 会拒绝 `spec.os` 不是 `linux` 的 <RcWorkspace /> 设置 `spec.docker`。

</Prerequisite>
</Prerequisites>

## 工作原理 {#how-it-works}

`Workspace.spec.docker.enabled: true` 会在 <RcWorkspacePod /> 中加入一个名为 `docker` 的原生 sidecar（[`internal/k8s/podspec/docker.go`](../../../../../../internal/k8s/podspec/docker.go)）：

- sidecar 以 root 身份、在 `rc-kube run` 之下运行 Docker-in-Docker 镜像（`docker.dindImage`）。`rc-kube` 的 `docker` <RcModule>模块</RcModule>（[`internal/rckube/dockerd`](../../../../../../internal/rckube/dockerd/)）检查 Docker 模式，以有限次数的重试完成 cgroup 嵌套设置，运行 `dockerd`，并在它退出时重启。
- `dockerd` 监听 `/run/rc/docker/docker.sock`，它位于与运行时容器共享的一个小 tmpfs 上。每个进程都会得到 `DOCKER_HOST=unix:///run/rc/docker/docker.sock`，所以 `docker` CLI 无需配置即可使用。
- `/var/lib/docker` 放在单独的卷上，从不放在 home 卷上（见[存储](#storage)）。
- 没有开启 Pod 级资源时，sidecar 会从 <RcWorkspace /> 的 CPU 和内存中分走一份：各取四分之一，CPU 至少 `100m`、内存至少 `256Mi`，最多 `2` 个 CPU 和 `4Gi`，且从不超过一半。开启 `runtime.podLevelResources: true` 后，运行时容器和 `dockerd` 改为共享同一份 Pod 级预算。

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

设置 `docker.lazy: true` 后，`docker` 模块会立即绑定 Docker socket，直到第一个客户端连接时才启动 `dockerd`。这种模式下 sidecar 没有启动探针，所以运行时容器无需等待 `dockerd` 就能启动，空闲的 Workspace 几乎不占用 `dockerd` 内存。`dockerd` 一旦启动就会一直运行到容器停止，所以 `docker compose up -d` 启动的数据库等后台容器会持续运行。

## 运行时兼容性 {#runtime-compatibility}

sidecar 是否以特权运行，取决于 <RcWorkspace /> 运行时的 Docker 模式。内置预设（[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)）按 <KubernetesRuntimeClass /> 名称的前缀匹配；[RuntimeDefinition](../../../configuration/runtime-definitions.md) 可以修改它们。

<PlatformGrid :platforms="runtimes" min="14rem" />

安全模型见[隔离](../../operate/security/isolation.md#docker-in-docker)，各运行时的其他功能见[支持矩阵](../support-matrix.md)。

::: warning 不可信代码
如果集群中的 Workspace 会运行你不信任的代码，不要设置 `docker.allowUnsafeDefaultRuntime: true`。`runc` 上的特权容器可以接管<KubernetesNode>节点</KubernetesNode>及其上的所有 <KubernetesPod />。
:::

## 为集群开启 Docker {#turn-on-docker-for-the-cluster}

设置 [`rc-manager-config`](../../../configuration/manager-config.md) 的 `docker` 部分。安全的配置是把 Docker <RcWorkspace /> 路由到 <TechKata>Kata</TechKata> CLH，使用裸 `Block` Docker 卷并延迟启动，与 `charts/rc/examples/values-baremetal-kata.yaml` 相同：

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
| `docker.runtimeClass` | `""` | 开启了 Docker 且没有设置 `spec.runtimeClassName` 的 <TechLinux /> Workspace 使用的 <KubernetesRuntimeClass />。它优先于 `defaults.workspace.runtimeClassName`。 |
| `docker.allowUnsafeDefaultRuntime` | `false` | 宿主机内核上 `UnsafePrivileged` Docker（`runc`）的开关。没有它，这类 Workspace 会因 `FeatureGateRefused` 失败。 |
| `docker.dindImage` | 见下文 | Docker-in-Docker sidecar 镜像。 |
| `docker.storageClass` | `""` | 临时 `/var/lib/docker` <KubernetesPVC /> 的 <KubernetesStorageClass />。为空时使用基于内存的 `emptyDir`。 |
| `docker.storageVolumeMode` | `filesystem` | `filesystem` 或 `block`。`block` 适合 Kata 的 `virtio-blk`。 |
| `docker.defaultStorage` | `20Gi` | Workspace 没有设置时 Docker 卷的大小。 |
| `docker.registryMirror` | `""` | 以 `--registry-mirror` 传给 `dockerd` 的拉取镜像代理。 |
| `docker.lazy` | `false` | 在第一个 socket 连接时才启动 `dockerd`。 |
| `defaults.workspace.docker.enabled` | 未设置 | 为没有设置 `spec.docker` 的 Linux Workspace 开启 Docker。需要 `docker.runtimeClass` 或 `docker.allowUnsafeDefaultRuntime`。 |

完整字段列表见 [manager 配置参考](../../../reference/manager-config.md#docker)。`docker.nodeSelector` 和 `docker.tolerations` 已被移除：请用匹配 Docker RuntimeClass 的 <RcRuntimeDefinition /> 表达 Docker 的调度位置。

### 各层的默认 `dindImage` 不同 {#dind-image}

| 层 | 值 | 来源 |
| --- | --- | --- |
| <RcManager>manager</RcManager> 内置默认值 | `docker:28-dind` | [`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go) 中的 `DefaultDockerDinDImage` |
| <TechHelm>Helm chart</TechHelm> | `docker:29-dind` | [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) 中的 `managerConfig.config.docker.dindImage` |
| `values-kind.yaml` 预设 | `docker:28-dind` | `charts/rc/examples/values-kind.yaml` |

不加覆盖的 Helm 安装运行 `docker:29-dind`。没有设置 `dindImage` 就启动的 manager（例如使用不含 `docker` 部分的 Kustomize 清单）运行 `docker:28-dind`。请显式设置 `docker.dindImage`；如果通过私有镜像仓库拉取，还要同步该镜像（见[镜像仓库与升级](../../operate/registries-and-upgrades.md)）。镜像变更可以用 `rollouts.dockerDinDImage` 按批次推出。

## 存储 {#storage}

控制器按以下顺序选择 `/var/lib/docker` 卷（[`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go)）：

| 情况 | 卷 | 生命周期 |
| --- | --- | --- |
| <RcWorkspace /> 设置了 `spec.docker.volume` | 一个由 Workspace 拥有的 <KubernetesPVC /> `<workspace>-docker`，按 `spec.docker.volume` 创建（<KubernetesStorageClass /> 默认取 `docker.storageClass`，大小默认取 `docker.defaultStorage`） | 在挂起和重启之间保留；记录在 `status.dockerVolumeClaimName` 中 |
| 设置了 `docker.storageClass` | 一个预先创建的临时 PVC `<workspace>-docker-ephemeral`，卷模式为 `docker.storageVolumeMode` | Workspace 挂起时删除；开启<RcStorageArchive>存储归档</RcStorageArchive>时在归档完成后删除 |
| 两者都没有 | 一个基于内存的 `emptyDir`（客户机 tmpfs），大小上限为 `docker.defaultStorage` | <KubernetesPod /> 停止时丢失 |

::: tip 为什么在 Kata 上不用普通 emptyDir
在 <TechKata>Kata</TechKata> 下，基于磁盘的 `emptyDir` 经过 `virtio-fs`，`overlay2` 在上面会失败，`dockerd` 会退回 `vfs`。裸 `Block` PVC（`virtio-blk`，由 `mount-docker-data` sidecar 在客户机中格式化为 ext4）或客户机 tmpfs 能保留原生 `overlay2`。tmpfs 卷占用内存，请据此规划 Kata <KubernetesNode>节点</KubernetesNode>。
:::

为 Workspace 设置持久的 Docker 卷：

```yaml
spec:
  docker:
    enabled: true
    volume:
      size: 50Gi
      storageClassName: <storage-class>
```

::: warning Block 模式只适用于临时 Docker 卷
只有当控制器把 Docker 卷标记为 `Block` 时，`mount-docker-data` sidecar 才会格式化并挂载它。在当前代码中，临时卷（`docker.storageVolumeMode: block`）和<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>卷会被标记，持久的 `spec.docker.volume` 不会（[`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go) 中的 `syncPersistentDockerPVC`）。请让持久 Docker 卷保持 `Filesystem` 模式。
:::

## 在 Workspace 中使用 Docker {#use-docker-in-a-workspace}

使用 `rcctl` 时，在 `workspace create` 上传入 `--docker`。如果集群默认开启了 Docker，传入 `--docker=false` 可以关闭：

```sh
rcctl -n development workspace create builder \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --docker
rcctl -n development exec builder -- docker run --rm hello-world
```

或者在 <RcWorkspace /> spec 中设置：

```yaml
spec:
  docker:
    enabled: true
```

如果运行时无法提供 Docker，Workspace 不会启动，其条件会给出原因：`IncompatibleRuntimeCapabilities`（例如 <TechGvisor />）、`FeatureGateRefused`（`runc` 上没有打开开关）或 `DockerUnavailable`（不是 <TechLinux /> Workspace）。

## 验证 {#verify}

在 <TechKata>Kata</TechKata> CLH 上检查客户机内核、块设备和延迟启动：

```sh
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker
rcctl -n smoke-test exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'
```

完整的 Kata 配置和<KubernetesNode>节点</KubernetesNode>规格见 [Kata Containers](../runtimes/kata.md#deploy-kata-clh-with-lazy-docker-in-docker)。

## 下一步 {#next-steps}

- [GPU](gpu.md)：在 Docker-in-Docker 容器中使用 GPU。
- [部署指南](../README.md)：把 Docker 与存储、归档和 <RcDatad /> 组合起来。
