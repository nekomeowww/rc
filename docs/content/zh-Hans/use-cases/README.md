# 使用场景

本页为 rc 上的常见工作负载指引对应的指南。

每篇指南都假定集群已经在运行 rc。如果你还没有这样的集群，请先阅读[安装](../guide/deploy/installation.md)和[快速开始](../guide/get-started/quick-start.md)。

## 选择指南 {#pick-a-guide}

| 你想要 | 阅读 |
| --- | --- |
| 在 <TechLinux /> 上运行桌面应用、无头浏览器，或通过 AUV 使用 Computer Use | [运行 GUI 应用](run-gui-apps.md) |
| 在原生 <TechWindows /> 上运行 Electron 或其他 GUI 应用 | [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md) |
| 基于 `e2b` 或 `opensandbox` SDK 构建 Agent 平台 | [协议与 SDK](../guide/connect/README.md)（[E2B](../guide/connect/e2b.md)、[OpenSandbox](../guide/connect/opensandbox.md)） |
| 在多个 <RcWorkspace /> 之间共享可复现的工具链 | [Workspace 环境](../guide/environments/README.md) |
| 在终端中使用 <TechGit /> 镜像、<RcWorktree /> 和受托管的进程 | [命令行界面](../guide/cli/README.md) |
| 在 <TechMacOS /> 或 Windows <KubernetesNode>节点</KubernetesNode>上运行 Workspace | [macOS（Virtual Kubelet）](../guide/deploy/targets/for-macos-cluster.md)、[Windows 11](../guide/deploy/targets/for-windows-11-cluster.md)、[Windows Hyper-V 虚拟机](../guide/deploy/targets/for-windows-hyperv-cluster.md) |

## 下一步 {#next-steps}

- [概念](../guide/get-started/concepts.md)：这些指南用到的资源。
- [支持矩阵](../guide/deploy/support-matrix.md)：各平台支持哪些功能。
