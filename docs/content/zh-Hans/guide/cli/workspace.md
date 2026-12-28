# `rcctl workspace` {#create-a-persistent-workspace}

Workspace 是一台持久化的开发机。创建一个 <RcWorkspace />，挂载 <RcWorktree />，并在其中运行命令（[参考](../../reference/cli/rcctl.md#rcctl-workspace)）：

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
| `--image`、`--storage-class`、`--size` | 没有 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>的 Workspace 的 <RcRunnerImage>runner 镜像</RcRunnerImage>、<KubernetesStorageClass /> 和 home 卷大小（默认 `20Gi`） |
| `--env`、`--default-env` | 要挂载的 <RcWorkspaceEnvironment />，以及新 shell 激活的 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>。见 [Workspace 环境](../environments/README.md)。 |
| `--cpu`、`--memory` | 运行时容器的资源请求 |
| `--cpu-limit`、`--memory-limit` | 运行时容器的资源限制。未设置的值交给集群默认值。 |
| `--gpu`、`--gpu-vram`、`--gpu-cores` | GPU 数量、每个 GPU 的显存和算力份额。见 [GPU](../deploy/features/gpu.md)。 |
| `--os`、`--runtime-class` | 运行时操作系统（`linux`、`windows` 或 `darwin`）和 <KubernetesRuntimeClass />。见 [设备与运行时](../deploy/targets/devices.md)。 |
| `--idle-timeout`、`--max-run-duration`、`--delete-after-suspended` | 自动挂起和删除。见 [生命周期与自动挂起](#lifetimes-and-auto-suspension)。 |
| `--warm-pool` | 从中领取预启动 <KubernetesPod /> 的 <RcWorkspaceWarmPool />。见 [预热池](../operate/warm-pools.md)。 |
| `--docker` | Workspace 中的一个隔离的 <TechDocker /> 守护进程。见 [Docker（DinD）](../deploy/features/docker.md)。 |
| `--npm-registry` | 所有进程使用的 npm registry。见 [缓存 npm 包](run-and-exec.md#cache-npm-packages)。 |

日常的 Workspace 命令：

```sh
rcctl -n development workspace list
rcctl -n development workspace get dev
rcctl -n development workspace stop dev     # 挂起计算，保留存储
rcctl -n development workspace start dev
rcctl -n development workspace port-forward dev 8080:8080
rcctl -n development workspace delete dev
```

## 选择 runner 镜像 {#choose-a-runner-image}

runner 镜像是 <RcWorkspacePod /> 的容器镜像。请使用与你的控制器同一 rc 版本的 <RcRunnerImage>runner 镜像</RcRunnerImage>。在 <TechLinux /> 上，控制器会把 `rc-kube` 和 `tini` 注入每个 Workspace 和环境 Pod，所以大多数镜像都可以用作 runner 镜像。自定义 Linux 镜像的要求见 [运维](../operate/README.md)。

对于交互式的 `bash` 或 `zsh`，镜像的启动文件或你自己的启动文件应当 source `/run/rc/env/profile.sh`。rc 的 runner 镜像已经这样做了。见 [在 shell 中激活环境](../environments/use.md#activate-environments-in-a-shell)。

## 挂载 Worktree {#mount-worktrees}

`workspace mount worktree` 在一次 <RcWorkspace /> 更新中挂载一个或多个 <RcWorktree />。用 `WORKTREE=PATH` 为每个 Worktree 指定 `/workspace` 下的路径。不指定路径时，Worktree 挂载在与其同名的路径上。`--name` 和 `--path` 只在指定一个 Worktree 时生效：

```sh
rcctl -n development workspace mount worktree rc-docs=rc rc-api=api --workspace dev
```

`workspace mount repo REPOSITORY` 创建一个新的可写 Worktree 并挂载它。加上 `--read-only` 时，它直接挂载 <RcRepository /> 的父 <KubernetesPVC />，不创建 Worktree。`workspace unmount WORKSPACE MOUNT` 移除一个挂载。

在 <TechLinux /> 上，rc 可以把就绪的 Worktree 挂载到运行中的 Workspace，而无需重启其 <KubernetesPod />：

```sh
rcctl -n development workspace create dev-hot --env prepared
rcctl -n development workspace mount worktree rc-docs --workspace dev-hot --path rc
```

添加 Worktree 时，Workspace 保留其 home 目录、缓存和正在运行的进程。卸载 Worktree 之前，请先停止活动的进程，或者传入 `--force` 让 rc 停止它们。<TechWindows /> Workspace 在每次挂载变更时都会替换 <RcWorkspacePod />。

## 生命周期与自动挂起 {#lifetimes-and-auto-suspension}

| 创建方式 | 默认保留策略 | 说明 |
| --- | --- | --- |
| `rcctl run`（不具名） | <RcTemporaryWorkspace>临时</RcTemporaryWorkspace>（`DeleteAfterProcessesExit`） | 所有进程退出 5 分钟后删除。传入 `--retain`（或 `--rm=false`）可保留。 |
| `rcctl run --name <name>` | 保留 | 传入 `--rm` 使其变为临时。 |
| `rcctl workspace create` | 保留 | 通过 `--idle-timeout` 和 `--delete-after-suspended` 开启自动清理。 |

- `run --repo` 创建的 <RcWorktree /> 归新 <RcWorkspace /> 所有，会随 Workspace 一起删除。通过 `--worktree` 选择的已有 Worktree 永远不会被 Workspace 清理删除。
- 长期使用的 Workspace 可以设置 `--idle-timeout=1h --delete-after-suspended=168h`，在空闲时挂起计算，并在宽限期后删除其拥有的存储；还可以设置 `--max-run-duration=8h`，作为每次启动的硬性上限，即使 Workspace 正忙也会生效。
- Workspace 中的常驻服务可以用 `rc-kube process touch` 报告活动，这样空闲挂起会等待它。

## 下一步 {#next-steps}

- [`rcctl workspace` 参考](../../reference/cli/rcctl.md#rcctl-workspace)：所有子命令和参数。
- [`rcctl run` 和 `rcctl exec`](run-and-exec.md)：在 <RcWorkspace /> 中运行命令。
- [把环境挂接到 Workspace](../environments/use.md#attach-environments-to-a-workspace)：Home 与 Prefix 环境。
