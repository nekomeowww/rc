# EnvSpec 参考 {#envspec-reference}

一份 <RcEnvSpec /> 是严格校验的 YAML 或 JSON 文档，遵循 `envspec/v1` schema（拒绝未知字段；Go 类型定义见 [`enva/pkg/envspec`](../../../../enva/pkg/envspec) 中的 `envspec.EnvSpec`）。

rc 在三条路径中消费 EnvSpec，各路径使用的字段子集不同：

- **<RcEnvironmentBuild>构建</RcEnvironmentBuild>：** 由 `rcctl env build` 或 `spec.envSpec` 指向的 <KubernetesConfigMap /> 变更触发。构建 <KubernetesPod /> 在环境镜像中以 <RcWorkspace /> 用户身份基于空白存储执行 EnvSpec，永不运行 `system`。
- **捕获：** 在配置了 `spec.distribution.image` 的 <TechLinux /> 环境上，构建以及修改了 `system` 的提交会先以 root 身份执行 `system`，并将结果推送为 OCI 镜像。
- **<RcEnvironmentCommit>提交</RcEnvironmentCommit>：** 由 `rcctl env commit` 触发。除捕获外不执行任何脚本：<RcEnvironmentDraft>草稿</RcEnvironmentDraft>卷直接成为<RcEnvironmentRevision>修订版本</RcEnvironmentRevision>并由 EnvSpec 记录，仅 `runtime` 与已安装的 overlay 通过<RcActivation>激活</RcActivation>生效。

构建与提交执行前均强制执行以下校验拦截：

- **`UnsupportedEnvSpecFields`：** 设置了当前版本 rc 未应用的字段。
- **`OverlaysNeedPrefix`：** 在 <RcHomeEnvironment /> 中声明了 overlay。
- **`UnsupportedRuntime`：** 设置了激活流程无法支持的 `runtime` 字段。

当 <RcPrefixEnvironment /> 的固定修订版本既无卷也无镜像时（极少出现，因为构建与提交都会生成卷），Workspace 会携带 `RC_ENV_PREFIX` 直接重放用户空间部分，且无法读取 `spec.buildSecretRefs`。

## 概览 {#summary}

| 字段 | 构建 | 捕获 | 提交 | 激活 |
| --- | --- | --- | --- | --- |
| `schemaVersion` | 校验 | 校验 | 校验 | — |
| `platform.os` | 忽略；由 `spec.os` 决定 | 忽略 | 保留；首次提交省略 | — |
| `platform.arch` | 忽略 | 镜像平台 | 保留；首次提交采用编辑器架构 | — |
| `platform.libc`、`platform.cudaDriverMin` | 拒绝 | 拒绝 | 拒绝 | — |
| `base` | 忽略；运行环境镜像 | `base.image` 作为基础镜像 | 保留；首次提交采用编辑器镜像 | — |
| `system` | 不运行 | 以 root 运行并固化至镜像 | 配合 `distribution.image` 捕获；从不按文件提议 | — |
| Prefix 环境中的 `overlays`（pixi、proto、mise） | 安装 | 不运行 | 根据变更清单声明 pixi 与 proto | 推导 |
| Home 环境中的 `overlays` | 拒绝 | 拒绝 | 拒绝 | — |
| 类型为 oci、weights 或 nix 的 `overlays`；`overlays[].default` | 拒绝 | 拒绝 | 拒绝 | — |
| `userSpace.files` | 写入 | 不运行 | 根据变更文本文件提议 | — |
| `userSpace.setup` | 运行 | 不运行 | 仅包含 `--edit` 手动添加项 | — |
| `userSpace.toolManager`（`auto`、`mise`）、`userSpace.tools` | 用 `mise` 安装 | 不运行 | 根据工具管理器文件提议 | 推导 |
| `userSpace.toolManager: proto` | 拒绝 | 拒绝 | 拒绝 | — |
| `userSpace.dotfiles`、`userSpace.maintenance` | 拒绝 | 拒绝 | 拒绝 | — |
| `runtime.env`、`pathPrepend`、`shellHook` | — | — | — | 应用 |
| `runtime.workdir`、secret 类型 `runtime.env` 值 | 拒绝 | 拒绝 | 拒绝 | — |

“不运行”表示字段会被接受，但在该路径上不产生效果。

## 完整示例 {#a-complete-example}

以下示例展示全部配置节；实际使用中 `system` 仅适用于启用捕获的 <RcHomeEnvironment />，`overlays` 仅适用于 <RcPrefixEnvironment />。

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

必填字符串，必须为 `envspec/v1`。

## `platform` {#platform}

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `os` | `linux`、`windows` 或 `darwin`；可选 | 目标操作系统；省略表示不限 OS。 |
| `arch` | `amd64` 或 `arm64`；必填 | CPU 架构。 |
| `libc` | 字符串 | libc 约束（如 `glibc`）；当前版本拒绝。 |
| `cudaDriverMin` | 字符串 | 最低 CUDA 驱动版本要求；当前版本拒绝。 |

- 构建依据 <RcWorkspaceEnvironment /> 的 `spec.os`（忽略 `platform.os`），且不校验 `arch` 与节点架构是否一致。
- 捕获以 `arch` 作为推送镜像的目标平台。
- 设置 `libc` 或 `cudaDriverMin` 将以 `UnsupportedEnvSpecFields` 被拒绝。
- 首次提交省略 `os`，并取编辑器 Pod 的架构作为 `arch`。

## `base` {#base}

必须且仅能设置以下一项：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `image` | 字符串 | OCI 镜像引用（如 `ghcr.io/nekomeowww/rc/runner:<version>`）。 |
| `preset` | 字符串 | 预设目录中的具名基础镜像。 |

- 构建运行在 WorkspaceEnvironment 指定镜像中（`spec.image`，为空时回退至控制器的 <RcRunnerImage>runner 镜像</RcRunnerImage>），并忽略 `base`。
- 捕获在 `base.image` 之上追加 OCI 层，须与环境镜像保持一致。rc 暂未提供预设目录，使用 `base.preset` 的捕获将失败。
- 无先前 EnvSpec 的首次提交将 `base.image` 设为编辑器镜像。

## `system` {#system}

以 root 身份执行的根文件系统变更。

- **执行范围：** 构建不执行（修订版本卷不包含 `/`）；仅在配置了 `spec.distribution.image` 的 <TechLinux /> 捕获阶段运行，后续 Workspace 将该捕获镜像作为 runner 镜像。<RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>的 `system` 节不会在任何路径生效。
- **提交行为：** 编辑会话不跟踪根文件系统，因此提交不会自动提议 `system`；需通过 `--edit` 或 EnvSpec 文件显式添加。
- **Linux 校验：** 若 Home 修订版本的 EnvSpec 含 `packages` 或 `layers` 却缺少捕获镜像，Workspace 将拒绝启动（`SystemReplayUnavailable`），环境同时报告 `SystemChangesNeedImage=True`。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `packageManager` | `auto`、`apt`、`apk`、`dnf` 或 `pacman`；可选 | 安装 `packages` 所用的 Linux 包管理器；`auto`（或省略）选用镜像内首个可用包管理器。 |
| `packages` | 字符串列表 | 在 `layers` 之前安装的软件包列表。 |
| `layers` | 层列表 | 紧随 `packages` 之后按序执行的 root 步骤。 |
| `env` | [值](#values)映射 | 软件包安装及所有层共享的变量（不写入激活环境）。 |

`layers` 每项必须且仅能设置 `feature` 或 `run` 之一：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `name` | 字符串，可选 | 构建状态与日志中展示的步骤名称。 |
| `feature.ref` | 字符串，使用 `feature` 时必填 | OCI 仓库中的 <TechDevContainer /> Feature 引用（如 `ghcr.io/devcontainers/features/github-cli:1`）。 |
| `feature.with` | 字符串、布尔值或整数映射 | Feature 选项；拒绝浮点数。 |
| `run` | 字符串 | Shell 脚本。 |
| `env` | [值](#values)映射 | 单层变量，叠加在 `system.env` 之上。 |

### 将系统修改捕获到镜像 {#capture-system-changes-into-an-image}

`spec.distribution.image` 属于 <RcWorkspaceEnvironment /> 字段，而非 EnvSpec 字段。在 Linux 环境上设置该字段后，每次构建及每次变更 `system` 的提交都会将 `system` 捕获为 `base.image` 之上的 OCI 层并推送：

```yaml
spec:
  distribution:
    image:
      repository: registry.example.com/envs/dev
      pushSecretRef:
        name: registry-push   # a kubernetes.io/dockerconfigjson Secret
```

捕获期间 `Committed` 报告 `CapturingSystem`；成功后镜像摘要写入修订版本并切换为当前版本，使用该 Home 修订版本的 Workspace 即以此镜像作为 runner 镜像。

## `overlays` {#overlays}

安装到独立目录并从中激活的自包含工具链。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `name` | 字符串，必填 | 1–63 个字符（`[a-z0-9._-]`，须以字母或数字开头），在 EnvSpec 内唯一。 |
| `kind` | `pixi`、`proto` 或 `mise`；必填 | overlay 生成方式；schema 中的 `nix`、`oci` 与 `weights` 当前版本拒绝。 |
| `files` | 相对路径到内容的映射 | `pixi`（`pixi.toml` 必填，`pixi.lock` 可选）、`proto`（`.prototools` 必填）与 `mise`（`mise.toml` 和/或 `.tool-versions`，至少一项必填）的清单输入。单个 overlay 上限 192 KiB。 |
| `lockPath` | 字符串，可选 | `pixi` 使用，`files` 中锁文件名（默认 `pixi.lock`）。 |
| `envName` | 字符串，可选 | `pixi` 使用，待安装与激活的 pixi 环境名（默认 `default`）。 |
| `ref` | 字符串 | `oci` 与 `weights` 的镜像引用（与 `files` 互斥）。 |
| `mountPath` | 绝对路径，可选 | 安装目录；禁止为 `/`、`/opt` 或 `/usr`、`/home` 等系统目录内部路径。 |
| `default` | 布尔值 | 当前版本拒绝（由 Workspace 直接指定默认环境）。 |

各路径行为：

- **仅限 Prefix 环境：** Home 环境的构建或提交包含 overlay 时直接失败（`OverlaysNeedPrefix`），因为 overlay 安装在 home 卷之外的 `/opt/rc/envs` 下。
- **构建：** 将 `pixi`、`proto`、`mise` overlay 安装到 `/opt/rc/envs/<env>/<overlay>`（若指定 `mountPath` 且位于 `/opt/rc/envs/<env>` 内则安装至 `mountPath`，越界则以 `OverlayOutsidePrefix` 失败）。`pixi` 执行 `pixi install`（存在锁文件时附加 `--locked`）；`proto` 设置 `PROTO_HOME` 为 overlay 目录后执行 `proto install`；`mise` 设置 `MISE_DATA_DIR` 为 overlay 目录后执行 `mise install`。Linux 上这些工具来自挂载于 `/opt/rc/env-tools` 的 `env-tools` 镜像。
- **捕获：** 不安装 overlay。
- **提交：** 环境目录内变更的 `pixi.toml` 或 `.prototools` 会被提议为以目录命名的 overlay（`mountPath` 指向该目录，清单及 `pixi.lock` 写入 `files`），激活信息从会话安装结果读取。
- **激活：** 由已安装 overlay 自动推导：`pixi` 调用 `pixi shell-hook`（注入 `bin` 至 `PATH` 及 `CONDA_PREFIX` 等变量）；`proto` 将 overlay `bin` 与各工具 `bin` 写入 `PATH` 并设置 `PROTO_HOME`；`mise` 调用 `mise env --json`（注入各工具 `bin` 路径及上报变量）。

## `userSpace` {#userspace}

用户空间配置。构建严格按顺序执行：`files` → `tools` → `setup`（已加载工具激活环境）→ `overlays`。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `files` | 文件列表 | 在工具安装前写入的文件。 |
| `setup` | 步骤列表 | 按序执行的 shell 步骤。 |
| `toolManager` | `auto`、`mise` 或 `proto`；可选 | `tools` 使用的工具管理器；`auto`（或省略）采用 `mise`。此处拒绝 `proto`（请改用 `proto` overlay）。提交会根据变更的工具管理器文件（如 `mise.toml`）自动推断。 |
| `tools` | 工具名到版本的映射 | 在 `setup` 前通过 `mise`（Linux 上为 `/opt/rc/env-tools/mise`）安装：Home 环境装入 `~/.local/share/mise`，Prefix 环境装入 `<prefix>/.tools`（`/opt/rc/envs/<name>/.tools`，构建与编辑会话均将 `MISE_DATA_DIR` 指向此处）。激活由 `mise env --json` 自动推导；提交根据变更的版本/工具文件提议。 |
| `dotfiles` | 对象（`repository`、`ref`、`targetPath`、`installCommand`、`secretRef`） | 当前版本拒绝；请在 `setup` 步骤中克隆并安装 dotfiles。 |
| `maintenance` | 步骤列表 | 当前版本拒绝。 |

`files[]` 字段：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `path` | 字符串，必填 | `~/` 或 `/workspace/` 下的路径，禁止包含 `..`。 |
| `content` | 字符串 | 文件内容。 |
| `mode` | 八进制字符串，可选 | 文件权限（如 `"0600"`，默认 `"0644"`）。 |
| `overwrite` | 布尔值，可选 | 是否覆盖已有文件；默认保留已有文件。 |

构建期间，`~/` 在 Home 环境指向 home 卷，在 Prefix 环境指向构建后丢弃的临时目录；`/workspace/` 写入构建 Pod 的临时 `/workspace`，不保留至修订版本。提交提议的文件使用 `~/` 或 `/workspace/`、`overwrite: true` 与观测到的文件权限。

`setup[]` 字段：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `run` | 字符串，必填 | 以 Workspace 用户身份执行的 shell 脚本。 |
| `name` | 字符串，可选 | 构建状态与日志中的步骤名称（默认 `setup-<index>`）。 |
| `workdir` | 字符串，可选 | 工作目录：`~`、`~/...`、相对路径（相对于 home）、`/workspace/...` 或其他绝对路径（默认 home）。 |
| `timeout` | 时长，可选 | 正数 Go 时长（如 `10m`）；超时则步骤失败。 |
| `env` | [值](#values)映射 | 单步环境变量。 |
| `os` | `linux`、`windows` 或 `darwin`；可选 | 仅在匹配 OS 上运行，其余 OS 跳过。 |

构建遇首个失败步骤即终止（`rcctl env build --wait` 上报失败详情）。提交仅检测文件变更而不追踪命令历史，从不自动提议 `setup` 步骤；需通过 `rcctl env commit --edit` 添加（[捕获交互式配置](../guide/environments/capture.md)）。

## `runtime` {#runtime}

注入 shell <RcActivation>激活</RcActivation>的配置，生效顺序位于 overlay 之后、环境 `spec.pathPrepend` 与 `spec.shellHooks` 之前。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `env` | [值](#values)映射 | 按原样设置的字面量变量（不做展开）；拒绝 `secret` 类型值。 |
| `pathPrepend` | 字符串列表 | 按序前置到 `PATH` 的目录列表，按原样使用不做变量展开。 |
| `shellHook` | 字符串 | Shell 激活时执行的 POSIX shell 源码（注册为 `envspec` 钩子）；非 shell 启动的进程不会执行。 |
| `workdir` | 绝对路径 | 拒绝：Workspace 进程自行决定工作目录。 |

设置 `runtime.workdir` 或 `secret` 类型 `runtime.env` 会导致构建以 `UnsupportedRuntime` 失败、提交以 `InvalidPendingCommit` 被拒。

## 值 {#values}

用于 `system.env`、`system.layers[].env`、`userSpace.setup[].env` 与 `runtime.env`。变量名须以字母或 `_` 开头，仅包含字母、数字与 `_`。

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `type` | `literal` 或 `secret`；必填 | 值来源。 |
| `value` | 字符串，必填 | `literal` 为字面值；`secret` 为环境 `spec.buildSecretRefs` 中对应条目的 `id`。 |
| `label` | 字符串，可选 | 展示标签，构建过程不使用。 |

`secret` 值仅在步骤执行期间从引用的 <KubernetesSecret /> 读取，绝不持久化到修订版本：

```yaml
spec:
  buildSecretRefs:
    - id: pip-token
      secretName: pip
      key: token
```

引用的 `id` 不在 `spec.buildSecretRefs` 中时，步骤以 `missing required build secret` 失败。

## 环境使用的 WorkspaceEnvironment 字段 {#workspaceenvironment-fields-used-by-environments}

与 `storage` 及[自定义资源](crds/README.md)所列其他字段并列的 <RcWorkspaceEnvironment /> 环境字段：

| 字段 | 含义 |
| --- | --- |
| `image` | 编辑器 Pod 与构建 Pod 的 runner 镜像，新建 Workspace 会继承。可选；留空时取控制器针对 `spec.os` 的默认 runner 镜像。 |
| `scope` | `Home`（默认）或 `Prefix`，创建后不可变。 |
| `envSpec.configMapRef` | 存放 EnvSpec 的 ConfigMap 键；内容变更自动触发构建，由 `rcctl env build` 与 `rcctl env commit` 维护同步。 |
| `distribution.image` | Linux 上将 `system` 捕获推送至 `repository`（[见上文](#capture-system-changes-into-an-image)）。 |
| `buildSecretRefs` | 供构建步骤引用的 Secret（[值](#values)）。 |
| `pathPrepend` | 追加于推导激活内容之后的额外 `PATH` 条目。 |
| `shellHooks` | 激活时在推导内容之后 source 的内联脚本（`name`、`script`）。 |

在 <RcWorkspace /> 中通过 `spec.environments` 关联环境（每项含 `name`，且可为单个 Prefix 环境设置 `default: true`），可通过 `rcctl workspace create --env NAME --default-env NAME` 填充。

## 下一步 {#next-steps}

- [从 EnvSpec 构建环境](../guide/environments/build.md#build-an-environment-from-an-envspec)：执行 EnvSpec 构建。
- [提交如何提议 EnvSpec](../guide/environments/capture.md#how-a-commit-proposes-an-envspec)：提交自动提议机制。
- [WorkspaceEnvironment](crds/workspaces/workspace-environment.md)：完整 CRD schema。
- [EnvSpec 设计说明](../../../ai/references/envspec/INDEX.md)：schema 设计背景。
