# Worktree 热挂载（rc-node）

Linux <RcWorkspace /> 可以在进程继续运行时挂载 <RcWorktree />。`rc-node` 是随 rc-kube 镜像发布的节点插件，它把每个热挂载接入正在运行的 <RcWorkspacePod />，不会重启 Pod。设计见 [ADR 0018](../../../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md)。

当 `rcNode.enabled` 为 `true`（默认）时，<TechHelm /> chart 会在 release 命名空间中安装以下对象：

| 对象 | 作用 |
| --- | --- |
| DaemonSet `<release>-rc-node` | 在每个 Linux 节点上运行 `rc-node` 与 `node-driver-registrar` sidecar |
| CSIDriver `hotmounts.workspaces.rc.ayaka.io` | 让 Workspace Pod 以内联（`Ephemeral`）CSI 卷使用热挂载总线 |
| ServiceAccount、ClusterRole、ClusterRoleBinding | 允许 `rc-node` 读取 Pod、PVC 与 PV，patch `pods/status`，并写入 Event |

`config/rc-node/` 中的 Kustomize 清单安装相同的对象。

## 前提条件 {#requirements}

- **允许特权的系统命名空间。** `rc-node` 以特权模式运行，使用 `hostPID`，并以 `Bidirectional` 传播挂载 kubelet 目录。release 命名空间必须允许 `privileged` Pod Security 级别。Workspace 命名空间不需要：Workspace Pod 与 carrier Pod 均满足 `restricted`。
- **节点内核 5.12 或更高。** `rc-node` 使用 `openat2`、`open_tree`、`move_mount` 与 `mount_setattr`。使用 `hostUsers: false` 的 Workspace（Sysbox，或启用用户命名空间的 `runc`）还要求 Worktree 文件系统支持 idmapped mount。
- **必须允许内联 CSI 卷。** 若准入策略拒绝内联 CSI 卷或只允许部分驱动，需要放行 `hotmounts.workspaces.rc.ayaka.io`。
- **Kata 需要 virtiofsd `--announce-submounts`。** 否则 Kata guest 看不到 `rc-node` 在共享目录下新增的挂载。
- **kubelet 目录与 CRI socket。** 默认值为 `/var/lib/kubelet` 与 `unix:///run/containerd/containerd.sock`。对改动了这些路径的发行版，请设置 `rcNode.kubeletDir` 与 `rcNode.criEndpoint`。

## 关闭热挂载 {#turn-off}

设置 `rcNode.enabled: false` 即可在不安装 DaemonSet、CSIDriver 及其 RBAC 的情况下安装 rc。镜像、容忍、优先级与资源配置见 [`rcNode` 参数](../../../reference/helm-values.md#values-rcnode)。
