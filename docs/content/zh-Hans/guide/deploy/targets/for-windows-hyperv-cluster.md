# Windows（Virtual Kubelet）

需要完整交互式桌面的 <TechWindows /> <RcWorkspace /> 通过 [`hyperv-vk`](https://github.com/LemonNekoGH/hyperv-vk) Virtual Kubelet provider 运行在 Hyper-V 虚拟机中。`hyperv-vk` 将 Windows Hyper-V 宿主机注册为 <Kubernetes /> <KubernetesNode>节点</KubernetesNode>，`rc` <RcManager>manager</RcManager> 仍运行于 <TechLinux />。Workspace 保持 `spec.os: windows` 并调度至 `virtual-kubelet.io/provider=hyperv`，适用于桌面捕获、GUI 自动化或 Hyper-V GPU 分区（GPU-P）；若需要快速无桌面构建、<RcRepository /> / <RcWorktree /> 挂载或 <RcWorkspaceEnvironment />，请改用 [Windows 11](for-windows-11-cluster.md)（Windows 容器）。

## 与 Windows 容器的区别 {#how-it-differs-from-windows-containers}

- **虚拟机与磁盘：** 每个 <KubernetesPod /> 为一台第 2 代 Windows 虚拟机，系统盘基于只读黄金模板创建的每 Pod 独立差异 VHDX。
- **交互式会话 1：** `rc-kube.exe run --container=rc-kube` 运行在客户机交互式桌面会话 1 中（由 `AutoAdminLogon` 及带 `-LogonType Interactive -AtLogOn` 的计划任务拉起），支持 DWM/DXGI 桌面捕获、GUI 自动化与可选 Hyper-V GPU-P。
- **无集群存储卷：** Virtual Kubelet VM <KubernetesNode>节点</KubernetesNode>不挂载集群卷，因此 `rc` 不为 Hyper-V VM <RcWorkspace /> 创建 home <KubernetesPVC />，并在目标为 `virtual-kubelet.io/provider=hyperv` 时从 Pod spec 中移除所有 Kubernetes PVC 与 `emptyDir` 卷。
- **标准 Windows 控制协议：** `rcctl exec`、运行期 `rcctl logs`、常驻 `spec.services` 以及 `rcctl workspace port-forward` 均通过标准 Windows `rc-kube.exe` 命名管道（`\\.\pipe\rc-kube`）工作。

## 前提条件 {#prerequisites}

1. 一台运行 `hyperv-vk` 的 <TechWindows /> Hyper-V 宿主机（黄金模板 VHDX 制作与 WinSW 服务部署见 [`hyperv-vk` 仓库](https://github.com/LemonNekoGH/hyperv-vk)）。
2. 封装好的只读模板 VHDX 内，`C:\rc\bin` 目录已预装版本匹配的 `rc-kube.exe` 与 `rc-vm-exec.exe`。
3. `hyperv-vk` <KubernetesNode>节点</KubernetesNode>注册包含以下属性：
   - 标签 `kubernetes.io/os=windows`；
   - 标签 `virtual-kubelet.io/provider=hyperv`；
   - 污点 `virtual-kubelet.io/provider=hyperv:NoSchedule`。
4. 在 manager 中配置默认 Windows 镜像（<TechHelm /> 中为 `managerConfig.config.runtime.windowsRunnerImage`，或 `--windows-runner-image` / `RC_WINDOWS_RUNNER_IMAGE`），或在每个 <RcWorkspace /> 显式传入 `--image`。

## 创建并使用 Workspace {#create-and-use-a-workspace}

创建时勿传 `--size` 或 `--storage-class`：

```sh
rcctl -n rc-dev workspace create win-desktop \
  --os windows \
  --image hyperv/win11:base \
  --node-selector virtual-kubelet.io/provider=hyperv \
  --toleration virtual-kubelet.io/provider=hyperv:NoSchedule

rcctl -n rc-dev exec win-desktop -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
rcctl -n rc-dev exec --detach win-desktop -- your-gui-app.exe
```

- **固定到单台宿主机：** 追加 `--node-selector kubernetes.io/hostname=<hyperv-node>` 并保留 `--toleration`。
- **凭据与 token：** Hyper-V VM Workspace 默认关闭 <KubernetesServiceAccount /> token 挂载；<RcAgentCredential /> 与 <RcCredential /> 通过 `rc` 进程协议传递，无需 <Kubernetes /> 卷投射。

## 配置 GPU Partitioning {#configure-gpu-partitioning}

宿主机具备可分区 GPU 时，以 `--gpu-partition=auto` 运行的 `hyperv-vk` 会自动挂接 GPU-P。如需为单个 <RcWorkspace /> 覆盖配置，可通过 `spec.podMetadata.annotations` 设置以下 <KubernetesPod /> 注解：

| 注解 | 取值 | 默认值 |
| --- | --- | --- |
| `hyperv.rc.ayaka.io/gpu-partition` | `auto`、`on`、`off` | 节点的 `--gpu-partition` |
| `hyperv.rc.ayaka.io/gpu-instance-path` | 宿主机 GPU 实例路径 | 自动检测 |
| `hyperv.rc.ayaka.io/gpu-low-mmio-gb` | 整数 `1`-`4` | `1` |
| `hyperv.rc.ayaka.io/gpu-high-mmio-gb` | 整数 `1`-`64` | `8` |
| `hyperv.rc.ayaka.io/sync-gpu-drivers` | `true`、`false` | `true` |

> [!WARNING]
> `spec.podMetadata` 默认拒绝 `rc.ayaka.io` 及其子域下的键，`hyperv.rc.ayaka.io` 位于该范围内。依赖这些注解前，请确认当前 `rc` 版本已放行对应键名。

## 限制 {#limits}

| 方面 | 行为 |
| --- | --- |
| 不支持 | <RcWorkspaceEnvironment /> 引用、<RcRepository /> 与 <RcWorktree /> <KubernetesCSI /> <KubernetesPVC /> 挂载、<KubernetesConfigMap /> 卷挂载、<KubernetesSecret /> 卷挂载、`--docker` 以及 `--warm-pool`。`rcctl` 与控制器均在创建 <KubernetesPod /> 前直接拒绝。 |
| 存储参数 | `--size`、`--storage-class` 与 `--volume-mode` 不生效。每个 Pod 的根磁盘由 `hyperv-vk` 管理为节点本地差异 VHDX。 |
| 挂起、替换或删除 | 销毁虚拟机及其差异 VHDX。未同步至外部的本地磁盘改动会丢失。 |
| 日志 | 虚拟机运行期间，`rcctl logs` 通过 Pod exec 读取 transcript。挂起后无法启动 transcript 读取 Pod，需先恢复 <RcWorkspace /> 再读取日志。 |

## 下一步 {#next-steps}

- [Windows 11](for-windows-11-cluster.md)：支持 PVC 挂载与 Environment 的 Windows 容器。
- [运行 GUI 应用](../../../use-cases/run-gui-apps.md)：在 Workspace 中操控桌面应用。
- [支持矩阵](../support-matrix.md)：Windows Workspace 支持范围。
