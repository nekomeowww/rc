# EnvSpec 参考 {#envspec-reference}

EnvSpec 是 YAML 或 JSON。未知字段会被拒绝。本参考描述 `envspec/v1` schema，它由 [`enva/pkg/envspec`](../../../../enva/pkg/envspec) 中的 `envspec.EnvSpec` 类型定义。

rc 以三种方式使用 EnvSpec。并非每个字段都会被每种方式使用：

- **构建**：`rcctl env build`，或 `spec.envSpec` 指定的 ConfigMap 发生任何变化。构建 Pod 在环境的镜像中以 Workspace 用户身份基于空白存储运行 EnvSpec。它从不运行 `system`。
- **捕获**：在设置了 `spec.distribution.image` 的 Linux 环境上，构建以及 EnvSpec 修改了系统的提交，会先以 root 身份运行 `system`，并把结果作为镜像推送。
- **提交**：`rcctl env commit`。除捕获外，不运行任何内容。草稿的卷成为修订版本，EnvSpec 用来记录它。只有 `runtime` 和已安装的 overlay 会通过激活影响修订版本。

构建和提交都会在运行任何内容之前，以原因 `UnsupportedEnvSpecFields` 拒绝设置了 rc 不应用的字段的 EnvSpec。它们也会拒绝 Home 环境中的 overlay（`OverlaysNeedPrefix`）以及激活无法支持的 runtime 值（`UnsupportedRuntime`）。

当固定的修订版本既没有卷也没有镜像时，Workspace 也会运行 Prefix 环境 EnvSpec 的用户部分。构建和提交生成的修订版本都有卷，所以这种情况很少见。这样的运行会设置 `RC_ENV_PREFIX`，但无法读取 `spec.buildSecretRefs`。

## 概览 {#summary}

| 字段 | 构建 | 捕获 | 提交 | 激活 |
| --- | --- | --- | --- | --- |
| `schemaVersion` | 校验 | 校验 | 校验 | — |
| `platform.os` | 忽略；由 `spec.os` 决定 | 忽略 | 保留；首次提交省略它 | — |
| `platform.arch` | 忽略 | 镜像平台 | 保留；首次提交使用编辑器的架构 | — |
| `platform.libc`、`platform.cudaDriverMin` | 拒绝 | 拒绝 | 拒绝 | — |
| `base` | 忽略；运行环境的镜像 | `base.image` 是镜像的基础 | 保留；首次提交使用编辑器的镜像 | — |
| `system` | 不运行 | 以 root 运行，保存在镜像中 | 配合 `distribution.image` 捕获；从不根据文件提议 | — |
| Prefix 环境中的 `overlays`（pixi、proto、mise） | 安装 | 不运行 | 根据变化的清单文件声明 pixi 和 proto | 推导 |
| Home 环境中的 `overlays` | 拒绝 | 拒绝 | 拒绝 | — |
| 类型为 oci、weights 或 nix 的 `overlays`；`overlays[].default` | 拒绝 | 拒绝 | 拒绝 | — |
| `userSpace.files` | 写入 | 不运行 | 根据变化的文本文件提议 | — |
| `userSpace.setup` | 运行 | 不运行 | 只有你用 `--edit` 添加的部分 | — |
| `userSpace.toolManager`（`auto`、`mise`）、`userSpace.tools` | 用 `mise` 安装 | 不运行 | 根据工具管理器文件提议 | 推导 |
| `userSpace.toolManager: proto` | 拒绝 | 拒绝 | 拒绝 | — |
| `userSpace.dotfiles`、`userSpace.maintenance` | 拒绝 | 拒绝 | 拒绝 | — |
| `runtime.env`、`pathPrepend`、`shellHook` | — | — | — | 应用 |
| `runtime.workdir`、secret 类型的 `runtime.env` 值 | 拒绝 | 拒绝 | 拒绝 | — |

“不运行”表示该字段被接受，但在该路径上不起作用。

## 完整示例 {#a-complete-example}

这个示例展示了每个部分，但没有哪个环境能同时使用全部内容：`system` 部分只适用于带捕获的 Home 环境，而 overlay 需要 Prefix 环境，具体见下面各节。

```yaml
schemaVersion: envspec/v1
platform:
  os: linux
  arch: amd64
base:
  image: ghcr.io/nekomeowww/rc/runner:<version>
system:
  packageManager: apt
  packages:
    - jq
    - ripgrep
  layers:
    - name: github-cli
      feature:
        ref: ghcr.io/devcontainers/features/github-cli:1
        with:
          installDirectlyFromGitHubRelease: true
    - name: company-ca
      run: update-ca-certificates
overlays:
  - name: python
    kind: pixi
    envName: default
    files:
      pixi.toml: |
        [workspace]
        name = "py"
        channels = ["conda-forge"]
        platforms = ["linux-64"]

        [dependencies]
        python = "3.12.*"
userSpace:
  files:
    - path: ~/.config/pip/pip.conf
      content: |
        [global]
        index-url = https://pypi.example.com/simple
      mode: "0644"
  setup:
    - name: install-uv
      run: curl -LsSf https://astral.sh/uv/install.sh | sh
      timeout: 5m
    - name: private-index-token
      run: printf '%s' "$PIP_TOKEN" > ~/.config/pip/token
      env:
        PIP_TOKEN:
          type: secret
          value: pip-token
    - name: windows-only
      os: windows
      run: echo "runs only when the environment is for Windows"
runtime:
  env:
    PIP_CONFIG_FILE:
      type: literal
      value: /home/agent/.config/pip/pip.conf
  pathPrepend:
    - /home/agent/.local/bin
  shellHook: |
    alias ll='ls -l'
```

## `schemaVersion` {#schemaversion}

字符串，必填。必须为 `envspec/v1`。

## `platform` {#platform}

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `os` | `linux`、`windows` 或 `darwin`；可选 | EnvSpec 适用的 OS。省略表示任意 OS。 |
| `arch` | `amd64` 或 `arm64`；必填 | CPU 架构。 |
| `libc` | 字符串 | libc 约束，例如 `glibc`。当前版本会拒绝。 |
| `cudaDriverMin` | 字符串 | 所需的最低 CUDA 驱动版本。当前版本会拒绝。 |

构建使用 WorkspaceEnvironment 的 `spec.os`，而不是 `platform.os`，也不会把 `arch` 与节点进行比对。捕获把 `arch` 用作所推送镜像的平台。目前没有任何机制检查 `libc` 或 `cudaDriverMin`，所以设置了其中任何一个的 EnvSpec 会以原因 `UnsupportedEnvSpecFields` 被拒绝。首次提交会省略 `os`，并把 `arch` 设为编辑器 Pod 的架构。

## `base` {#base}

以下二者必须且只能设置一个：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `image` | 字符串 | OCI 镜像引用，例如 `ghcr.io/nekomeowww/rc/runner:<version>`。 |
| `preset` | 字符串 | 预设目录中的一个具名基础。 |

构建在 WorkspaceEnvironment 的镜像中运行（`spec.image`，为空时使用控制器的 runner 镜像），并忽略 `base`。捕获把它的层追加到 `base.image` 之上，所以请把它设为同一个镜像。rc 目前还没有预设目录，所以使用 `base.preset` 的捕获会失败。没有先前 EnvSpec 的提交会把 `base.image` 设为编辑器的镜像。

## `system` {#system}

对根文件系统的修改，以 root 身份运行。构建从不运行它们，因为修订版本的卷不包含根文件系统。只有捕获会运行它们，前提是在 Linux 上且设置了 `spec.distribution.image`，之后 Workspace 会把捕获的镜像用作 runner 镜像。Prefix 环境的 `system` 部分在任何地方都不会被应用。编辑会话不跟踪根文件系统，所以提交从不提议 `system` 部分：请用 `--edit` 或在 EnvSpec 文件中添加。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `packageManager` | `auto`、`apt`、`apk`、`dnf` 或 `pacman`；可选 | 用于 `packages` 的包管理器。`auto`（或省略）使用镜像中找到的第一个。它们都是 Linux 包管理器。 |
| `packages` | 字符串列表 | 要安装的软件包，在各层之前安装。 |
| `layers` | 层列表 | 有序的 root 步骤，在软件包之后执行。 |
| `env` | [值](#values)的映射 | 用于软件包安装和每一层的变量。它们不属于激活内容。 |

`layers` 的每个条目必须且只能设置 `feature` 和 `run` 之一：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `name` | 字符串，可选 | 在构建状态和日志中显示的步骤名称。 |
| `feature.ref` | 字符串，使用 `feature` 时必填 | OCI 镜像仓库中的 Dev Container Feature，例如 `ghcr.io/devcontainers/features/github-cli:1`。 |
| `feature.with` | 字符串、布尔值或整数的映射 | Feature 的选项。浮点数会被拒绝。 |
| `run` | 字符串 | shell 脚本。 |
| `env` | [值](#values)的映射 | 此层的变量，叠加在 `system.env` 之上。 |

在 Linux 上，如果 Home 修订版本的 EnvSpec 含有 `packages` 或 `layers` 但没有捕获的镜像，Workspace 会拒绝它（原因 `SystemReplayUnavailable`）。对于这样的修订版本，环境的 `SystemChangesNeedImage` 条件为 `True`。

### 将系统修改捕获到镜像 {#capture-system-changes-into-an-image}

`spec.distribution.image` 是 WorkspaceEnvironment 的字段，不是 EnvSpec 的字段。在 Linux 环境上设置它之后，每次构建还会把 EnvSpec 的 `system` 部分捕获为 `base.image` 之上的一个 OCI 层并推送。EnvSpec 修改了系统的提交也是如此：

```yaml
spec:
  distribution:
    image:
      repository: registry.example.com/envs/dev
      pushSecretRef:
        name: registry-push   # a kubernetes.io/dockerconfigjson Secret
```

提交的修订版本在其捕获成功后成为当前版本。捕获运行期间，`Committed` 报告 `CapturingSystem`。镜像的摘要记录在修订版本中。使用该 Home 修订版本的 Workspace 把这个镜像用作 runner 镜像。

## `overlays` {#overlays}

安装到各自目录并从那里激活的工具链。每个条目：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `name` | 字符串，必填 | 1 到 63 个字符：小写字母、数字、`.`、`_`、`-`，以字母或数字开头。在 EnvSpec 内唯一。 |
| `kind` | `pixi`、`proto` 或 `mise`；必填 | overlay 的生成方式。schema 中还有 `nix`、`oci` 和 `weights`，当前版本会拒绝。 |
| `files` | 相对路径到内容的映射 | `pixi`（`pixi.toml` 必填；`pixi.lock` 可选）、`proto`（`.prototools` 必填）和 `mise`（`mise.toml`、`.tool-versions` 或两者；至少一个必填）的输入。每个 overlay 最多 192 KiB。 |
| `lockPath` | 字符串，可选 | 用于 `pixi`，`files` 中锁文件的名称，默认为 `pixi.lock`。 |
| `envName` | 字符串，可选 | 用于 `pixi`，要安装并激活的 pixi 环境，默认为 `default`。 |
| `ref` | 字符串 | 用于 `oci` 和 `weights`，要挂载的镜像。这两种类型必填，且不能与 `files` 同时使用。 |
| `mountPath` | 绝对路径，可选 | overlay 的安装位置。不能是 `/`、`/opt`，也不能位于 `/usr` 或 `/home` 等系统目录内。 |
| `default` | 布尔值 | 当前版本会拒绝：由 Workspace 指定其默认环境。 |

各路径如何使用 overlay：

- **仅限 Prefix 环境。** 带有 overlay 的 Home 环境构建或提交会以原因 `OverlaysNeedPrefix` 被拒绝：overlay 安装在 `/opt/rc/envs` 下，位于 home 卷之外。
- **构建：** `pixi`、`proto` 和 `mise` overlay 安装在 `/opt/rc/envs/<env>/<overlay>` 下，或者当 `mountPath` 位于 `/opt/rc/envs/<env>` 内时安装在 `mountPath`。位于其外的 `mountPath` 会以原因 `OverlayOutsidePrefix` 失败。`pixi` 运行 `pixi install`，存在锁文件时带上 `--locked`。`proto` 运行 `proto install`，并把 `PROTO_HOME` 设为 overlay 的目录。`mise` 根据 overlay 的 `mise.toml` 和 `.tool-versions` 运行 `mise install`，并把 `MISE_DATA_DIR` 设为 overlay 的目录。在 Linux 上，这些工具来自挂载在 `/opt/rc/env-tools` 的 `env-tools` 镜像。
- **捕获**不安装 overlay。
- **提交：** 环境目录中发生变化的 `pixi.toml` 或 `.prototools` 会变成一个以其所在目录命名的 overlay，`mountPath` 设为该目录，清单文件（以及 `pixi.lock`）作为 `files`。其激活内容从会话在那里安装的内容中读取。
- **激活：** 从每个已安装的 overlay 推导。`pixi` 使用 `pixi shell-hook`（环境的 `bin` 加入 `PATH`，以及 `CONDA_PREFIX` 等变量）。`proto` 把 overlay 的 `bin` 和每个工具的 `bin` 加入 `PATH`，并设置 `PROTO_HOME`。`mise` 使用 `mise env --json`（每个已安装工具的 `bin` 加入 `PATH`，以及 `mise env` 报告的变量）。

## `userSpace` {#userspace}

Workspace 用户在 home 中进行的配置。构建按以下顺序运行：`files`，然后 `tools`，然后 `setup`（应用了工具的激活内容），最后是 overlay。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `files` | 文件列表 | 要写入的文件。 |
| `setup` | 步骤列表 | 按顺序运行的 shell 步骤。 |
| `toolManager` | `auto`、`mise` 或 `proto`；可选 | 用于 `tools` 的工具管理器。`auto`（或省略）使用 `mise`。当前版本拒绝 `proto`（请改用 `proto` overlay）。提交会根据变化的工具管理器文件（例如 `mise.toml`）设置它。 |
| `tools` | 工具名到版本的映射 | 在 `setup` 运行之前用 `mise`（Linux 上来自 `/opt/rc/env-tools/mise`）安装的工具：在 Home 环境中安装到 `~/.local/share/mise`，在 Prefix 环境中安装到 `<prefix>/.tools`（`/opt/rc/envs/<name>/.tools`）（构建和编辑会话都会把 `MISE_DATA_DIR` 设为该位置）。激活内容通过 `mise env --json` 自动推导。提交会根据变化的工具管理器或版本文件提议它们。 |
| `dotfiles` | 对象：`repository`、`ref`、`targetPath`、`installCommand`、`secretRef` | 当前版本会拒绝。请使用克隆并安装 dotfiles 的 setup 步骤。 |
| `maintenance` | 步骤列表 | 当前版本会拒绝。 |

`files` 的每个条目：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `path` | 字符串，必填 | `~/` 或 `/workspace/` 下的文件，不含 `..`。 |
| `content` | 字符串 | 文件内容。 |
| `mode` | 八进制字符串，可选 | 文件权限模式，例如 `"0600"`。默认为 `"0644"`。 |
| `overwrite` | 布尔值，可选 | 替换已有文件。不设置时，已有文件会被保留。 |

`~/` 是构建的 home：对于 Home 环境是 home 卷，对于 Prefix 环境是一个会被丢弃的临时目录。`/workspace/` 路径会写入构建 Pod 的 `/workspace`，任何修订版本都不会保留它。提交提议的文件使用 `~/` 或 `/workspace/`、`overwrite: true` 以及文件的权限模式。

`setup` 的每个条目：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `run` | 字符串，必填 | 以 Workspace 用户身份运行的 shell 脚本。 |
| `name` | 字符串，可选 | 在构建状态和日志中显示的步骤名称。默认为 `setup-<index>`。 |
| `workdir` | 字符串，可选 | 工作目录：`~`、`~/...`、相对路径（相对于 home）、`/workspace/...` 或其他绝对路径。默认为 home。 |
| `timeout` | 时长，可选 | 正的 Go 时长，例如 `10m`。运行时间超过它时步骤失败。 |
| `env` | [值](#values)的映射 | 此步骤的变量。 |
| `os` | `linux`、`windows` 或 `darwin`；可选 | 只在该 OS 上运行此步骤。在其他 OS 上跳过。 |

构建在第一个失败的步骤处停止，`rcctl env build --wait` 会报告它。提交从不提议 setup 步骤，因为它看到的是文件，而不是命令。请用 `rcctl env commit --edit` 添加步骤，如[捕获交互式配置](../guide/environments/capture.md)所示。

## `runtime` {#runtime}

环境激活时 shell 获得的内容。由构建或提交生成的修订版本会把这些内容加入其激活内容，位于 overlay 的值之后、环境的 `spec.pathPrepend` 和 `spec.shellHooks` 之前。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `env` | [值](#values)的映射 | 要设置的变量，按原样设置，不做展开。只允许 `literal` 值。`secret` 值会被拒绝。 |
| `pathPrepend` | 字符串列表 | 按顺序放在 `PATH` 前面的目录。按原样使用，不做变量展开。 |
| `shellHook` | 字符串 | shell 在激活时运行的 POSIX shell 源码。它在激活内容中显示为钩子 `envspec`。不经 shell 启动的进程不会运行它。 |
| `workdir` | 绝对路径 | 拒绝：Workspace 进程自行选择工作目录。 |

EnvSpec 设置了 `runtime.workdir` 或 secret 类型 `runtime.env` 值的构建会以原因 `UnsupportedRuntime` 失败。包含这类设置的提交会以原因 `InvalidPendingCommit` 被拒绝。

## 值 {#values}

`system.env`、`system.layers[].env`、`userSpace.setup[].env` 和 `runtime.env` 把变量名映射到值。名称必须以字母或 `_` 开头，并且只包含字母、数字和 `_`。每个值：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `type` | `literal` 或 `secret`；必填 | |
| `value` | 字符串，必填 | 对于 `literal`，即值本身。对于 `secret`，是环境 `spec.buildSecretRefs` 中某个条目的 `id`。 |
| `label` | 字符串，可选 | 显示用的标签。构建不使用它。 |

`secret` 值从 `spec.buildSecretRefs` 指定的 Secret 中读取，只在步骤运行期间读取，并且从不保存在修订版本中：

```yaml
spec:
  buildSecretRefs:
    - id: pip-token
      secretName: pip
      key: token
```

secret `id` 不在 `spec.buildSecretRefs` 中的步骤会以 `missing required build secret` 失败。

## 环境使用的 WorkspaceEnvironment 字段 {#workspaceenvironment-fields-used-by-environments}

这些字段位于 WorkspaceEnvironment 上，与 `storage` 以及[自定义资源](crds/README.md)中列出的其他字段并列：

| 字段 | 含义 |
| --- | --- |
| `image` | 编辑器 Pod 和构建 Pod 的 runner 镜像，新 Workspace 会复制它。可选：为空时选择控制器针对该环境 OS 的 runner 镜像。 |
| `scope` | `Home`（默认）或 `Prefix`。不能修改。 |
| `envSpec.configMapRef` | 保存 EnvSpec 的 ConfigMap 键。其内容变化会触发一次构建。`rcctl env build` 和 `rcctl env commit` 会保持它为最新。 |
| `distribution.image` | 在 Linux 上捕获到 `repository`；参见[上文](#capture-system-changes-into-an-image)。 |
| `buildSecretRefs` | 步骤可以读取的 Secret；参见[值](#values)。 |
| `pathPrepend` | 额外的 `PATH` 条目，位于推导出的激活内容之后。 |
| `shellHooks` | shell 在激活时 source 的内联脚本（`name`、`script`），位于推导出的激活内容之后。 |

Workspace 在 `spec.environments` 中列出它的环境，每个条目有一个 `name`，以及为某一个 Prefix 环境设置的可选 `default: true`。`rcctl workspace create --env NAME --default-env NAME` 会填写它。

## 下一步 {#next-steps}

- [从 EnvSpec 构建环境](../guide/environments/build.md#build-an-environment-from-an-envspec)：运行一个 EnvSpec。
- [提交如何提议 EnvSpec](../guide/environments/capture.md#how-a-commit-proposes-an-envspec)：提交得到的 EnvSpec 从何而来。
- [WorkspaceEnvironment](crds/workspaces/workspace-environment.md)：资源的每个字段。
- [EnvSpec 设计说明](../../../ai/references/envspec/INDEX.md)：EnvSpec 为什么是现在这个样子。
