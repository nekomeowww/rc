# 环境

每次拉起一台新的 <RcWorkspace /> 都要重新装一遍编译器、语言运行时和 dotfiles，不仅费时，不同开发机之间也很容易越配越乱。<RcWorkspaceEnvironment />（环境）把这套配置沉淀成一份可复用、有版本记录的起点——既能放进 <TechGit /> 审阅，也能随时重新构建。

只需在 <RcEnvSpec /> 里声明一次（或从交互式会话里捕获），新 Workspace 就能通过卷克隆在几秒内拿到开箱即用的工具链，不必反复从头跑安装脚本。想直接动手配置，可以跳到[本节内容](#in-this-section)。

## 前提条件 {#prerequisites}

- 已安装 <Rcctl />，且指向运行 `rc` 的集群。参见[快速开始](../get-started/quick-start.md)。
- 集群中具备支持 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>的 <KubernetesStorageClass />。参见[存储卷](../operate/storage-volumes.md#storageclass-requirements)。

本节示例统一使用<KubernetesNamespace>命名空间</KubernetesNamespace> `development`、StorageClass `csi-hostpath-sc` 和 <RcRunnerImage>runner 镜像</RcRunnerImage> `ghcr.io/nekomeowww/rc/runner:<version>`，使用时请替换为集群实际值，并确保 runner 镜像与控制器版本一致（参见[选择 runner 镜像](../cli/workspace.md#choose-a-runner-image)）。`rcctl env` 也可以写作 `rcctl environment` 或 `rcctl environments`。

## 什么是环境 {#what-an-environment-is}

```mermaid
flowchart LR
  spec["EnvSpec file"] -- "rcctl env build" --> rev["Revision N<br/>volume (+ image)<br/>activation"]
  draft["Draft<br/>rcctl env edit"] -- "rcctl env commit" --> rev
  rev -- "CSI clone when a<br/>Workspace pins it" --> ws["Workspace"]
  ws -- "shell starts" --> act["enva activation<br/>PATH and variables"]
```

### EnvSpec 就是环境 {#the-envspec-is-the-environment}

可以把 <RcEnvSpec /> 理解为容器镜像里的 Dockerfile——它是环境的唯一真相来源，按顺序声明要安装和配置的一切：

- 系统软件包与 root 级别步骤；
- 工具链声明，例如 pixi 项目、proto 工具列表或 mise 工具；
- 写入 home 目录的文件；
- 以 <RcWorkspace /> 用户身份执行的 shell 步骤；
- 环境激活时注入到 shell 的环境变量和 `PATH` 条目。

下面是一份简短示例：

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

想一步步拆解各部分写法，可以查看[编写 EnvSpec](envspec.md)；完整字段清单见[EnvSpec 参考](../../reference/envspec.md)。

其余一切都只是这份脚本的缓存。每次构建或提交生成的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）都会保留一份预装好的卷（<KubernetesPVC />），按需还会附带一个 OCI 镜像。Workspace 启动时直接克隆这份卷，比重新跑脚本快得多；而真正起决定作用的始终是 EnvSpec——你可以随时阅读、审阅、修改并重建它。

生成新 Revision 有两种方式：

| 方式 | 你的操作 | rc 的动作 |
| --- | --- | --- |
| 声明式 Build | 编写 EnvSpec 文件并运行 `rcctl env build` | 在 Build <KubernetesPod /> 中基于空白存储执行 EnvSpec |
| 交互式编辑并 Commit | 用 `rcctl env edit` 进入 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）手动配置，再运行 `rcctl env commit` | 将变更文件提议为 EnvSpec 交你审阅，确认后把 Draft 保存为下一个 Revision |

### Home 与 Prefix 环境 {#home-and-prefix-environments}

环境的作用域（`spec.scope`）在创建时选定，之后不可修改，对应两类典型用途：

| | Home | Prefix |
| --- | --- | --- |
| 提供 | Workspace 的 <RcRunnerImage>runner 镜像</RcRunnerImage>和 home 卷 | 独立目录 `/opt/rc/envs/<name>` |
| 每个 Workspace 数量 | 最多一个 | 任意数量 |
| 何时激活 | 始终 | 设为默认环境时，或在 `enva shell <name>` / `enva run <name>` 中 |
| 在 Workspace 中可写 | 是，home 为该 Workspace 独立副本 | 否，以只读方式挂载 |
| 编辑会话写入位置 | home | `/opt/rc/envs/<name>`（home 为临时目录，用完即丢弃） |
| 可包含 overlay | 否 | 是 |
| 可修改系统 | 是，需配合镜像捕获（参见[添加系统软件包](build.md#add-system-packages)） | 否 |

组合使用时记住两条规则：

- **Prefix 工具链统一装进 `$RC_ENV_PREFIX`。** 该变量指向 <RcPrefixEnvironment /> 的目录（`/opt/rc/envs/<name>`），在编辑会话、Build、重放和激活后的 shell 中都会自动设置。写入 home 的文件会被丢弃；如果目录最终为空，Build 会以 `EmptyPrefix` 失败，`rcctl env commit` 也会拒绝提交。
- **一个 Home 搭配多个 Prefix。** 用 <RcHomeEnvironment /> 存放个人 dotfiles 和 shell 偏好，把各套语言或项目工具链拆成独立的 Prefix 环境按需挂载。只挂载 Prefix 环境的 Workspace 自行通过 `--image` 和 `--storage-class` 指定镜像与存储。

### Activation 与 `enva` {#activation-and-enva}

环境激活后，shell 会获得一组前置 `PATH` 目录、环境变量和 shell 钩子——这就是 <RcActivation />，由 `rc` 在生成 Revision 时提前算好。

在 Workspace 中，Home 环境和默认 Prefix 环境始终自动激活。若想查看其他已挂载的 Prefix 环境，或在单个 shell 里自由切换工具链（`enva shell node`、`enva run node -- npm test`），可以直接调用 <RcEnva />——它与 <RcKube /> 一起放在 `PATH` 上，开箱可用。详见[在 shell 中激活环境](use.md#activate-environments-in-a-shell)。

### Revision 与固定 {#revisions-and-pinning}

每次 <RcEnvironmentBuild>Build</RcEnvironmentBuild> 或 <RcEnvironmentCommit>Commit</RcEnvironmentCommit> 都会生成一个不可变的新 Revision，编号由控制器单调递增分配。每个 Revision 记录：

- 对应的 EnvSpec，存放在名为 `<env>-rev-<n>` 的 <KubernetesConfigMap /> 中；
- 计算好的 <RcActivation />（`PATH` 条目、环境变量与 shell 钩子）；
- 对应的卷，以及开启镜像捕获时生成的 OCI 镜像。

Workspace 首次挂载某个环境时会自动固定当时的 Revision，后续更新不会影响正在使用的 Workspace。除了最新的三个 Revision 外，不再被任何 Workspace 固定的旧版本会被自动清理。参见[将 Workspace 迁移到较新的 Revision](use.md#move-a-workspace-to-a-newer-revision)。

## 本节内容 {#in-this-section}

<Cards min="15rem">

<Card icon="i-lucide-file-code" title="编写 EnvSpec" link="envspec.md">
分步教程：工具、文件、配置步骤，以及 shell 获得的内容。
</Card>
<Card icon="i-lucide-hammer" title="创建与构建" link="build.md">

创建环境，从 EnvSpec 文件构建它，并添加系统软件包。

</Card>

<Card icon="i-lucide-camera" title="交互式" link="capture.md">

在 Draft 中手动完成配置，再把结果提交为可审阅的 EnvSpec。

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
