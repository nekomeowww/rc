# KVM

本页说明 rc 的哪些部分需要 <TechLinux /> <TechKVM /> 设备（`/dev/kvm`），如何为它们准备<KubernetesNode>节点</KubernetesNode>，以及 rc 如何把这些 <KubernetesPod /> 调度到 KVM 节点上。

KVM 是 Linux 内核中的虚拟化程序。Pod 要用硬件加速启动虚拟机，所在节点就必须有 `/dev/kvm`。大多数 rc <RcWorkspace /> 并不需要：`runc` 和 <TechGvisor /> Workspace 没有它也能运行。只有下表中的部分才需要 KVM 节点。

## 哪些部分需要 KVM {#what-needs-kvm}

| 部分 | 为什么需要 `/dev/kvm` | rc 如何调度 | 证据 |
| --- | --- | --- | --- |
| <TechKata>Kata</TechKata> CLH <RcWorkspace />（`kata-clh-runtime-rs`） | 每个 <KubernetesPod /> 都是一台 Cloud Hypervisor 微虚拟机 | Kata 运行时只安装在 KVM <KubernetesNode>节点</KubernetesNode>上；<RcRuntimeDefinition /> 可以再加一个节点选择器 | [支持矩阵](../support-matrix.md)中为 GA（多租户） |
| <RcActor>needy Actor</RcActor> runner Pod | 每个 actor 运行在一台 <TechFirecracker /> 微虚拟机中（`linux-firecracker` actor 驱动） | `needy.kvmResource`、`needy.kvmNodeSelector`、`needy.kvmTolerations`、`needy.kvmGroup` | 仅有 fake client 和 schema 测试 |
| needy daemon（可选） | 构建尚未构建的镜像层 | `needy.daemonKvm: true` | 同上 |
| <TechAndroid /> 和 QEMU <RcDevice /> | 它们的驱动设置了 `requireKvm`，默认值为 `true` | <RcDeviceDefinition /> 的驱动配置 | **提议中**，见[概念](../../get-started/concepts.md#devices) |

以下两种情况不需要节点上的 KVM：

- **Kata Workspace 中的 <TechDocker />。** `dockerd` 运行在微虚拟机内部，本身不使用 `/dev/kvm`。
- **自己运行虚拟机的 Workspace。** 目前 rc 没有任何 Workspace 设置可以把 `/dev/kvm` 加到 Workspace 容器中。`rc-kube modules --probe` 会报告 Pod 是否有可用的 KVM 设备（见[验证](#verify)），但没有任何 RuntimeDefinition <RcCapability>能力</RcCapability>声明它（[`internal/rckube/module/catalogue.go`](../../../../../../internal/rckube/module/catalogue.go)）。

## 前提条件 {#prerequisites}

前三项检查在每个要运行 KVM 工作负载的<KubernetesNode>节点</KubernetesNode>上运行，其余在本机运行。[准备节点](#prepare-the-nodes)解释了节点上的检查。

<Prerequisites>
<Prerequisite title="节点支持硬件虚拟化" command="grep -c -E 'vmx|svm' /proc/cpuinfo">

在节点上运行。大于 0 表示 CPU 有 Intel VT-x（`vmx`）或 AMD-V（`svm`），并已在固件中开启。在云虚拟机上，需要支持嵌套虚拟化的实例类型或裸金属实例；否则请改用 [gVisor](../runtimes/gvisor.md)。

</Prerequisite>
<Prerequisite title="已加载 KVM 内核模块" command="lsmod | grep kvm">

在节点上运行。应看到 `kvm`，以及 `kvm_intel` 或 `kvm_amd`。

</Prerequisite>
<Prerequisite title="/dev/kvm 存在" command="ls -l /dev/kvm">

在节点上运行。它应是字符设备；为 <RcActor>needy Actor</RcActor> 记下它所属的组。

</Prerequisite>
<Prerequisite title="KVM 节点已打标签" command="kubectl get nodes -l feature.node.kubernetes.io/kvm=true">

标签由 Node Feature Discovery 设置，或由你手动设置。见[为 KVM 节点打标签](#label-the-kvm-nodes)。

</Prerequisite>
<Prerequisite title="needy Actor：有设备插件提供 /dev/kvm" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,KVM:.status.allocatable.devices\.kubevirt\.io/kvm'">

例如 `devices.kubevirt.io/kvm`；把命令中的资源名换成你的插件提供的名字。<TechKata>Kata</TechKata> CLH <RcWorkspace /> 不需要它。

</Prerequisite>
</Prerequisites>

## 准备节点 {#prepare-the-nodes}

除了[前提条件](#prerequisites)中的节点检查，如果<KubernetesNode>节点</KubernetesNode>本身是虚拟机，还要检查嵌套虚拟化：

```sh
# 在虚拟机中：嵌套虚拟化已开启（Y 或 1）
cat /sys/module/kvm_intel/parameters/nested 2>/dev/null || cat /sys/module/kvm_amd/parameters/nested
```

记下拥有 `/dev/kvm` 的组（通常是 `kvm`）及其数字 GID（`getent group kvm`）。needy runner <KubernetesPod /> 需要把这个 GID 作为附加组，才能打开该设备。

## 为 KVM 节点打标签 {#label-the-kvm-nodes}

rc 通过<KubernetesNode>节点</KubernetesNode>标签调度 KVM 工作负载。chart 使用 `feature.node.kubernetes.io/kvm: "true"`，这是 [Node Feature Discovery](https://github.com/kubernetes-sigs/node-feature-discovery) 为带 KVM 的节点设置的标签。开启内置的子 chart 即可安装它：

```yaml
node-feature-discovery:
  enabled: true
```

也可以手动给节点打标签：

```sh
kubectl label node <node> feature.node.kubernetes.io/kvm=true
```

## Kata CLH Workspace {#kata-clh-workspaces}

chart 可以通过 `kata-deploy` 安装 <TechKata />。[`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) 中的默认值只把运行时安装到带标签的 KVM <KubernetesNode>节点</KubernetesNode>上：

```yaml
kata-deploy:
  enabled: true
  defaultShim:
    amd64: clh-runtime-rs
  nodeSelector:
    feature.node.kubernetes.io/kvm: "true"
```

然后用 <RcRuntimeDefinition /> 把 Kata <RcWorkspacePod /> 固定到同样的节点上。下面是 [RuntimeDefinition](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods) 中的示例：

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

完整的 Kata 配置（<TechHelm /> values、Cloud Hypervisor drop-in 配置和内存规划）见 [Kata Containers](../runtimes/kata.md)。

## needy Actor {#needy-actors}

在<RcManager>管理器</RcManager>知道 KVM 资源之前，<RcActor /> 无法运行。没有设置 `needy.kvmResource` 时，每个 Actor 都会报告 `the manager has no KVM resource (--needy-kvm-resource)`。请在 `rc-manager-config` 中设置 `needy` 部分：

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

| 字段 | 参数 | rc 如何使用 |
| --- | --- | --- |
| `needy.kvmResource` | `--needy-kvm-resource` | 给 <KubernetesPod /> 的第一个容器加上该资源 `1` 个的 limit。Actor 必须设置它；`daemonKvm` 为 `true` 时也必须设置。 |
| `needy.kvmNodeSelector` | `--needy-kvm-node-selector` | 成为 Pod 的 `nodeSelector`。 |
| `needy.kvmTolerations` | `--needy-kvm-tolerations` | 成为 Pod 的 `tolerations`。 |
| `needy.kvmGroup` | `--needy-kvm-group` | 不为 `0` 时，成为 Pod 的 `securityContext.supplementalGroups`。不能为负数。 |
| `needy.daemonKvm` | `--needy-daemon-kvm` | 对 needy daemon 应用同样的调度和设备。 |

来源：[`internal/objects/workspaces/needy/specs.go`](../../../../../../internal/objects/workspaces/needy/specs.go) 中的 `applyKVM`，以及[管理器配置](../../../reference/manager-config.md)中的字段说明。

Helm 值 `needyKvmGroup` 会向管理器传入 `--needy-kvm-group`，而命令行参数的优先级高于 <KubernetesConfigMap />。请只在一个地方设置这个组。

> [!IMPORTANT]
> `needy` 部分只在管理器启动时生效。要修改它，请先排空正在运行的 Actor，再修改配置并重启管理器。见[修改 `needy` 设置](../../../configuration/manager-config.md#change-needy-settings)。

上面的 `36` 只是占位值，请使用你节点上的 GID。

## 验证 {#verify}

[前提条件](#prerequisites)都通过后：

```sh
# Kata Workspace 启动了自己的客户机内核
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs
rcctl -n smoke-test exec smoke-kata -- uname -r

# needy runner Pod 拿到了设备和组
kubectl -n <namespace> get pod <actor-runner-pod> \
  -o jsonpath='{.spec.containers[0].resources.limits}{"\n"}{.spec.securityContext.supplementalGroups}'
```

在任何带 `rc-kube` 的 <KubernetesPod /> 中，`rc-kube modules --probe` 都会运行一个 `kvm` 探测。当 `/dev/kvm` 是可读写打开的字符设备，且对 `KVM_GET_API_VERSION` 的回答为 `12` 时，探测通过（[`internal/rckube/module/kvm.go`](../../../../../../internal/rckube/module/kvm.go)）：

```sh
rcctl -n development exec <workspace> -- /opt/rc/bin/rc-kube modules --probe
```

## 故障排查 {#troubleshooting}

| 现象 | 原因 | 解决方法 |
| --- | --- | --- |
| <RcActor /> 报告 `the manager has no KVM resource (--needy-kvm-resource)` | `needy.kvmResource` 为空 | 设置它并重启<RcManager>管理器</RcManager>。 |
| 配置被拒绝，提示 `required when daemonKvm is true` | 设置了 `daemonKvm: true` 但没有 KVM 资源 | 设置 `needy.kvmResource`，或关闭 `daemonKvm`。 |
| runner <KubernetesPod /> 一直处于 `Pending` | 没有<KubernetesNode>节点</KubernetesNode>提供 KVM 资源，或没有节点匹配选择器和容忍 | 检查设备插件、节点标签和污点。 |
| `kvm` 探测提示 `cannot use /dev/kvm` | 进程无权打开该设备 | 把 `needy.kvmGroup`（或 Pod 的附加组）设为拥有 `/dev/kvm` 的 GID。 |
| <TechKata>Kata</TechKata> Pod 在部分节点上无法启动 | 节点没有 `/dev/kvm`，或没有安装 Kata | 让 `kata-deploy.nodeSelector` 和 <RcRuntimeDefinition /> 的节点选择器使用同一个 KVM 标签。 |

## 下一步 {#next-steps}

- [隔离](../../operate/security/isolation.md)：微虚拟机隔离了什么。
