# `rcctl run` 和 `rcctl exec` {#run-a-temporary-command}

`rcctl run` 总是创建一个新的 <RcWorkspace />。不传 `--name` 时，这个 Workspace 是临时的，会在其进程退出后删除（[参考](../../reference/cli/rcctl.md#rcctl-run)）：

```sh
rcctl -n development run -it --rm \
  --repo rc \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex \
  --cwd /workspace/rc -- codex
```

`--repo` 为这个 Workspace 创建 <RcRepository /> 的一个新的可写 <RcWorktree />。`--worktree` 则挂载一个已有的 Worktree。

`rcctl exec` 在已有的 Workspace 中运行命令（[参考](../../reference/cli/rcctl.md#rcctl-exec)）。把 `rcctl` 参数放在 Workspace 名称之前。Workspace 名称之后的所有内容都是命令。

| 参数 | 效果 |
| --- | --- |
| （无） | 等待命令结束并返回其退出码 |
| `-it` | 交互式终端 |
| `-d` | 以分离模式启动 |
| `-i` | 通过管道传入标准输入，例如 `tar c dir \| rcctl exec -i dev -- tar x` |
| `--cwd` | 工作目录 |
| `--env`、`--env-file` | 为命令设置变量 |

`run` 和 `exec` 默认都会等待命令完成，并返回命令的退出码。前台输出以流的形式无损传输。如果一个命令在 `rcctl` 连接之前写出超过 64 MiB 的内容，`rcctl` 会立即失败；传输文件请使用 `rcctl cp`。

## 缓存 npm 包 {#cache-npm-packages}

在 `workspace create`、`run` 或 `exec` 上，把 `--npm-registry` 指向集群内的 npm registry 或缓存代理，例如 Verdaccio：

```sh
rcctl -n development workspace create rc-dev \
  --npm-registry http://verdaccio.rc-system.svc.cluster.local:4873
```

这会设置 `NPM_CONFIG_REGISTRY`（带结尾斜杠）和 `COREPACK_NPM_REGISTRY`（不带结尾斜杠）。在 `exec` 上，这个覆盖只对该命令生效。它与通过 `--env` 或 `--env-file` 设置这两个变量冲突，并且不会配置 registry 认证。

## 下一步 {#next-steps}

- [`rcctl run` 参考](../../reference/cli/rcctl.md#rcctl-run) 和 [`rcctl exec` 参考](../../reference/cli/rcctl.md#rcctl-exec)：所有参数。
- [`rcctl ps`](ps.md#manage-processes)：管理这些命令启动的进程。
- [生命周期与自动挂起](workspace.md#lifetimes-and-auto-suspension)：<RcTemporaryWorkspace /> 何时删除。
