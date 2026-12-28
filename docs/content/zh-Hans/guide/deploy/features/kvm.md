# KVM

仅需启动硬件加速微虚拟机或虚拟机的工作负载才依赖<KubernetesNode>节点</KubernetesNode>上的 <TechLinux /> <TechKVM /> 设备（`/dev/kvm`）。常规 <TechRunc /> 与 <TechGvisor /> <RcWorkspace /> 无需 KVM。

## 哪些部分需要 KVM {#what-needs-kvm}

| 组件 | 依赖 `/dev/kvm` 的原因 | 调度方式 | 验证状态 |
| --- | --- | --- | --- |
| <TechKata>Kata</TechKata> CLH <RcWorkspace />（`kata-clh-runtime-rs`） | 每个 <KubernetesPod /> 为独立 Cloud Hypervisor 微虚拟机 | Kata 运行时仅安装于 KVM <KubernetesNode>节点</KubernetesNode>；可通过 <RcRuntimeDefinition /> 附加节点选择器 | [支持矩阵](../support-matrix.md)中为 GA（多租户） |
| <RcActor>needy Actor</RcActor> runner Pod | 每个 actor 运行于 <TechFirecracker /> 微虚拟机（`linux-firecracker` 驱动） | `needy.kvmResource`、`needy.kvmNodeSelector`、`needy.kvmTolerations`、`needy.kvmGroup` | 仅含 fake client 与 schema 测试 |
| needy daemon（可选） | 构建尚未缓存的镜像层 | `needy.daemonKvm: true` | 同上 |
| <TechAndroid /> 与 QEMU <RcDevice /> | 驱动默认 `requireKvm: true` | <RcDeviceDefinition /> 驱动配置 | **提议中**，见[概念](../../get-started/concepts.md#devices) |

以下场景**不**使用节点上的 `/dev/kvm`：

- **Kata Workspace 内的 <TechDocker />：** `dockerd` 运行在微虚拟机客户机内核中，不直接打开 `/dev/kvm`。
- **在 Workspace 内自建虚拟机：** rc 当前未提供向 Workspace 容器挂载 `/dev/kvm` 的配置。`rc-kube modules --probe` 可探测 `/dev/kvm` 是否可用（见[验证](#verify)），但没有 RuntimeDefinition <RcCapability>能力</RcCapability>声明该设备（[`internal/rckube/module/catalogue.go`](../../../../../../internal/rckube/module/catalogue.go)）。

## 前提条件 {#prerequisites}

前三项检查在目标 KVM <KubernetesNode>节点</KubernetesNode>执行，其余在本机执行。嵌套虚拟化检查见[准备节点](#prepare-the-nodes)。

<Prerequisites>
<Prerequisite title="节点支持硬件虚拟化" command="grep -c -E 'vmx|svm' /proc/cpuinfo">

在节点执行。结果大于 `0` 表示固件已启用 Intel VT-x（`vmx`）或 AMD-V（`svm`）。云虚拟机需选择支持嵌套虚拟化或裸金属实例；否则改用 [gVisor](../runtimes/gvisor.md)。

</Prerequisite>
<Prerequisite title="已加载 KVM 内核模块" command="lsmod | grep kvm">

在节点执行，确认已加载 `kvm` 及 `kvm_intel` 或 `kvm_amd`。

</Prerequisite>
<Prerequisite title="/dev/kvm 存在" command="ls -l /dev/kvm">

在节点执行，确认其为字符设备，并记录所属组供 <RcActor>needy Actor</RcActor> 配置使用。

</Prerequisite>
<Prerequisite title="KVM 节点已打标签" command="kubectl get nodes -l feature.node.kubernetes.io/kvm=true">

可由 Node Feature Discovery 自动添加或手动打标，见[为 KVM 节点打标签](#label-the-kvm-nodes)。

</Prerequisite>
<Prerequisite title="needy Actor：设备插件已暴露 /dev/kvm" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,KVM:.status.allocatable.devices\.kubevirt\.io/kvm'">

将命令中的 `devices.kubevirt.io/kvm` 替换为实际插件注册的资源名。<TechKata>Kata</TechKata> CLH <RcWorkspace /> 不需要该插件。

</Prerequisite>
</Prerequisites>

## 准备节点 {#prepare-the-nodes}

若<KubernetesNode>节点</KubernetesNode>本身为虚拟机，确认嵌套虚拟化已开启（输出 `Y` 或 `1`）：

```sh
# 在虚拟机中：嵌套虚拟化已开启（Y 或 1）
cat /sys/module/kvm_intel/parameters/nested 2>/dev/null || cat /sys/module/kvm_amd/parameters/nested
```

记录 `/dev/kvm` 所属组（通常为 `kvm`）的数字 GID（`getent group kvm`）；needy runner <KubernetesPod /> 需将其配置到 `supplementalGroups` 才能打开设备。

## 为 KVM 节点打标签 {#label-the-kvm-nodes}

rc 通过 `feature.node.kubernetes.io/kvm: "true"` 标签调度 KVM 工作负载（与 [Node Feature Discovery](https://github.com/kubernetes-sigs/node-feature-discovery) 一致）。开启内置子 chart 自动维护标签：

```yaml
node-feature-discovery:
  enabled: true
```

或手动为<KubernetesNode>节点</KubernetesNode>打标：

```sh
kubectl label node <node> feature.node.kubernetes.io/kvm=true
```

## Kata CLH Workspace {#kata-clh-workspaces}

在 <TechHelm /> chart 中，`kata-deploy` 的默认配置（[`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml)）仅将 <TechKata /> 安装在带标签的 KVM <KubernetesNode>节点</KubernetesNode>上：

```yaml
kata-deploy:
  enabled: true
  defaultShim:
    amd64: clh-runtime-rs
  nodeSelector:
    feature.node.kubernetes.io/kvm: "true"
```

通过 <RcRuntimeDefinition /> 将 Kata <RcWorkspacePod /> 固定到同一批节点（摘自 [RuntimeDefinition](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods)）：

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-clh
spec:
  updatePolicy: Pin
  match:
    runtimeClasses: ["kata-*"]
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
```

完整的 Kata 配置（Helm values、Cloud Hypervisor drop-in 与内存规划）见 [Kata Containers](../runtimes/kata.md)。

## needy Actor {#needy-actors}

未配置 `needy.kvmResource` 时，所有 <RcActor /> 均报错 `the manager has no KVM resource (--needy-kvm-resource)`。在 `rc-manager-config` 中配置 `needy` 段（将占位值 `kvmGroup: 36` 替换为节点上 `/dev/kvm` 的实际 GID）：

```yaml
managerConfig:
  config:
    needy:
      image: registry.example.com/needy:<version>
      # 你的 KVM 设备插件提供的扩展资源
      kvmResource: devices.kubevirt.io/kvm
      kvmNodeSelector:
        feature.node.kubernetes.io/kvm: "true"
      kvmTolerations:
        - key: example.com/kvm
          operator: Exists
          effect: NoSchedule
      # KVM 节点上拥有 /dev/kvm 的 GID；0 表示不添加附加组
      kvmGroup: 36
      # 可选：让 daemon 也运行在 KVM 节点上，以便它自己构建镜像步骤
      daemonKvm: false
```

| 字段 | 参数 | 作用 |
| --- | --- | --- |
| `needy.kvmResource` | `--needy-kvm-resource` | 为 <KubernetesPod /> 首个容器添加数量为 `1` 的该资源 limit。运行 Actor 或启用 `daemonKvm: true` 时必填。 |
| `needy.kvmNodeSelector` | `--needy-kvm-node-selector` | 写入 Pod 的 `nodeSelector`。 |
| `needy.kvmTolerations` | `--needy-kvm-tolerations` | 写入 Pod 的 `tolerations`。 |
| `needy.kvmGroup` | `--needy-kvm-group` | 非 `0` 时写入 Pod 的 `securityContext.supplementalGroups`，不可为负数。 |
| `needy.daemonKvm` | `--needy-daemon-kvm` | 为 needy daemon 应用相同的调度与设备配置。 |

来源：[`internal/objects/workspaces/needy/specs.go`](../../../../../../internal/objects/workspaces/needy/specs.go) 中的 `applyKVM`，以及 [manager 配置参考](../../../reference/manager-config.md)。

- **Helm 参数优先级：** <TechHelm /> 值 `needyKvmGroup` 会向 <RcManager>manager</RcManager> 传入 `--needy-kvm-group`，其优先级高于 `rc-manager-config`。请仅在一处设置该 GID。

> [!IMPORTANT]
> `needy` 段仅在 manager 启动时加载。修改配置前需排空活跃 Actor，更新后重启 manager。见[修改 `needy` 设置](../../../configuration/manager-config.md#change-needy-settings)。

## 验证 {#verify}

确认[前提条件](#prerequisites)全部通过后执行：

```sh
# Kata Workspace 启动了自己的客户机内核
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs
rcctl -n smoke-test exec smoke-kata -- uname -r

# needy runner Pod 拿到了设备和组
kubectl -n <namespace> get pod <actor-runner-pod> \
  -o jsonpath='{.spec.containers[0].resources.limits}{"\n"}{.spec.securityContext.supplementalGroups}'
```

在任意包含 `rc-kube` 的 <KubernetesPod /> 中，`rc-kube modules --probe` 会执行 `kvm` 探测；当 `/dev/kvm` 可读写打开且 `KVM_GET_API_VERSION` 返回 `12` 时探测通过（[`internal/rckube/module/kvm.go`](../../../../../../internal/rckube/module/kvm.go)）：

```sh
rcctl -n development exec <workspace> -- /opt/rc/bin/rc-kube modules --probe
```

## 故障排查 {#troubleshooting}

| 现象 | 原因 | 解决方法 |
| --- | --- | --- |
| <RcActor /> 报告 `the manager has no KVM resource (--needy-kvm-resource)` | `needy.kvmResource` 为空 | 配置该字段并重启 <RcManager>manager</RcManager>。 |
| 配置校验失败，提示 `required when daemonKvm is true` | 开启 `daemonKvm: true` 但未配置 KVM 资源 | 设置 `needy.kvmResource`，或关闭 `daemonKvm`。 |
| runner <KubernetesPod /> 长期处于 `Pending` | 无<KubernetesNode>节点</KubernetesNode>上报 KVM 资源，或未匹配选择器与容忍 | 检查设备插件、节点标签与污点。 |
| `kvm` 探测返回 `cannot use /dev/kvm` | 进程缺少打开设备的权限 | 将 `needy.kvmGroup`（或 Pod 附加组）设为 `/dev/kvm` 的所属 GID。 |
| <TechKata>Kata</TechKata> Pod 在部分节点无法启动 | 节点缺少 `/dev/kvm` 或未安装 Kata | 确保 `kata-deploy.nodeSelector` 与 <RcRuntimeDefinition /> 节点选择器使用同一 KVM 标签。 |

## 下一步 {#next-steps}

- [隔离](../../operate/security/isolation.md)：微虚拟机运行时的隔离边界。
