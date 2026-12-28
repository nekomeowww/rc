# `rcctl ps` {#rcctl-ps}

查看、重连和停止由 `rcctl run` 或 `rcctl exec` 启动的托管进程，并在本地与运行中的 <RcWorkspace /> 之间收发文件。

## 进程命令 {#manage-processes}

每次通过 `run` 或 `exec` 启动命令都会生成一个 <RcWorkspaceExec />，在命令结束 10 分钟后过期；而 Workspace 内的 <RcKube>rc-kube</RcKube> supervisor 会将进程历史和输出记录保留更长时间——默认 90 天、最多 15,000 条（由 `spec.executionRetention` 控制）。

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

使用 `rcctl cp` 在本地与运行中的 <RcWorkspace /> 之间传输文件或目录（[参考](../../reference/cli/rcctl.md#rcctl-cp)）：

```sh
rcctl -n development cp ./local.txt dev:/workspace/rc/local.txt
rcctl -n development cp dev:/workspace/rc/artifacts ./artifacts
```

- 远端路径写成 `WORKSPACE:PATH`；相对路径基于 Workspace 目录解析。
- 传输通过 `rc-kube` 流式完成，不受文件大小限制，也完整支持二进制文件。

## 下一步 {#next-steps}

- [`rcctl ps`](../../reference/cli/rcctl.md#rcctl-ps)、[`rcctl logs`](../../reference/cli/rcctl.md#rcctl-logs)、[`rcctl attach`](../../reference/cli/rcctl.md#rcctl-attach)、[`rcctl stop`](../../reference/cli/rcctl.md#rcctl-stop)、[`rcctl inspect`](../../reference/cli/rcctl.md#rcctl-inspect)、[`rcctl rm`](../../reference/cli/rcctl.md#rcctl-rm) 和 [`rcctl cp`](../../reference/cli/rcctl.md#rcctl-cp) 参考：所有参数。
- [核心概念：进程](../get-started/concepts.md#processes)：了解 `rc-kube` 如何托管进程。
