# 挂载与激活环境

把<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>挂接到 <RcWorkspace />，在 shell 中激活它们，并保持它们更新。本页还介绍如何把 Workspace 迁移到较新的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本），以及如何查看和删除环境。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="环境处于 Ready" command="kubectl -n <namespace> get workspaceenvironments">

`Ready` 列为 `True`。见[创建与构建环境](../environments/build.md)或[交互式配置](../environments/capture.md)。

</Prerequisite>
<Prerequisite title="你有权创建 Workspace" command="kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io">

命令输出 `yes`。

</Prerequisite>
</Prerequisites>

## 把环境挂接到 Workspace {#attach-environments-to-a-workspace}

一个 <RcWorkspace /> 最多挂载一个 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>和任意数量的 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>。用 `--env` 逐个指定。`--default-env` 指定新 shell 激活的 Prefix 环境：

```sh
rcctl -n development workspace create dev --env ubuntu-dev --env py --env node --default-env py
```

在 Workspace 资源中，这对应 `spec.environments`：每个条目有一个 `name`，以及为某一个 Prefix 环境设置的可选 `default: true`：

```yaml
spec:
  environments:
    - name: ubuntu-dev     # Home: provides the image and the home volume
    - name: py             # Prefix
      default: true
    - name: node           # Prefix
```

环境必须处于 `Ready` 才能被 Workspace 使用。Workspace 得到的内容：

- **来自 Home 环境：** 它的 <RcRunnerImage>runner 镜像</RcRunnerImage>（或捕获的镜像）以及它的 home 卷的<KubernetesCSIVolumeClone>克隆</KubernetesCSIVolumeClone>。没有指定 `--storage-class` 和 `--size` 时，Workspace 继承环境的存储设置。允许指定更大的 `--size`。
- **来自每个 Prefix 环境：** 环境卷的一个独立克隆，以只读方式挂载在 `/opt/rc/envs/<name>`。

对于<RcTemporaryWorkspace>临时运行</RcTemporaryWorkspace>，`rcctl run --environment NAME` 会从某个环境创建 Workspace。`rcctl env default NAME` 为当前 kubeconfig 上下文和命名空间保存一个默认环境，未传入 `--environment` 时 `rcctl run` 会使用它。

要把环境添加到已有的 Workspace，请把它加入 `spec.environments`。这会固定该环境的当前 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本），修改在下一次 <RcWorkspacePod /> 启动时生效。

## 更新环境 {#update-an-environment}

环境通过新 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）发生变化。已有的 <RcWorkspace /> 保留它们固定的 Revision；新 Workspace 获得当前 Revision。

| 你修改了 | 操作 | 结果 |
| --- | --- | --- |
| <RcEnvSpec /> 文件 | `rcctl env build NAME --file FILE --wait` | 基于空白存储构建一个新 Revision。当前 Revision 已有的 EnvSpec 不会再次构建。 |
| 什么都没改，但上次 Build（构建）因暂时性原因失败 | `rcctl env build NAME --retry --wait` | 再次构建上次失败的 EnvSpec。 |
| 手动修改了某些内容 | `rcctl env edit NAME`，然后 `rcctl env commit NAME` | <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）从当前 Revision 开始。<RcEnvironmentCommit>Commit</RcEnvironmentCommit>（提交）生成下一个 Revision。 |
| 只修改了 `spec.pathPrepend` 或 `spec.shellHooks` | `kubectl patch workspaceenvironment NAME ...` | 生成一个卷相同、<RcActivation>Activation</RcActivation>（激活）更新的新 Revision。不会重新运行任何内容。 |
| `spec.envSpec` 指定的 <KubernetesConfigMap /> | 编辑它（例如通过 GitOps） | 其内容变化会触发一次 Build。 |

要把已有的 Workspace 迁移到新 Revision，参见[将 Workspace 迁移到较新的 Revision](#move-a-workspace-to-a-newer-revision)。

## 在 shell 中激活环境 {#activate-environments-in-a-shell}

Activation（激活）是 shell 从环境中得到的内容。rc 在制作 Revision（修订版本）时按以下顺序计算它：

1. `userSpace.tools`（用 `mise` 安装）和 overlay（`pixi`、`proto`、`mise`）添加各自的变量和 `PATH` 条目，例如来自 `pixi shell-hook` 或 `mise env --json`；
2. EnvSpec 的 `runtime` 添加变量、`PATH` 条目和一个 shell 钩子；
3. 环境的 `spec.pathPrepend` 和 `spec.shellHooks` 最后添加。

普通的 setup 步骤不会为 Activation 添加任何内容。它们修改的东西存在于你的 dotfiles 中，而你的 shell 本来就会读取这些文件。

在 <RcWorkspace /> 中，<RcHomeEnvironment>Home 环境</RcHomeEnvironment>始终处于激活状态。新 shell 还会激活默认 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>。不经 shell 启动的进程，例如 `rcctl exec dev -- python3 script.py`，同样会获得 Home 环境和默认环境。

### 使用 `enva` 切换 {#switch-with-enva}

要查看、进入另一个已挂载的 Prefix 环境，或在其中运行命令，使用 `enva`：

```sh
enva list                          # every Prefix environment; * marks active ones (--json for scripts)
enva status                        # active, default, and mounted environments (--json for scripts)
enva shell node                    # start a subshell with node active (exit or Ctrl-D to leave)
enva shell py,node                 # stack multiple environments (later names layer on top)
enva run node -- npm --version     # run a single command in node without changing the current shell
enva env node                      # print POSIX export/unset statements (use with eval "$(enva env node)")
enva env node --shell fish         # fish syntax (also supports --shell pwsh and --json)
```

`enva` 与 `rc-kube` 一起安装在 `PATH` 上，所以它可以在任何 shell 中使用（包括 `bash`、`zsh`、`sh`、`fish` 和 PowerShell），也可以在非交互式的 `rcctl exec` 命令中使用，无需注入 shell 函数。你也可以用 `rc-kube enva` 调用它。

### shell 启动文件 {#shell-startup-files}

shell 启动时，`/run/rc/env/profile.sh`（<TechWindows /> 上是 `C:\run\rc\env\profile.ps1`）会在登录 shell 重置 `PATH` 后恢复它，并运行 Home 环境和已激活环境的 shell 钩子：

| Shell | 如何读取 profile |
| --- | --- |
| `sh` | 通过 <RcKube /> 设置的 `ENV` |
| `bash` | 由镜像的启动文件 source 它。rc <RcRunnerImage>runner 镜像</RcRunnerImage>在 `/etc/profile.d/zz-rc-env.sh` 和 `/etc/bash.bashrc` 中做了这件事。使用其他镜像时，把 `. /run/rc/env/profile.sh` 加入它的启动文件或你的 `~/.bashrc`。 |
| `zsh` | 把 `. /run/rc/env/profile.sh` 加入 `~/.zshrc` |
| PowerShell（Windows） | dot-source `C:\run\rc\env\profile.ps1` |

编辑会话不依赖这些文件：无论你使用哪个 shell，编辑器的 rc-kube 都会为会话中的文件做快照。

### 哪些隔离，哪些不隔离 {#what-is-and-is-not-isolated}

环境不是 <RcWorkspace /> 内部的容器。它们只改变 shell 优先找到的内容，别的都不变：

- Activation（激活）会把目录放在 `PATH` 前面并设置变量。<RcRunnerImage>runner 镜像</RcRunnerImage>中的工具在它们之后仍然可见。例如，rc runner 镜像自带 <TechNodejs /> 和 <TechPython /> 3，所以当没有 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>覆盖它们时（或退出 `enva shell` 之后），`node` 和 `python3` 会回退到镜像中的版本。
- Workspace 的每个 Prefix 环境始终处于挂载状态。只有 Activation 会变化，所以程序仍然可以通过完整路径使用其他环境。
- Workspace 的所有进程共享 home、`/workspace` 和网络。
- Prefix 环境不能修改系统。它的 `system` 部分永远不会到达 Workspace。

## 将 Workspace 迁移到较新的 Revision {#move-a-workspace-to-a-newer-revision}

Workspace 会保留它固定的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）。要迁移到较新的 Revision，请创建新的 <RcWorkspace />。目前还不支持原地升级。请注意以下几点：

- Home 环境会被克隆到 Workspace 的 home 中，所以新 Workspace 从新 Revision 的 home 开始。旧 Workspace 在其 home 中做的任何修改都不会带过来。
- 从 Workspace 中移除某个 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>再加回来，不会获得较新的 Revision。Workspace 会保留它为该环境创建的卷。

`rcctl workspace get` 在 `Pinned environments` 下列出固定的 Revision，例如 `dev@2 (Clone), py@3 (Clone)`。当 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>有较新的 Revision 时，Workspace 的 `Outdated` 条件为 `True`，原因为 `EnvironmentAdvanced`。

## 查看环境 {#inspect-environments}

```sh
rcctl -n development env list
rcctl -n development env get py
rcctl -n development env show py              # the EnvSpec of the current revision
rcctl -n development env show py --revision 2
```

- `env list` 显示每个环境的作用域、当前 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）、就绪状态和最近一次 Build（构建）。由 <RcEnvSpec /> 定义的环境在首次 Build 替换空白 Revision 之前显示为 `False (AwaitingBuild)`。
- `env get` 还会显示镜像、各 Revision 及其 EnvSpec 摘要、卷和镜像、当前 Revision 的 <RcActivation>Activation</RcActivation>（激活）、最近一次 Build 及导致失败的步骤和消息，以及各条件。当有 <RcWorkspace /> 固定在较旧的 Revision 上时，它会说明有多少个。新 Workspace 获得当前 Revision。
- `env show` 打印某个 Revision 保存的 EnvSpec。

同样的数据也在资源上，可供 `kubectl` 和其他客户端使用：

```sh
kubectl -n development get workspaceenvironment py -o yaml     # status.revisions, status.activation, status.build, conditions
kubectl -n development get configmap py-rev-2 -o jsonpath='{.data.envspec\.yaml}'   # the EnvSpec of revision 2
```

### 条件 {#conditions}

WorkspaceEnvironment 的条件会告诉你哪里出了问题：

| 条件 | 含义 |
| --- | --- |
| `Ready` | 当前 Revision（修订版本）可供 Workspace 使用。带有 `spec.envSpec` 的环境在首次 Build（构建）成功之前不是 `Ready`（原因 `AwaitingBuild`，或 Build 失败的原因）。此后，重新构建失败时 `Ready` 仍为 `True`：上一个正常的 Revision 仍可使用。 |
| `Built` | `spec.envSpec` 的最近一次 Build，包括 `Ready` 不会显示的重新构建失败。为 `False` 时，原因是 `Building`、`BuildFailed`、`InvalidEnvSpec`、`EnvSpecNotFound`、`UnsupportedEnvSpecFields`、`UnsupportedRuntime`、`OverlaysNeedPrefix`、`OverlayOutsidePrefix` 或 `EmptyPrefix` 之一。 |
| `RuntimeResolved`、`RevisionReady`、`StorageReady` | `Ready` 的组成部分。`Ready` 复制其中第一个为 `False` 的条件的原因。 |
| `Committed` | 最近一次 `rcctl env commit`。被拒绝的 Commit（提交）报告 `NoDraft`、`ActiveProcesses`、`DraftMissing`、`InvalidPendingCommit`、`UnsupportedEnvSpecFields`、`UnsupportedRuntime`、`OverlaysNeedPrefix` 或 `EnvSpecConflict`。捕获系统部分的 Commit 报告 `CapturingSystem`，或 `CaptureFailed`（再次提交即可重试）。 |
| `DraftReady` | `rcctl env edit` 的 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）卷和编辑器 <KubernetesPod />。 |
| `SystemChangesNeedImage` | <TechLinux /> <RcHomeEnvironment>Home 环境</RcHomeEnvironment>的当前 Revision 在没有镜像的情况下修改了系统，所以 Workspace 会拒绝它。参见[添加系统软件包](build.md#add-system-packages)。 |

## 删除环境 {#delete-an-environment}

```sh
rcctl -n development env delete py
```

`env delete` 删除<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>及其 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）、卷和 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）。在终端中它会先询问确认。没有终端时需要 `--yes`。

## 下一步 {#next-steps}

- [示例](examples/README.md)：挂接到 Workspace 的完整环境。
- [`rcctl workspace`](../cli/workspace.md)：其他 Workspace 参数。
- [`rcctl env`](../../reference/cli/rcctl.md#rcctl-env)：所有环境命令和参数。
