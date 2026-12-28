# 预热池

本页帮助你配置 `WorkspaceWarmPool`，让新 <RcWorkspace /> 在一秒内启动。

`WorkspaceWarmPool` 会在有人请求之前，预先启动 <TechLinux /> <KubernetesPod /> 并格式化好主目录 <KubernetesPVC />。新 Workspace 直接认领其中一个预热 Pod，而不是自己创建。当一个共享<KubernetesNamespace>命名空间</KubernetesNamespace>需要创建大量全新沙箱时，使用预热池。关于按群组或百分比发布，见[渐进式发布](../../configuration/rollouts.md)。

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
<Prerequisite title="你能创建预热池" command="kubectl -n <namespace> auth can-i create workspacewarmpools.workspaces.rc.ayaka.io" />
</Prerequisites>

## 预热池能加速什么 {#what-a-warm-pool-speeds-up}

| 场景 | 使用预热池 | 说明 |
| --- | :---: | --- |
| 创建全新 <RcWorkspace /> | 是 | 少于 1 秒。认领一个已启动的 <TechLinux /> <KubernetesPod />（包括 <TechKata>Kata</TechKata> CLH microVM）和一个已准备好的主目录 <KubernetesPVC />。 |
| `Block`（`virtio-blk`）和 `Filesystem` PVC | 是 | 两种 `volumeMode` 取值、可选的 `docker.enabled: true` 以及 `rc-manager-config` 的 `rollouts` 都可用。 |
| 唤醒 `WarmSuspended` 或 `Archived` 的 Workspace | 否 | 挂起的 Workspace 已经拥有自己的主目录 PVC（或 <TechS3 /> 归档），必须挂接或恢复它。 |
| 设置了 `spec.dataPlane.enabled: true` 的 Workspace | 否 | 回退为冷创建。见下文。 |

## 限制 {#limits}

> [!IMPORTANT]
> - **开启 <RcDatad /> 的 <RcWorkspace /> 采用冷创建。** 每个 Workspace 的 SPIFFE ID（`spiffe://<trust-domain>/ns/<ns>/ws/<name>`）在认领之前不可能存在，所以设置了 `spec.dataPlane.enabled: true` 的 Workspace 会回退为冷创建。
> - **<TechKata>Kata</TechKata> 需要 `spec.resources` 完全匹配。** 在 `runc` 上，如果认领方 Workspace 在同一 QoS 类别内请求了不同的 CPU 或内存，会通过 `pods/resize` 就地调整所接管 <KubernetesPod /> 的资源。在 Kata CLH 下，microVM 的 vCPU 和内存 `limits` 在虚拟机启动时就已固定，所以 `WorkspaceWarmPool.spec.resources` 必须与 Workspace 完全一致。

- **单一<KubernetesNamespace>命名空间</KubernetesNamespace>。** `WorkspaceWarmPool` 只服务于它所在命名空间中的 Workspace。如果每个租户一个命名空间，在每个租户命名空间中都放置预热副本会成倍增加空闲成本。请把预热池用于共享或繁忙的命名空间，以及活跃的租户。
- **仅限简单 Workspace。** Workspace 设置了以下任意一项时会冷创建：<RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>、服务、<KubernetesConfigMap /> 或 <KubernetesSecret /> 引用、<RcCredential /> 或 <RcAgentCredential />、挂载、<RcActor>needy Actor</RcActor>、GPU 或资源声明、<KubernetesServiceAccount />、优先级类、<KubernetesNode>节点</KubernetesNode>选择器、容忍度、亲和性，或持久化 <TechDocker /> 卷。非 <TechLinux /> Workspace 也会冷创建。
- **模板匹配。** 只有当镜像、Docker 模式、<KubernetesRuntimeClass />、home 卷模式和 QoS 类别都匹配时，Workspace 才会认领预热 Pod。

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

当 <RcWorkspace /> 设置了 `spec.warmPoolRef.name: default-kata`，或通过 `rcctl workspace create --warm-pool default-kata` 创建时，会从这个池中认领。

## 默认从池中认领 {#claim-from-a-pool-by-default}

要让 `development` 中未设置 `spec.warmPoolRef` 的新 <RcWorkspace /> 从 `default-kata` 认领，在 `managerConfig.config` 中添加一条 `defaults.rules`：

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

`WorkspaceWarmPool` 在预热 <KubernetesPod /> 时会计算 `rc-manager-config` 的 `rollouts.*`。当某次发布改变了解析出的模板时，控制器会替换空闲的预热 Pod。已经认领了 Pod 的 <RcWorkspace /> 不受影响。见[渐进式发布](../../configuration/rollouts.md#rollouts-and-warm-pools)。

## 后续步骤 {#next-steps}

- [镜像仓库与升级](registries-and-upgrades.md)：镜像所需镜像，让预热 <KubernetesPod /> 启动时无需从公网拉取。
- [渐进式发布](../../configuration/rollouts.md)：逐步修改预热池模板。
- [性能](performance.md)：预热池的参考基线。
