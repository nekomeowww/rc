# `rcctl workspace` {#create-a-persistent-workspace}

拉起一台自带独立 home 卷的持久化 <RcWorkspace />，按需挂载 <RcWorktree />，并在终端中管理它的启停与自动休眠。

```sh
rcctl -n development workspace create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc \
  --agent-credential codex

rcctl -n development workspace mount worktree rc-docs --workspace dev --path rc
rcctl -n development workspace default dev

rcctl -n development exec -it --agent-credential codex --cwd /workspace/rc dev -- codex
```

常用的 `workspace create` 参数：

| 参数 | 含义 |
| --- | --- |
| `--image`、`--storage-class`、`--size` | 未使用 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>时的 <RcRunnerImage>runner 镜像</RcRunnerImage>、<KubernetesStorageClass /> 与 home 卷大小（默认 `20Gi`） |
| `--env`、`--default-env` | 要挂载的 <RcWorkspaceEnvironment />，以及新 shell 默认激活的 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>（[Workspace 环境](../environments/README.md)） |
| `--cpu`、`--memory` | 运行时容器的资源请求 |
| `--cpu-limit`、`--memory-limit` | 运行时容器的资源限制；未设置时沿用集群默认值 |
| `--gpu`、`--gpu-vram`、`--gpu-cores` | GPU 数量、单卡显存与算力份额（[GPU](../deploy/features/gpu.md)） |
| `--os`、`--runtime-class` | 运行时操作系统（`linux`、`windows` 或 `darwin`）与 <KubernetesRuntimeClass />（[设备与运行时](../deploy/targets/devices.md)） |
| `--idle-timeout`、`--max-run-duration`、`--delete-after-suspended` | 自动挂起与清理策略（[生命周期与自动挂起](#lifetimes-and-auto-suspension)） |
| `--warm-pool` | 用于领取预启动 <KubernetesPod /> 的 <RcWorkspaceWarmPool />（[预热池](../operate/warm-pools.md)） |
| `--docker` | 在 Workspace 内启用隔离的 <TechDocker /> 守护进程（[Docker（DinD）](../deploy/features/docker.md)） |
| `--npm-registry` | 为所有进程配置的 npm registry（[缓存 npm 包](run-and-exec.md#cache-npm-packages)） |

日常启停与管理命令：

```sh
rcctl -n development workspace list
rcctl -n development workspace get dev
rcctl -n development workspace stop dev     # 挂起计算，保留存储
rcctl -n development workspace start dev
rcctl -n development workspace port-forward dev 8080:8080
rcctl -n development workspace delete dev
```

## 选择 runner 镜像 {#choose-a-runner-image}

容器文件系统由 <RcRunnerImage>runner 镜像</RcRunnerImage>提供给 <RcWorkspacePod />，建议与<RcManager>控制器</RcManager>保持相同的 `rc` 版本：

- 在 <TechLinux /> 上，控制器会自动把 <RcKube>rc-kube</RcKube> 和 `tini` 注入每个 Workspace 与环境 Pod，大多数常规 Linux 镜像都可以直接使用（具体要求见[运维](../operate/README.md)）。
- 交互式 `bash` 或 `zsh` 需要在镜像或个人启动脚本中 source `/run/rc/env/profile.sh`；官方 runner 镜像已内置该配置（见[在 shell 中激活环境](../environments/use.md#activate-environments-in-a-shell)）。

## 挂载 Worktree {#mount-worktrees}

`workspace mount worktree` 可以在一次 <RcWorkspace /> 更新中挂载多个 <RcWorktree />：使用 `WORKTREE=PATH` 指定 `/workspace` 下的挂载路径，省略路径时默认沿用 Worktree 同名目录（`--name` 和 `--path` 仅在挂载单个 Worktree 时生效）：

```sh
rcctl -n development workspace mount worktree rc-docs=rc rc-api=api --workspace dev
```

- 使用 `workspace mount repo REPOSITORY` 可一步创建新的可写 Worktree 并挂载；加上 `--read-only` 则直接以只读方式挂载 <RcRepository /> 的父 <KubernetesPVC />，不额外创建 Worktree。
- 使用 `workspace unmount WORKSPACE MOUNT` 移除已有挂载。

在 <TechLinux /> 上，就绪的 Worktree 可以直接热挂载到运行中的 Workspace，无需重启 <KubernetesPod />，home 目录、缓存和正在运行的进程都会完整保留：

```sh
rcctl -n development workspace create dev-hot --env prepared
rcctl -n development workspace mount worktree rc-docs --workspace dev-hot --path rc
```

卸载 Worktree 前需先停止占用该目录的活动进程，或传入 `--force` 由 `rc` 自动停止。在 <TechWindows /> 上，每次挂载变更都会重建 <RcWorkspacePod />。

## 生命周期与自动挂起 {#lifetimes-and-auto-suspension}

| 创建方式 | 默认保留策略 | 说明 |
| --- | --- | --- |
| `rcctl run`（不具名） | <RcTemporaryWorkspace>临时</RcTemporaryWorkspace>（`DeleteAfterProcessesExit`） | 所有进程退出 5 分钟后删除。传入 `--retain`（或 `--rm=false`）可保留。 |
| `rcctl run --name <name>` | 保留 | 传入 `--rm` 改为临时。 |
| `rcctl workspace create` | 保留 | 通过 `--idle-timeout` 和 `--delete-after-suspended` 启用自动清理。 |

- **Worktree 所有权**：`run --repo` 创建的 <RcWorktree /> 归属于新 <RcWorkspace />，随 Workspace 清理而删除；通过 `--worktree` 挂载的已有 Worktree 生命周期独立，不会被连带删除。
- **空闲挂起与运行时长上限**：长期使用的 Workspace 可组合设置 `--idle-timeout=1h --delete-after-suspended=168h`，空闲时自动挂起计算并在宽限期后清理自有存储；搭配 `--max-run-duration=8h` 可为每次启动设置硬性时长上限，即使处于忙碌状态也会到期挂起。
- **活跃状态上报**：Workspace 内的常驻服务可定期执行 `rc-kube process touch` 上报活跃度，避免被空闲策略提前挂起。

## 下一步 {#next-steps}

- [`rcctl workspace` 参考](../../reference/cli/rcctl.md#rcctl-workspace)：所有子命令和参数。
- [`rcctl run` 和 `rcctl exec`](run-and-exec.md)：在 <RcWorkspace /> 中运行一次性或交互式命令。
- [把环境挂接到 Workspace](../environments/use.md#attach-environments-to-a-workspace)：组合使用 Home 与 Prefix 环境。
