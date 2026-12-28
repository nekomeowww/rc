# `rcctl ps` {#rcctl-ps}

`rcctl run` 或 `rcctl exec` 启动的每个命令都是一个受托管的进程。这些命令用于列出、查看、连接和停止这些进程，以及在本地与运行中的 <RcWorkspace /> 之间复制文件。

## 进程命令 {#manage-processes}

`run` 或 `exec` 启动的每个命令都会创建一个 <RcWorkspaceExec />，它在命令结束 10 分钟后过期。<RcWorkspace /> 的 `rc-kube` supervisor 会把进程历史保留得更久：默认 90 天、15,000 条，由 `spec.executionRetention` 设置。

```sh
rcctl -n development ps                    # 本命名空间中运行的进程
rcctl -n development ps -a                 # 包括已结束的进程
rcctl -n development ps --workspace dev    # 单个 Workspace

# 把 PROCESS_ID 替换为 rcctl ps 输出的 ID：
rcctl -n development inspect PROCESS_ID
rcctl -n development logs PROCESS_ID
rcctl -n development attach PROCESS_ID
rcctl -n development stop PROCESS_ID
rcctl -n development rm PROCESS_ID         # 删除已结束的执行及其输出记录
```

## 复制文件 {#copy-files}

`rcctl cp` 在本地与运行中的 <RcWorkspace /> 之间复制文件和目录。Workspace 一侧写成 `WORKSPACE:PATH`。相对路径从 Workspace 目录开始。复制通过 `rc-kube` 以流的形式进行，所以不限制大小，也支持二进制内容（[参考](../../reference/cli/rcctl.md#rcctl-cp)）。

```sh
rcctl -n development cp ./local.txt dev:/workspace/rc/local.txt
rcctl -n development cp dev:/workspace/rc/artifacts ./artifacts
```

## 下一步 {#next-steps}

- [`rcctl ps`](../../reference/cli/rcctl.md#rcctl-ps)、[`rcctl logs`](../../reference/cli/rcctl.md#rcctl-logs)、[`rcctl attach`](../../reference/cli/rcctl.md#rcctl-attach)、[`rcctl stop`](../../reference/cli/rcctl.md#rcctl-stop)、[`rcctl inspect`](../../reference/cli/rcctl.md#rcctl-inspect)、[`rcctl rm`](../../reference/cli/rcctl.md#rcctl-rm) 和 [`rcctl cp`](../../reference/cli/rcctl.md#rcctl-cp) 参考：所有参数。
- [核心概念：进程](../get-started/concepts.md#processes)：`rc-kube` 如何托管进程。
