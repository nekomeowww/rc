# `rcctl run` 和 `rcctl exec` {#run-a-temporary-command}

需要临时拉起一台全新 <RcWorkspace /> 跑命令时使用 `rcctl run`，在已有 Workspace 中执行命令时使用 `rcctl exec`。

不指定 `--name` 时，`rcctl run` 会创建一台<RcTemporaryWorkspace>临时 Workspace</RcTemporaryWorkspace>，在进程全部退出后自动清理：

```sh
rcctl -n development run -it --rm \
  --repo rc \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex \
  --cwd /workspace/rc -- codex
```

传入 `--repo` 会从 <RcRepository /> 分出一份新的可写 <RcWorktree /> 供本次运行使用；传入 `--worktree` 则直接挂载已有的 Worktree。

在已有 Workspace 中执行命令请使用 `rcctl exec`。所有 `rcctl` 参数需放在 Workspace 名称之前，名称之后的内容将作为要执行的命令：

| 参数 | 效果 |
| --- | --- |
| （无） | 等待命令结束并返回其退出码 |
| `-it` | 交互式终端 |
| `-d` | 后台分离启动 |
| `-i` | 通过管道传入标准输入，例如 `tar c dir \| rcctl exec -i dev -- tar x` |
| `--cwd` | 工作目录 |
| `--env`、`--env-file` | 为命令设置环境变量 |

- `run` 和 `exec` 默认都会等待命令完成并原样返回退出码，同时无损流式传输前台输出。
- 若命令在 `rcctl` 连接前就产生了超过 64 MiB 的输出，`rcctl` 会立即报错；大文件传输请使用 `rcctl cp`。

## 缓存 npm 包 {#cache-npm-packages}

在 `workspace create`、`run` 或 `exec` 上传入 `--npm-registry`，将包下载指向集群内的 npm registry 或缓存代理（如 Verdaccio）：

```sh
rcctl -n development workspace create rc-dev \
  --npm-registry http://verdaccio.rc-system.svc.cluster.local:4873
```

- 会同时注入 `NPM_CONFIG_REGISTRY`（带末尾斜杠）和 `COREPACK_NPM_REGISTRY`（不带末尾斜杠）。
- 在 `exec` 上指定时，仅对当前命令生效。
- 不能与通过 `--env` 或 `--env-file` 手动设置的这两个变量混用，也不会配置 registry 认证信息。

## 下一步 {#next-steps}

- [`rcctl run` 参考](../../reference/cli/rcctl.md#rcctl-run) 和 [`rcctl exec` 参考](../../reference/cli/rcctl.md#rcctl-exec)：所有参数。
- [`rcctl ps`](ps.md#manage-processes)：查看、连接和停止由这两个命令启动的进程。
- [生命周期与自动挂起](workspace.md#lifetimes-and-auto-suspension)：了解 <RcTemporaryWorkspace /> 的清理时机。
