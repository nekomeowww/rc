# 挂载与激活环境

环境构建就绪后，你可以在任意 <RcWorkspace /> 上自由组合它们：一份个人 <RcHomeEnvironment /> 搭配多个共享 <RcPrefixEnvironment />，再用 <RcEnva /> 按 shell 随时切换工具链，全程无需重启开发机。

下面介绍如何挂载环境、通过新 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 持续更新、在 shell 中控制 <RcActivation />，以及迁移、排查和清理环境。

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

每台 <RcWorkspace /> 最多挂载一个 <RcHomeEnvironment /> 和任意数量的 <RcPrefixEnvironment />。创建时通过 `--env` 逐个指定，并用 `--default-env` 选定新 shell 默认激活的 Prefix 环境：

```sh
rcctl -n development workspace create dev --env ubuntu-dev --env py --env node --default-env py
```

在 Workspace 资源清单中，对应配置写在 `spec.environments` 下：

```yaml
spec:
  environments:
    - name: ubuntu-dev     # Home: provides the image and the home volume
    - name: py             # Prefix
      default: true
    - name: node           # Prefix
```

所有挂载的 <RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment> 都必须处于 `Ready` 状态。挂载后 Workspace 会获得：

- **来自 Home 环境：** 它的 <RcRunnerImage>runner 镜像</RcRunnerImage>（或捕获的镜像）以及 home 卷的 <KubernetesCSIVolumeClone>克隆</KubernetesCSIVolumeClone>。若未指定 `--storage-class` 和 `--size`，Workspace 会继承环境的存储配置（允许指定更大的 `--size`）。
- **来自每个 Prefix 环境：** 对应环境卷的独立克隆，以只读方式挂载到 `/opt/rc/envs/<name>`。

另外两种常见用法：

- **临时运行：** 使用 `rcctl run --environment NAME` 基于指定环境拉起<RcTemporaryWorkspace>临时 Workspace</RcTemporaryWorkspace>；也可以执行 `rcctl env default NAME` 为当前 kubeconfig 上下文和命名空间保存默认环境，省去每次传 `--environment`。
- **向已有 Workspace 追加环境：** 将环境加入 `spec.environments`，它会自动固定该环境的当前 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>，并在下一次 <RcWorkspacePod /> 启动时生效。

## 更新环境 {#update-an-environment}

环境的每次变更都会生成新的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>。已有 <RcWorkspace /> 继续使用各自固定的 Revision，新创建的 Workspace 则自动使用最新版本：

| 你修改了 | 操作 | 结果 |
| --- | --- | --- |
| <RcEnvSpec /> 文件 | `rcctl env build NAME --file FILE --wait` | 基于空白存储构建一个新 Revision。若当前 Revision 已构建过相同 EnvSpec，则不会重复构建。 |
| 什么都没改，但上次 Build 因暂时性故障失败 | `rcctl env build NAME --retry --wait` | 重新构建上次失败的 EnvSpec。 |
| 在环境中手动做了调整 | `rcctl env edit NAME`，然后 `rcctl env commit NAME` | <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 从当前 Revision 起步，通过 <RcEnvironmentCommit>Commit</RcEnvironmentCommit> 生成下一个 Revision。 |
| 只修改了 `spec.pathPrepend` 或 `spec.shellHooks` | `kubectl patch workspaceenvironment NAME ...` | 复用原有卷并生成带有新 <RcActivation /> 的 Revision，不重新执行安装步骤。 |
| `spec.envSpec` 指向的 <KubernetesConfigMap /> | 直接编辑它（例如通过 GitOps） | 内容变化会自动触发一次 Build。 |

如需把已有 Workspace 升级到新 Revision，参见[将 Workspace 迁移到较新的 Revision](#move-a-workspace-to-a-newer-revision)。

## 在 shell 中激活环境 {#activate-environments-in-a-shell}

Activation 决定了 shell 从环境中获得的 `PATH` 条目、环境变量和 shell 钩子。`rc` 在生成每个 Revision 时按以下顺序逐层叠加：

1. `userSpace.tools`（`mise`）和各类 overlay（`pixi`、`proto`、`mise`）贡献各自的变量与 `PATH` 条目（例如来自 `pixi shell-hook` 或 `mise env --json`）；
2. EnvSpec 的 `runtime` 区块追加环境变量、`PATH` 条目和 shell 钩子；
3. 环境资源上的 `spec.pathPrepend` 和 `spec.shellHooks` 最后叠加。

普通的 `userSpace.setup` 步骤不会写入 Activation——它们产生的配置保存在你的 dotfiles 里，由 shell 自行读取。

在 <RcWorkspace /> 中，<RcHomeEnvironment /> 始终处于激活状态，新 shell 还会自动激活默认 <RcPrefixEnvironment />。不经 shell 启动的进程（例如 `rcctl exec dev -- python3 script.py`）同样会继承 Home 环境和默认 Prefix 环境。

### 使用 `enva` 切换 {#switch-with-enva}

使用 <RcEnva /> 查看已挂载的 Prefix 环境、启动切好工具链的子 shell，或仅在指定环境中跑一条命令：

```sh
enva list                          # every Prefix environment; * marks active ones (--json for scripts)
enva status                        # active, default, and mounted environments (--json for scripts)
enva shell node                    # start a subshell with node active (exit or Ctrl-D to leave)
enva shell py,node                 # stack multiple environments (later names layer on top)
enva run node -- npm --version     # run a single command in node without changing the current shell
enva env node                      # print POSIX export/unset statements (use with eval "$(enva env node)")
enva env node --shell fish         # fish syntax (also supports --shell pwsh and --json)
```

`enva` 与 <RcKube /> 一起放在 `PATH` 上，无需注入 shell 函数，即可在 `bash`、`zsh`、`sh`、`fish`、PowerShell 以及非交互式的 `rcctl exec` 中直接使用；也可以通过 `rc-kube enva` 调用。

### shell 启动文件 {#shell-startup-files}

shell 启动时，`/run/rc/env/profile.sh`（<TechWindows /> 上为 `C:\run\rc\env\profile.ps1`）会在登录 shell 重置 `PATH` 后将其恢复，并加载 Home 环境和已激活 Prefix 环境的 shell 钩子：

| Shell | 如何读取 profile |
| --- | --- |
| `sh` | 通过 <RcKube /> 设置的 `ENV` |
| `bash` | 由镜像启动文件 source 它。rc 官方 <RcRunnerImage>runner 镜像</RcRunnerImage>已在 `/etc/profile.d/zz-rc-env.sh` 和 `/etc/bash.bashrc` 中配置好；若使用自定义镜像，请将 `. /run/rc/env/profile.sh` 加入镜像启动文件或 `~/.bashrc`。 |
| `zsh` | 将 `. /run/rc/env/profile.sh` 加入 `~/.zshrc` |
| PowerShell（Windows） | dot-source `C:\run\rc\env\profile.ps1` |

编辑会话不依赖这些启动文件：无论你在 Draft 中使用哪种 shell，编辑器的 `rc-kube` 都会照常做文件快照。

### 哪些隔离，哪些不隔离 {#what-is-and-is-not-isolated}

环境并不是 <RcWorkspace /> 内部的子容器——它只改变 shell 优先解析到的路径和变量：

- **runner 镜像里的工具仍留在后面。** Activation 只是把目录前置到 `PATH` 并设置变量。由于官方 <RcRunnerImage>runner 镜像</RcRunnerImage>自带 <TechNodejs /> 和 <TechPython /> 3，退出 `enva shell` 或没有对应的 <RcPrefixEnvironment /> 覆盖时，`node` 和 `python3` 会回退到镜像自带版本。
- **所有 Prefix 环境始终保持挂载。** 切换环境只影响 Activation，程序依然可以通过完整路径调用其他已挂载 Prefix 中的工具。
- **进程共享工作区状态。** 同一台 Workspace 里的所有进程共享 home、`/workspace` 和网络。
- **Prefix 环境不能修改系统层。** Prefix 环境的 `system` 区块永远不会应用到 Workspace。

## 将 Workspace 迁移到较新的 Revision {#move-a-workspace-to-a-newer-revision}

Workspace 会一直停留在最初固定的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 上，目前尚不支持原地升级。要切换到新 Revision，请新建一台 <RcWorkspace />，并留意两点：

- Home 环境会克隆为新 Workspace 的 home，因此新 Workspace 从新 Revision 的 home 起步，旧 Workspace 中对 home 所做的手工改动不会带过来。
- 从已有 Workspace 移除某个 <RcPrefixEnvironment /> 再重新挂载，依然会沿用该 Workspace 之前创建的卷，不会拉取新 Revision。

执行 `rcctl workspace get` 可在 `Pinned environments` 下查看固定版本（例如 `dev@2 (Clone), py@3 (Clone)`）。当 <RcHomeEnvironment /> 推进到新 Revision 时，Workspace 的 `Outdated` 条件会变为 `True`，原因为 `EnvironmentAdvanced`。

## 查看环境 {#inspect-environments}

通过 `rcctl` 查看环境状态与定义：

```sh
rcctl -n development env list
rcctl -n development env get py
rcctl -n development env show py              # the EnvSpec of the current revision
rcctl -n development env show py --revision 2
```

- `env list` 展示每个环境的作用域、当前 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>、就绪状态与最近一次 Build（带有 <RcEnvSpec /> 的环境在首次 Build 替换空白 Revision 前显示 `False (AwaitingBuild)`）。
- `env get` 展示更完整的信息：镜像、所有 Revision（含 EnvSpec 摘要、卷与镜像）、当前 <RcActivation />、最近一次 Build 的失败步骤与错误信息、各项条件，以及仍固定在旧 Revision 上的 <RcWorkspace /> 数量。
- `env show` 打印指定 Revision 保存的 EnvSpec。

同样的数据也可以直接用 <KubernetesKubectl /> 查看：

```sh
kubectl -n development get workspaceenvironment py -o yaml     # status.revisions, status.activation, status.build, conditions
kubectl -n development get configmap py-rev-2 -o jsonpath='{.data.envspec\.yaml}'   # the EnvSpec of revision 2
```

### 条件 {#conditions}

排查异常时，重点关注 <RcWorkspaceEnvironment /> 的以下条件：

| 条件 | 含义 |
| --- | --- |
| `Ready` | 当前 Revision 是否可供 Workspace 使用。配置了 `spec.envSpec` 的环境在首次 Build 成功前不是 `Ready`（原因 `AwaitingBuild` 或 Build 失败原因）；此后若重建失败，`Ready` 保持 `True`，上一个可用 Revision 继续生效。 |
| `Built` | `spec.envSpec` 的最近一次 Build 状态，包括 `Ready` 不会体现的重建失败。为 `False` 时，原因为 `Building`、`BuildFailed`、`InvalidEnvSpec`、`EnvSpecNotFound`、`UnsupportedEnvSpecFields`、`UnsupportedRuntime`、`OverlaysNeedPrefix`、`OverlayOutsidePrefix` 或 `EmptyPrefix` 之一。 |
| `RuntimeResolved`、`RevisionReady`、`StorageReady` | `Ready` 的组成条件。`Ready` 会复制其中第一个为 `False` 的原因。 |
| `Committed` | 最近一次 `rcctl env commit` 的状态。被拒绝时报告 `NoDraft`、`ActiveProcesses`、`DraftMissing`、`InvalidPendingCommit`、`UnsupportedEnvSpecFields`、`UnsupportedRuntime`、`OverlaysNeedPrefix` 或 `EnvSpecConflict`；捕获系统变更时报告 `CapturingSystem` 或 `CaptureFailed`（再次 Commit 即可重试）。 |
| `DraftReady` | `rcctl env edit` 对应的 <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 卷和编辑器 <KubernetesPod /> 状态。 |
| `SystemChangesNeedImage` | <TechLinux /> 上的 <RcHomeEnvironment /> 当前 Revision 修改了系统层却未配置目标镜像，导致 Workspace 拒绝使用。参见[添加系统软件包](build.md#add-system-packages)。 |

## 删除环境 {#delete-an-environment}

```sh
rcctl -n development env delete py
```

`env delete` 会一并删除<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>及其所有 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>、卷和 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>。在交互终端中会先请求确认，非交互场景请传 `--yes`。

## 下一步 {#next-steps}

- [示例](examples/README.md)：挂接到 Workspace 的完整环境。
- [`rcctl workspace`](../cli/workspace.md)：其他 Workspace 参数。
- [`rcctl env`](../../reference/cli/rcctl.md#rcctl-env)：所有环境命令和参数。
