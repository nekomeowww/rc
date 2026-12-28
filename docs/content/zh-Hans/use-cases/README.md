# 使用场景

无论是为 Computer Use Agent 跑起桌面应用、基于 E2B 或 OpenSandbox 搭建编码沙箱平台，还是在团队内共享统一的工具链，都可以从下面找到对应的实战指南。

这些指南假定集群已经安装并运行了 `rc`。如果还没有准备好环境，可以先完成[安装](../guide/deploy/installation.md)与[快速开始](../guide/get-started/quick-start.md)。

## 选择指南 {#pick-a-guide}

| 你想实现什么 | 推荐阅读 |
| --- | --- |
| 在 <TechLinux /> 上运行桌面应用、无头浏览器，或配合 AUV 使用 Computer Use | [运行 GUI 应用](run-gui-apps.md) |
| 在原生 <TechWindows /> 上运行 Electron 或其他桌面应用 | [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md) |
| 基于 `e2b` 或 `opensandbox` SDK 构建 Agent 沙箱平台 | [协议与 SDK](../guide/connect/README.md)（[SSH](../guide/connect/ssh.md)、[E2B](../guide/connect/e2b.md)、[OpenSandbox](../guide/connect/opensandbox.md)） |
| 在多台 <RcWorkspace /> 之间共享可复现的工具链 | [Workspace 环境](../guide/environments/README.md) |
| 在终端里使用 <TechGit /> 镜像、<RcWorktree /> 和受托管的后台进程 | [命令行界面](../guide/cli/README.md) |
| 在 <TechMacOS /> 或 Windows <KubernetesNode>节点</KubernetesNode>上运行 Workspace | [macOS（Virtual Kubelet）](../guide/deploy/targets/for-macos-cluster.md)、[Windows 11](../guide/deploy/targets/for-windows-11-cluster.md)、[Windows Hyper-V 虚拟机](../guide/deploy/targets/for-windows-hyperv-cluster.md) |

## 下一步 {#next-steps}

- [概念](../guide/get-started/concepts.md)：了解这些场景背后的核心资源模型。
- [支持矩阵](../guide/deploy/support-matrix.md)：查看各平台与运行时的功能覆盖及成熟度。
