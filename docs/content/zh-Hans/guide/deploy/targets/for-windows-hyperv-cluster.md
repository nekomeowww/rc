# Windows（Virtual Kubelet）

本页帮助你通过 [`hyperv-vk`](https://github.com/LemonNekoGH/hyperv-vk) Virtual Kubelet provider，在 Hyper-V 虚拟机中运行带有完整交互式桌面的 <TechWindows /> <RcWorkspace />。

`hyperv-vk` 把一台 Windows Hyper-V 主机注册为 <Kubernetes /> <KubernetesNode>节点</KubernetesNode>。`rc` manager 仍然运行在 <TechLinux /> 上。Workspace 保留 `spec.os: windows`，并通过 `virtual-kubelet.io/provider=hyperv` 放置规则选中 Hyper-V 节点。需要桌面捕获、GUI 自动化或 GPU Partitioning 时，使用这种方式。如果需要快速启动、<RcRepository /> 和 <RcWorktree /> 挂载，或不需要桌面的 <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment>，请改用 [Windows 11](for-windows-11-cluster.md)（Windows 容器）。

## 与 Windows 容器的区别 {#how-it-differs-from-windows-containers}

- 每个 <KubernetesPod /> 是一台第 2 代 Windows VM。它的磁盘是每个 Pod 独有的差异 VHDX，基于一个只读的黄金模板。
- `rc-kube.exe run --container=rc-kube` 运行在客户机的交互式桌面会话 1 中（通过 `AutoAdminLogon` 和一个使用 `-LogonType Interactive -AtLogOn` 的计划任务）。这让 DWM/DXGI 桌面捕获、GUI 自动化以及可选的 Hyper-V GPU Partitioning（GPU-P）成为可能。
- `rc` 不会为这些 <RcWorkspace /> 创建 home <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC>（PVC），因为 Virtual Kubelet VM <KubernetesNode>节点</KubernetesNode>不挂载集群卷。当 Windows Workspace 以 `virtual-kubelet.io/provider=hyperv` 为目标时，`rc` 也会把 Kubernetes PVC 和 `emptyDir` 卷从 Pod spec 中去掉。
- `rcctl exec`、`rcctl logs`（运行期间）、常驻的 `spec.services` 和 `rcctl workspace port-forward` 都通过标准的 Windows `rc-kube.exe` 命名管道约定（`\\.\pipe\rc-kube`）工作。

## 前提条件 {#prerequisites}

1. 一台运行 `hyperv-vk` 的 <TechWindows /> Hyper-V 主机。模板 VHDX 的制作和 WinSW 服务的设置，见 [`hyperv-vk` 仓库](https://github.com/LemonNekoGH/hyperv-vk)。
2. 在已封装的只读模板 VHDX 中，`C:\rc\bin` 下有版本匹配的 `rc-kube.exe` 和 `rc-vm-exec.exe` 二进制文件。
3. `hyperv-vk` <KubernetesNode>节点</KubernetesNode>注册时带有：
   - 标签 `kubernetes.io/os=windows`；
   - 标签 `virtual-kubelet.io/provider=hyperv`；
   - taint `virtual-kubelet.io/provider=hyperv:NoSchedule`。
4. manager 中配置了默认 Windows 镜像（<TechHelm /> 中为 `managerConfig.config.runtime.windowsRunnerImage`，或使用 `--windows-runner-image` / `RC_WINDOWS_RUNNER_IMAGE`），或者每个 <RcWorkspace /> 都传入 `--image`。

## 创建并使用 Workspace {#create-and-use-a-workspace}

不要传入 `--size` 或 `--storage-class`：

```sh
rcctl -n rc-dev workspace create win-desktop \
  --os windows \
  --image hyperv/win11:base \
  --node-selector virtual-kubelet.io/provider=hyperv \
  --toleration virtual-kubelet.io/provider=hyperv:NoSchedule

rcctl -n rc-dev exec win-desktop -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
rcctl -n rc-dev exec --detach win-desktop -- your-gui-app.exe
```

要把 <RcWorkspace /> 固定到某一个 Hyper-V <KubernetesNode>节点</KubernetesNode>，添加 `--node-selector kubernetes.io/hostname=<hyperv-node>`，并保留 `--toleration`。

Hyper-V VM Workspace 默认不挂载 ServiceAccount token。`AgentCredential` 和 `Credential` 数据仍然通过 `rc` 进程协议传给进程，不需要 <Kubernetes /> 卷投射。

## 配置 GPU Partitioning {#configure-gpu-partitioning}

当主机有可分区的 GPU 时，以 `--gpu-partition=auto` 模式运行的 `hyperv-vk` 会自动挂接 GPU-P。要为单个 <RcWorkspace /> 调整 GPU-P，通过 `spec.podMetadata.annotations` 设置以下 <KubernetesPod /> 注解：

| 注解 | 取值 | 默认值 |
| --- | --- | --- |
| `hyperv.rc.ayaka.io/gpu-partition` | `auto`、`on`、`off` | 节点的 `--gpu-partition` |
| `hyperv.rc.ayaka.io/gpu-instance-path` | 主机 GPU 实例路径 | 自动检测 |
| `hyperv.rc.ayaka.io/gpu-low-mmio-gb` | 整数 `1`-`4` | `1` |
| `hyperv.rc.ayaka.io/gpu-high-mmio-gb` | 整数 `1`-`64` | `8` |
| `hyperv.rc.ayaka.io/sync-gpu-drivers` | `true`、`false` | `true` |

> [!WARNING]
> `spec.podMetadata` 会拒绝 `rc.ayaka.io` 及其子域下的键，而 `hyperv.rc.ayaka.io` 正是其中之一。依赖这些键之前，请确认你的 `rc` 版本接受它们。

## 限制 {#limits}

| 方面 | 行为 |
| --- | --- |
| 不支持 | `WorkspaceEnvironment` 引用、<RcRepository /> 和 <RcWorktree /> <KubernetesCSI /> <KubernetesPVC /> 挂载、<KubernetesConfigMap /> 卷挂载、<KubernetesSecret /> 卷挂载、`--docker` 和 `--warm-pool`。`rcctl` 和 controller 都会在创建 <KubernetesPod /> 之前拒绝它们。 |
| 存储参数 | `--size`、`--storage-class` 和 `--volume-mode` 不适用。每个 Pod 的根磁盘是由 `hyperv-vk` 管理的节点本地差异 VHDX。 |
| 挂起、替换或删除 | 删除 VM 及其差异 VHDX。除非你把本地磁盘的改动同步到别处，否则这些改动会丢失。 |
| 日志 | VM 运行时，`rcctl logs` 通过 Pod exec 读取 transcript。挂起后，`rc` 无法启动读取 transcript 的 Pod，因此请先恢复 <RcWorkspace /> 再读取日志。 |

## 下一步 {#next-steps}

- [Windows 11](for-windows-11-cluster.md)：支持 PVC 挂载和 Environment 的 Windows 容器。
- [运行 GUI 应用](../../../use-cases/run-gui-apps.md)：在 Workspace 中操作桌面应用。
- [支持矩阵](../support-matrix.md)：Windows Workspace 支持哪些功能。
