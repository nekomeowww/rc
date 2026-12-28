# 预热池

通过 <RcWorkspaceWarmPool />，rc 会在请求到来前预先启动 <TechLinux /> <KubernetesPod /> 并格式化 home <KubernetesPVC />，使全新 <RcWorkspace /> 直接认领就绪 Pod，在一秒内完成启动。适用于高频创建全新沙箱的共享或繁忙<KubernetesNamespace>命名空间</KubernetesNamespace>；按群组或比例灰度变更见[渐进式发布](../../configuration/rollouts.md)。

## 前提条件 {#prerequisites}

<Prerequisites>
<Prerequisite title="已安装 WorkspaceWarmPool CRD" command="kubectl get crd workspacewarmpools.workspaces.rc.ayaka.io" />
<Prerequisite title="对普通 Workspace 可用的 Linux 运行时和 StorageClass" command="kubectl get runtimeclass
kubectl get storageclass">

见[选择运行时](../deploy/runtimes/README.md)和[存储卷](storage-volumes.md)。

</Prerequisite>
<Prerequisite title="预热 Pod 所需的空闲容量" command="kubectl -n <namespace> describe resourcequota">

命名空间能容纳 `spec.replicas` 个预热 Pod 及其 PVC。没有输出表示该命名空间没有配额。

</Prerequisite>
<Prerequisite title="具备创建预热池的权限" command="kubectl -n <namespace> auth can-i create workspacewarmpools.workspaces.rc.ayaka.io" />
</Prerequisites>

## 预热池能加速什么 {#what-a-warm-pool-speeds-up}

| 场景 | 是否使用预热池 | 说明 |
| --- | :---: | --- |
| 创建全新 <RcWorkspace /> | 是 | 低于 1 秒；直接认领已启动的 <TechLinux /> <KubernetesPod />（含 <TechKata>Kata</TechKata> CLH microVM）与已准备好的 home <KubernetesPVC />。 |
| `Block`（`virtio-blk`）与 `Filesystem` PVC | 是 | 支持两种 `volumeMode`、可选 `docker.enabled: true` 及 `rc-manager-config` 的 `rollouts`。 |
| 唤醒 `WarmSuspended` 或 `Archived` Workspace | 否 | 挂起状态的 Workspace 已绑定专属 home PVC 或 <TechS3 /> 归档，必须挂接或恢复原卷。 |
| 开启 `spec.dataPlane.enabled: true` 的 Workspace | 否 | 自动回退为冷创建（见[限制](#limits)）。 |

## 限制 {#limits}

> [!IMPORTANT]
> - **开启 <RcDatad /> 的 <RcWorkspace /> 只能冷创建：** 每 Workspace 独立的 SPIFFE ID（`spiffe://<trust-domain>/ns/<ns>/ws/<name>`）无法在认领前签发，因此 `spec.dataPlane.enabled: true` 的 Workspace 会回退为冷创建。
> - **<TechKata>Kata</TechKata> 要求 `spec.resources` 完全一致：** 在 `runc` 下，同 QoS 类别内请求不同 CPU 或内存的 Workspace 可通过 `pods/resize` 就地调整已接管 <KubernetesPod /> 的规格；而在 Kata CLH 下，microVM 的 vCPU 与内存 `limits` 在启动时固定，因此 `WorkspaceWarmPool.spec.resources` 必须与 Workspace 完全一致。

- **单<KubernetesNamespace>命名空间</KubernetesNamespace>作用域：** `WorkspaceWarmPool` 仅服务于所在命名空间。在单租户单命名空间架构下，为每个租户维护预热副本会成倍放大闲置成本，建议仅用于共享、高并发或活跃租户命名空间。
- **仅限基础 Workspace：** 配置以下任意一项的 Workspace 均会回退为冷创建：<RcWorkspaceEnvironment />、服务、<KubernetesConfigMap /> 或 <KubernetesSecret /> 引用、<RcCredential /> 或 <RcAgentCredential />、挂载、<RcActor>needy Actor</RcActor>、GPU 或资源声明、<KubernetesServiceAccount />、优先级类、<KubernetesNode>节点</KubernetesNode>选择器、容忍度、亲和性或持久 <TechDocker /> 卷。非 <TechLinux /> Workspace 同样走冷创建。
- **模板严格匹配：** 仅当镜像、Docker 模式、<KubernetesRuntimeClass />、home 卷模式与 QoS 类别完全匹配时才触发认领。

## 创建预热池 {#create-a-warm-pool}

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceWarmPool
metadata:
  name: default-kata
  namespace: development
spec:
  replicas: 2
  image: ghcr.io/nekomeowww/rc/runner:<version>
  runtimeClassName: kata-clh-runtime-rs
  storage:
    storageClassName: topolvm-thin
    volumeMode: Block
    size: 20Gi
  resources:
    requests:
      cpu: "1"
      memory: 2Gi
    limits:
      cpu: "4"
      memory: 8Gi
  docker:
    enabled: true
```

通过 `spec.warmPoolRef.name: default-kata` 或 `rcctl workspace create --warm-pool default-kata` 从该预热池认领 Pod。

## 默认从池中认领 {#claim-from-a-pool-by-default}

在 `managerConfig.config` 中添加 `defaults.rules`，即可让 `development` 中未指定 `spec.warmPoolRef` 的新 <RcWorkspace /> 默认从 `default-kata` 认领：

```yaml
managerConfig:
  config:
    defaults:
      rules:
        - name: dev-warm-pool
          matchNamespaces: ["development"]
          workspace:
            warmPoolRef:
              name: default-kata
```

## 渐进式发布与预热池 {#rollouts-and-warm-pools}

`WorkspaceWarmPool` 在预热 <KubernetesPod /> 时会实时求值 `rc-manager-config` 中的 `rollouts.*`。当渐进发布改变了计算出的模板时，控制器仅替换空闲的预热 Pod，已认领的 <RcWorkspace /> 不受影响（[渐进式发布](../../configuration/rollouts.md#rollouts-and-warm-pools)）。

## 后续步骤 {#next-steps}

- [镜像仓库与升级](registries-and-upgrades.md)：同步私有镜像，避免预热 <KubernetesPod /> 拉取公网镜像。
- [渐进式发布](../../configuration/rollouts.md)：平滑滚动更新预热池模板。
- [性能](performance.md)：预热池延迟基线数据。
