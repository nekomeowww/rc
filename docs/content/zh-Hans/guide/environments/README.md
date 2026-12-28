# 环境

环境（<RcWorkspaceEnvironment /> 资源）是一套可复用的 <RcWorkspace /> 配置：每个新 Workspace 一开始就具备的工具、dotfiles 和语言运行时。当多个 Workspace 需要同一套工具链，或者你想要一套可以审阅、重新构建并保存在 <TechGit /> 中的配置，而不是在每个 Workspace 里手动安装工具时，就可以使用它。

本页说明什么是环境。本节的其他页面介绍如何创建环境、从交互式会话中捕获环境、把它挂接到 Workspace，以及如何保持环境更新；[本节内容](#in-this-section)链接到了这些页面。

## 前提条件 {#prerequisites}

- `rcctl`，以及一个已安装 rc 的集群。参见[快速开始](../get-started/quick-start.md)。
- 一个支持 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>的 <KubernetesStorageClass />。参见
  [存储卷](../operate/storage-volumes.md#storageclass-requirements)。

示例使用<KubernetesNamespace>命名空间</KubernetesNamespace> `development`、StorageClass `csi-hostpath-sc` 和 <RcRunnerImage>runner 镜像</RcRunnerImage> `ghcr.io/nekomeowww/rc/runner:<version>`。请替换为你自己的值。使用与你的控制器所运行的 rc 发布版本一致的 runner 镜像（参见[选择 runner 镜像](../cli/workspace.md#choose-a-runner-image)）。`rcctl env` 也可以写作 `rcctl environment` 和 `rcctl environments`。

## 什么是环境 {#what-an-environment-is}

```mermaid
flowchart LR
  spec["EnvSpec file"] -- "rcctl env build" --> rev["Revision N<br/>volume (+ image)<br/>activation"]
  draft["Draft<br/>rcctl env edit"] -- "rcctl env commit" --> rev
  rev -- "CSI clone when a<br/>Workspace pins it" --> ws["Workspace"]
  ws -- "shell starts" --> act["enva activation<br/>PATH and variables"]
```

### EnvSpec 就是环境 {#the-envspec-is-the-environment}

环境由一个脚本描述，这个脚本就是 <RcEnvSpec />，就像 Dockerfile 描述镜像一样。EnvSpec 列出要安装的内容及安装顺序：

- 系统软件包和 root 级别的步骤；
- 工具链声明，例如 pixi 项目、proto 工具列表或 mise 工具；
- 要写入 home 的文件；
- 以 <RcWorkspace /> 用户身份运行的 shell 步骤；
- 环境激活时 shell 获得的变量和 `PATH` 条目。

一份简短的 EnvSpec，以及每部分的作用：

```yaml
schemaVersion: envspec/v1                       # 始终是 envspec/v1
platform:
  arch: amd64                                   # amd64 或 arm64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version> # 起点镜像
userSpace:
  tools:                                        # 用 mise 安装，每个 shell 的 PATH 中都有
    node: "22"
  files:                                        # 写入 home
    - path: ~/.gitconfig
      content: |
        [init]
          defaultBranch = main
  setup:                                        # shell 步骤，以 Workspace 用户身份按顺序运行
    - name: pnpm
      run: npm install --global pnpm@9
runtime:                                        # 环境激活时 shell 获得的内容
  env:
    EDITOR:
      type: literal
      value: vim
```

[编写 EnvSpec](envspec.md) 一步步写出这份文件并解释每一部分。[EnvSpec 参考](../../reference/envspec.md)列出了每个字段。

其余一切都只是这个脚本的缓存。每个<RcEnvironmentRevision>环境 Revision</RcEnvironmentRevision>（修订版本）保存一份卷（<KubernetesPVC />）的副本，还可以选择保存一个 OCI 镜像。Workspace 使用这些缓存，是因为克隆卷比重新运行脚本更快，但真正起决定作用的是 EnvSpec。你可以阅读、审阅、修改并重新构建它。

制作新 Revision 有两种方式：

| 方式 | 你要做的 | rc 做的 |
| --- | --- | --- |
| Build（构建） | 编写 EnvSpec 文件并运行 `rcctl env build` | 在 Build <KubernetesPod /> 中基于空白存储运行 EnvSpec |
| 编辑并 Commit（提交） | 用 `rcctl env edit` 在 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）中打开 shell，手动完成配置，然后运行 `rcctl env commit` | 把你修改过的文件转换为 EnvSpec 交给你审阅，并把 Draft 保存为下一个 Revision |

### Home 与 Prefix 环境 {#home-and-prefix-environments}

环境的作用域（`spec.scope`）在创建时设定，之后不能修改。

| | Home | Prefix |
| --- | --- | --- |
| 提供 | Workspace 的 <RcRunnerImage>runner 镜像</RcRunnerImage>和 home 卷 | 一个目录，`/opt/rc/envs/<name>` |
| 每个 Workspace | 最多一个 | 任意数量 |
| 何时激活 | 始终 | 作为默认环境时，或在 `enva shell <name>` / `enva run <name>` 中 |
| 在 Workspace 中可写 | 是，home 是 Workspace 自己的副本 | 否，以只读方式挂载 |
| 编辑会话写入 | home | `/opt/rc/envs/<name>`。home 是用完即丢弃的临时目录。 |
| 可包含 overlay | 否 | 是 |
| 可修改系统 | 是，需配合镜像（参见[添加系统软件包](build.md#add-system-packages)） | 否 |

`RC_ENV_PREFIX` 保存 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>的目录（`/opt/rc/envs/<name>`）。它在该环境的编辑会话、Build（构建）和重放中设置，也在该环境处于激活状态的 shell 中设置。在 Prefix 环境中，请安装到这个目录。写入 home 的任何内容都会丢失。Build 结束后目录为空的 Prefix Build 会以原因 `EmptyPrefix` 失败，`rcctl env commit` 也会拒绝提交空目录。

一个 Workspace 可以混合使用两者：一个 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>存放你的 dotfiles 和 shell 配置，每套工具链各用一个 Prefix 环境。只有 Prefix 环境的 Workspace 使用它自己的 `--image` 和 `--storage-class`。

### Activation 与 `enva` {#activation-and-enva}

Activation（激活）是 shell 从环境中得到的内容：放在 `PATH` 前面的目录、环境变量和 shell 钩子。rc 在制作 Revision（修订版本）时计算 Activation。在 Workspace 中，Home 环境和默认 Prefix 环境始终处于激活状态。`enva` 是与 `rc-kube` 一起位于 `PATH` 上的小工具，它列出已挂载的 Prefix 环境，并按 shell 在它们之间切换（`enva shell node`、`enva run node -- npm test`）。参见[在 shell 中激活环境](use.md#activate-environments-in-a-shell)。

### Revision 与固定 {#revisions-and-pinning}

每次 Build（构建）或 Commit（提交）都会生成一个新 Revision（修订版本），其编号只增不减。编号由控制器分配。每个 Revision 保存：

- 它的 EnvSpec，存放在名为 `<env>-rev-<n>` 的 <KubernetesConfigMap /> 中；
- 它的 <RcActivation>Activation</RcActivation>（激活）：环境激活时 shell 获得的变量、`PATH` 条目和 shell 钩子；
- 它的卷，以及在环境捕获镜像时它的镜像。

Workspace 首次使用某个环境时，会固定该环境的当前 Revision。之后的 Revision 不会改变已有的 Workspace。没有任何 Workspace 固定的 Revision 会被删除，但最新的三个除外。参见[将 Workspace 迁移到较新的 Revision](use.md#move-a-workspace-to-a-newer-revision)。

## 本节内容 {#in-this-section}

<Cards min="15rem">

<Card icon="i-lucide-file-code" title="编写 EnvSpec" link="envspec.md">
分步教程：工具、文件、配置步骤，以及 shell 获得的内容。
</Card>
<Card icon="i-lucide-hammer" title="创建与构建" link="build.md">

创建环境，从 EnvSpec 文件构建它，并添加系统软件包。

</Card>

<Card icon="i-lucide-camera" title="交互式" link="capture.md">

在 Draft（草稿）中手动完成配置，再把结果提交为可审阅的 EnvSpec。

</Card>

<Card icon="i-lucide-plug" title="挂载与激活" link="use.md">

把环境挂接到 Workspace，用 `enva` 切换，以及更新、查看和删除环境。

</Card>

<Card icon="i-lucide-flask-round" title="示例" link="examples/README.md">

完整的示例：Node.js 和 Python、Go、dotfiles、Dev Container 和 PyTorch。

</Card>

<Card icon="i-lucide-book-marked" title="EnvSpec 参考" link="../../reference/envspec.md">

每个 EnvSpec 字段，以及 Build 使用的 WorkspaceEnvironment 字段。

</Card>

</Cards>

## 下一步 {#next-steps}

- [`rcctl env`](../cli/env.md)：命令行中的环境命令。
- [概念](../get-started/concepts.md)：环境与 Workspace 的关系。
- [存储卷](../operate/storage-volumes.md)：环境卷使用的卷模式。
- [EnvSpec 设计说明](../../../../ai/references/envspec/INDEX.md)：EnvSpec 为什么是现在这个样子。
