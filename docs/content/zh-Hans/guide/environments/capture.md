# 交互式配置 {#capture-an-interactive-setup}

并不是每次搭环境前，你都能把所有依赖和配置细节一次写清楚。有时最快的做法，是直接在 <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 里打开 shell，像配置一台新开发机那样动手调试；配好后执行 <RcEnvironmentCommit>Commit</RcEnvironmentCommit>，`rc` 会自动对比变更、生成一份可审阅的 <RcEnvSpec />，确认后再将这份 Draft 固化为下一个 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>。

下面通过一个完整示例，演示如何交互式配置带 dotfiles 和 `~/.local/bin` 工具的 <RcHomeEnvironment />，并把这次会话沉淀成可复现的 EnvSpec。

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
<Prerequisite title="支持卷克隆的 StorageClass" command="kubectl get storageclass">

必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或设为默认 StorageClass。Kind 的 `standard` 类不支持卷克隆。见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="你有权创建环境" command="kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">

命令输出 `yes`。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 创建 <RcHomeEnvironment /> 并在其 <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 中打开 shell：

   ```sh
   rcctl -n development env create dev \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development env edit dev
   ```

   - `env edit` 会在需要时自动拉起编辑器 <KubernetesPod />，默认进入 `/bin/bash`（可在 `--` 后指定其他 shell，例如 `rcctl env edit dev -- /bin/sh`）。
   - 如果只想在 Draft 里非交互执行单条命令，用 `rcctl env exec dev -- COMMAND`；想先停掉空闲的编辑器 Pod 同时保留 Draft，执行 `rcctl env stop dev`。

2. 像配置新机器一样装好工具与配置，完成后退出 shell：

   ```sh
   curl -fsSL -o ~/.bashrc https://example.com/dotfiles/bashrc
   vim ~/.gitconfig
   mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   exit
   ```

3. 先预览提议，暂不提交：

   ```sh
   rcctl -n development env commit dev --dry-run
   ```

   审阅摘要会对每个变更文件给出分类：

   ```text
     Changed files:
     ✓ ~/.bashrc   → kept as file
     ✓ ~/.gitconfig   → kept as file
     ✗ ~/.local/bin/tool                       (binary, only in the snapshot or image)
   ```

   你的 dotfiles 属于文本文件，因此直接纳入 `userSpace.files`。下载的二进制工具虽然保留在本次 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 的卷里（从 Revision 2 克隆的 <RcWorkspace /> 依然能用），但如果将来基于 <RcEnvSpec /> 在空白存储上重建，就不会自动还原它（详见[Commit 如何提议 EnvSpec](#how-a-commit-proposes-an-envspec)）。

   摘要之后，`--dry-run` 会输出提议的 EnvSpec：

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
   > 内联文件保存在 <KubernetesConfigMap /> 中，ConfigMap 并非保密存储。切勿提交包含令牌或密钥的文件，在下一步中将其移除。

4. 执行 Commit。加上 `--edit` 可先在 `$EDITOR` 里编辑提议的 EnvSpec，顺手补上下载该工具的 `setup` 步骤，让后续 Build 也能还原它：

   ```sh
   rcctl -n development env commit dev --edit
   ```

   ```yaml
   userSpace:
       setup:
           - name: tool
             run: mkdir -p ~/.local/bin && curl -fsSL -o ~/.local/bin/tool https://example.com/tool/releases/v1.2.3/tool-linux-amd64 && chmod +x ~/.local/bin/tool
   ```

   - 确认后输出以 `Committed revision 2 of dev` 结尾（在无终端的脚本中运行需加 `--yes`）。
   - 确认后的 EnvSpec 会写回 `spec.envSpec` 指定的 ConfigMap（此处为 `dev-envspec`，若未设置则自动创建）。之后的编辑会话会在此基础上继续增量提议，后续 `env build dev --file ...` 也会基于最新 EnvSpec 从空白存储重建，不会回退到旧配置。

5. 用提交好的环境创建 Workspace：

   ```sh
   rcctl -n development workspace create mine --env dev
   ```

后续需要继续调整时，再次执行 `env edit dev` 即可：Draft 会从当前 Revision 起步，下一次 Commit 生成 Revision 3，而 `mine` 依然固定在 Revision 2。

## Commit 如何提议 EnvSpec {#how-a-commit-proposes-an-envspec}

编辑器 <KubernetesPod /> 启动时，<RcKube /> 会为受跟踪目录做一次基线快照：包括 home 目录，若是 <RcPrefixEnvironment /> 还会包含其专属目录（shell 历史、`~/.cache` 以及 `rc` 自身的 `~/.rc` 始终忽略）。执行 `rcctl env commit` 时，`rc` 通过对比 <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 与基线快照生成 <RcEnvSpec /> 提议。因为只看文件变更而不依赖命令历史，换用任意 shell 或镜像效果都一致，`rcctl env exec` 做的改动也会以同样方式被捕获。<TechWindows /> 编辑会话暂不支持快照。

提议按三步生成：

1. **变更的清单文件转为声明。** 对每个出现文件变更的目录，`rc` 会运行与仓库相同的工具链检测：
   - 在 Prefix 环境中，变更的 `pixi.toml`（连同 `pixi.lock`）和 `.prototools` 会转为 `pixi` 或 `proto` overlay。工具链写进相邻隐藏目录（如 `.pixi/`）的文件会标记为可重建，因为 Build 会根据清单重新安装它们；其余生成文件（如 proto 的 `tools/`）则标记为仅存在于快照中。在 <RcHomeEnvironment /> 中，这类项目只会作为普通文件保留并给出警告，因为只有 Prefix 环境支持 overlay。
   - 工具管理器配置文件（如 `mise.toml` 或 `.tool-versions`）会写入 `userSpace.toolManager` 和 `userSpace.tools` 并保留原文件。Build 时由 `mise` 安装（Home 环境装到 `~/.local/share/mise`，Prefix 环境装到 `<prefix>/.tools`），并自动推导 <RcActivation />（参见 [`userSpace`](../../reference/envspec.md#userspace)）。
2. **小型文本文件内联保留。** `~/` 或 `/workspace/` 下其余不超过 64 KiB 的变更文本文件，会连同内容和权限模式收入 `userSpace.files`。
3. **其余内容仅保留在快照中。** 二进制文件、超大文件、已删除文件以及跟踪目录外的文件，会标记为仅存在于快照或镜像中。它们仍保存在该 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 的卷里，供克隆出的 <RcWorkspace /> 使用，但基于 EnvSpec 在空白存储上重建时不会恢复。

受跟踪目录之外的改动完全不可见，例如用 `sudo apt-get install` 安装到根文件系统的软件包。若需保留，参见[添加系统软件包](build.md#add-system-packages)。

审阅界面先展示工具链声明，再列出每个变更文件及其标记：

| 标记 | 含义 |
| --- | --- |
| `✓` | 已纳入：声明了工具链的清单文件、写入 `userSpace.files` 的文本文件，或由已声明 overlay 在 Build 时自动重装的文件。 |
| `✗` | 未纳入 EnvSpec。旁注会说明原因，例如 `(binary, only in the snapshot or image)`。 |

以 `!` 开头的行表示警告，例如某个项目需要 Prefix 环境，或存在系统变更但未配置目标镜像。

使用限制：

- 受跟踪目录最多包含 250,000 个路径，超出后 <RcEnvironmentCommit>Commit</RcEnvironmentCommit> 无法识别差异并会失败。
- 审阅摘要最多列出 1,000 个变更文件。
- overlay 安装在 `/opt/rc/envs` 下，因此 `env commit` 会拒绝在 Home 环境中使用 overlay。
- 尚无运行时支持的字段（例如 `userSpace.dotfiles` 或 `platform.libc`）会以 `UnsupportedEnvSpecFields` 被拒绝。

## 下一步 {#next-steps}

- [添加系统软件包](build.md#add-system-packages)：保留 Commit 看不到的软件包。
- [把环境挂接到 Workspace](use.md#attach-environments-to-a-workspace)：使用已提交的 Revision。
- [EnvSpec 参考](../../reference/envspec.md)：Commit 会提议的字段。
- [`rcctl env commit`](../../reference/cli/rcctl.md#rcctl-env-commit) 和 [`rcctl env edit`](../../reference/cli/rcctl.md#rcctl-env-edit)：所有参数。
