# 交互式配置 {#capture-an-interactive-setup}

除了先编写 <RcEnvSpec />，你也可以在 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）中手动配置<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>。<RcEnvironmentCommit>Commit</RcEnvironmentCommit>（提交）时，rc 会根据你修改过的文件提议一个 EnvSpec，你审阅之后它才会成为下一个 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）。

目标：手动配置一个 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>，包含你的 dotfiles 和一个下载到 `~/.local/bin` 的工具，并把它保存为可审阅的 EnvSpec。

## 前提条件 {#prerequisites}

<Prerequisites check="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io
rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rc 已安装" command="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io">

Environment <KubernetesCRD /> 随 rc 一起安装。见[安装](../deploy/installation.md)。

</Prerequisite>
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或把它设为默认。Kind 的 `standard` 类不能克隆卷。见[StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="你有权创建环境" command="kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">

命令输出 `yes`。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 创建 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>并在其 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）中打开 shell：

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development env edit dev
   ```

   `env edit` 会在编辑器 <KubernetesPod /> 未运行时启动它，并打开 `/bin/bash`，除非你指定其他 shell，例如 `rcctl env edit dev -- /bin/sh`。要在 Draft 中不经终端运行单条命令，使用 `rcctl env exec dev -- COMMAND`。`rcctl env stop dev` 会停止空闲的编辑器 Pod 并保留 Draft。

2. 像在新机器上一样完成配置，然后退出 shell：

   ```sh
   curl -fsSL -o ~/.bashrc https://example.com/dotfiles/bashrc
   vim ~/.gitconfig
   mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   exit
   ```

3. 在不提交的情况下审阅提议：

   ```sh
   rcctl -n development env commit dev --dry-run
   ```

   审阅内容如下：

   ```text
     Changed files:
     ✓ ~/.bashrc   → kept as file
     ✓ ~/.gitconfig   → kept as file
     ✗ ~/.local/bin/tool                       (binary, only in the snapshot or image)
   ```

   你的 dotfiles 是文本，所以保留为 `userSpace.files`。该工具是二进制文件。它在这个 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）的卷中，所以从 Revision 2 克隆的 <RcWorkspace /> 会有它，但从 <RcEnvSpec /> 构建则不会重新生成它。[Commit 如何提议 EnvSpec](#how-a-commit-proposes-an-envspec) 解释了这些标记。

   审阅之后，`--dry-run` 会打印提议的 EnvSpec：

   ```yaml
   schemaVersion: envspec/v1
   platform:
       arch: amd64
   base:
       image: ghcr.io/nekomeowww/rc/runner:<version>
   userSpace:
       files:
           - path: ~/.bashrc
             content: |
               export EDITOR=vim
               alias ll='ls -l'
             mode: "0644"
             overwrite: true
           - path: ~/.gitconfig
             content: |
               [user]
                   name = Example User
                   email = user@example.com
             mode: "0644"
             overwrite: true
   ```

   > [!WARNING]
   > 内联文件保存在 <KubernetesConfigMap /> 中，ConfigMap 不是保密的。不要提交包含令牌的文件。请在下一步中移除它们。

4. 提交。`--edit` 会先在 `$EDITOR` 中打开提议的 EnvSpec。添加一个下载该工具的 setup 步骤，这样 Build（构建）也能重新生成它：

   ```sh
   rcctl -n development env commit dev --edit
   ```

   ```yaml
   userSpace:
       setup:
           - name: tool
             run: mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   ```

   确认之后，输出以 `Committed revision 2 of dev` 结尾。没有终端时，`commit` 需要 `--yes`。

   接受的 EnvSpec 会写回 `spec.envSpec` 指定的 ConfigMap，这里是 `dev-envspec`；如果 `spec.envSpec` 没有指定 ConfigMap，Commit（提交）会创建它。因此之后的 Build 绝不会重放较旧的 EnvSpec。之后的编辑会话会在它之上提议修改，而 `env build dev --file ...` 会基于空白存储从它重新构建环境。

5. 从它创建 Workspace：

   ```sh
   rcctl -n development workspace create mine --env dev
   ```

之后要修改环境，再次运行 `env edit dev`。Draft 从当前 Revision 开始，下一次 Commit 生成 Revision 3。`mine` 停留在 Revision 2。

## Commit 如何提议 EnvSpec {#how-a-commit-proposes-an-envspec}

`rcctl env edit` 的编辑器 <KubernetesPod /> 启动时，<RcKube /> 会为它跟踪的文件做一次快照：home，以及 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>的目录。shell 历史、`~/.cache` 和 rc 自己的 `~/.rc` 永远不会被跟踪。`rcctl env commit` 把 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）与该快照比较，并根据发生变化的文件提议一个 <RcEnvSpec />。你输入的命令不会被记录，所以使用哪个 shell 或镜像都无关紧要。`rcctl env exec` 以同样的方式修改 Draft。<TechWindows /> 编辑会话暂时还不做快照。

提议分三步生成：

1. **变化的清单文件变成声明。** rc 对每个包含变化文件的目录运行与仓库相同的工具链检测。当它识别的清单文件发生变化时，该清单会变成一项声明：
   - Prefix 环境中的 `pixi.toml`（连同 `pixi.lock`）和 `.prototools` 会变成 `pixi` 或 `proto` overlay。工具链安装到相邻隐藏目录（例如 `.pixi/`）中的文件会被标记为重新构建，因为 Build（构建）会根据清单再次安装它们。它安装的其他文件，例如 proto 的 `tools/`，会列为仅存在于快照中。在 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>中，这样的项目会作为普通文件保留，并给出警告，因为只有 Prefix 环境可以包含 overlay。
   - 工具管理器文件，例如 `mise.toml` 或 `.tool-versions`，会设置 `userSpace.toolManager` 和 `userSpace.tools`，并作为文件保留。Build 会用 `mise` 安装它们（在 Home 环境中安装到 `~/.local/share/mise`，在 Prefix 环境中安装到 `<prefix>/.tools`），并自动推导其 <RcActivation>Activation</RcActivation>（激活）（参见 [`userSpace`](../../reference/envspec.md#userspace)）。
2. **保留小型文本文件。** `~/` 或 `/workspace/` 下任何其他发生变化且不超过 64 KiB 的文本文件，会连同内容和权限模式变成一个 `userSpace.files` 条目。
3. **其余内容只留在快照中。** 二进制文件、较大的文件、已删除的文件以及其他位置的文件，会列为仅存在于快照或镜像中。<RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）的卷中仍有它们，所以从它克隆的 <RcWorkspace /> 也有。从 EnvSpec 基于空白存储构建则没有。

被跟踪目录之外的变化完全不可见，包括用 `sudo apt-get install` 安装到根文件系统的软件包。要保留它们，参见[添加系统软件包](build.md#add-system-packages)。

审阅先列出声明，然后列出每个变化的文件及其标记：

| 标记 | 含义 |
| --- | --- |
| `✓` | 保留：声明了某些内容的清单文件、作为 `userSpace.files` 保留的文件，或由已声明 overlay 安装、Build 时会再次安装的文件。 |
| `✗` | 未纳入 EnvSpec。备注会说明原因，例如 `(binary, only in the snapshot or image)`。 |

以 `!` 开头的行是警告，例如某个项目需要 Prefix 环境，或者存在系统修改但没有镜像。

限制：

- 被跟踪的目录最多包含 250,000 个路径。超过时，<RcEnvironmentCommit>Commit</RcEnvironmentCommit>（提交）无法判断哪些内容发生了变化，会失败。
- 审阅最多列出 1,000 个变化的文件。
- overlay 安装在 `/opt/rc/envs` 下，所以只有 Prefix 环境能保留它们。`env commit` 会为 Home 环境拒绝它们。
- 尚无任何机制应用的字段，例如 `userSpace.dotfiles` 或 `platform.libc`，会以原因 `UnsupportedEnvSpecFields` 被拒绝。

## 下一步 {#next-steps}

- [添加系统软件包](build.md#add-system-packages)：保留 Commit 看不到的软件包。
- [把环境挂接到 Workspace](use.md#attach-environments-to-a-workspace)：使用已提交的 Revision。
- [EnvSpec 参考](../../reference/envspec.md)：Commit 会提议的字段。
- [`rcctl env commit`](../../reference/cli/rcctl.md#rcctl-env-commit) 和 [`rcctl env edit`](../../reference/cli/rcctl.md#rcctl-env-edit)：所有参数。
