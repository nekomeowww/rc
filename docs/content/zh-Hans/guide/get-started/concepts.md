<script setup lang="ts">
import type { ConceptGroup, ConceptMapLabels } from '../../../../.vitepress/components/concepts/types'

import ConceptMap from '../../../../.vitepress/components/concepts/ConceptMap.vue'

const labels: ConceptMapLabels = {
  total: '个概念，分为 {groups} 层',
  count: '{count} 个术语',
  onPage: '本页说明',
  reference: '参考',
  proposed: '提议中',
  close: '关闭',
  hint: '悬停、聚焦或点击任意术语即可查看说明。',
}

const groups: ConceptGroup[] = [
  {
    id: 'code',
    title: '代码',
    icon: 'i-lucide-git-fork',
    anchor: '#code-repositories-and-worktrees',
    terms: [
      {
        name: 'Repository',
        icon: 'i-lucide-database',
        summary: '父 PVC 上跟踪单个 ref 的持久化 Git 镜像；用于派生 Worktree，不直接编辑。',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository.md',
        guides: [{ text: '镜像并同步', link: '../cli/repo.md' }],
      },
      {
        name: 'RepositorySync',
        icon: 'i-lucide-refresh-cw',
        summary: '一次性同步请求，让父 PVC 与远端对齐，不影响已有 Worktree。',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository-sync.md',
        guides: [{ text: '镜像并同步', link: '../cli/repo.md' }],
      },
      {
        name: 'Worktree',
        icon: 'i-lucide-git-branch',
        summary: '经 CSI 从 Repository 克隆的独立子 PVC，含完整 Git 状态；所有权决定是否级联删除。',
        anchor: '#worktree',
        reference: '../../reference/crds/repositories/worktree.md',
        guides: [{ text: '创建 Worktree', link: '../cli/worktree.md' }],
      },
      {
        name: 'Workspace 挂载',
        icon: 'i-lucide-folder-input',
        summary: '将 /workspace 下的路径映射到可写 Worktree 或只读 Repository。',
        anchor: '#workspace-mount',
        guides: [{ text: '挂载 Worktree', link: '../cli/workspace.md#mount-worktrees' }],
      },
    ],
  },
  {
    id: 'workspaces',
    title: 'Workspace',
    icon: 'i-lucide-monitor',
    anchor: '#workspaces',
    terms: [
      {
        name: 'Workspace',
        icon: 'i-lucide-laptop',
        summary: '持久化开发机，组合 home 卷、环境、挂载、凭据与算力；暂停只删 Pod、保留存储。',
        anchor: '#workspace',
        reference: '../../reference/crds/workspaces/workspace.md',
        guides: [{ text: '创建 Workspace', link: '../cli/workspace.md' }],
      },
      {
        name: 'Workspace Pod',
        icon: 'i-lucide-box',
        summary: '运行 Workspace 的可替换 Pod；home 卷、进程记录和 Worktree 认领归 Workspace 所有。',
        anchor: '#workspace-pod',
      },
      {
        name: 'Runner 镜像',
        icon: 'i-lucide-layers',
        summary: '提供 shell、Git 和基础工具的容器镜像；Linux 下自动注入 rc-kube。',
        anchor: '#runner-image',
        guides: [{ text: '运维', link: '../operate/README.md' }],
      },
      {
        name: '临时 Workspace',
        icon: 'i-lucide-timer',
        summary: '无 --name 执行 rcctl run 创建；进程退出后连同其创建的 Worktree 自动删除。',
        anchor: '#temporary-workspace',
        guides: [{ text: '生命周期', link: '../cli/workspace.md#lifetimes-and-auto-suspension' }],
      },
      {
        name: 'WorkspaceWarmPool',
        icon: 'i-lucide-flame',
        summary: '预启动的 Linux Workspace Pod 与 home PVC 池，供新 Workspace 认领跳过冷启动。',
        anchor: '#workspacewarmpool',
        reference: '../../reference/crds/workspaces/workspace-warm-pool.md',
        guides: [{ text: '预热池', link: '../operate/warm-pools.md' }],
      },
    ],
  },
  {
    id: 'environments',
    title: '环境',
    icon: 'i-lucide-package',
    anchor: '#environments',
    terms: [
      {
        name: 'WorkspaceEnvironment',
        icon: 'i-lucide-package-open',
        summary: '由 EnvSpec 定义的可复用版本化环境，封装工具、dotfiles 与语言运行时。',
        anchor: '#workspaceenvironment',
        reference: '../../reference/crds/workspaces/workspace-environment.md',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'EnvSpec',
        icon: 'i-lucide-file-code',
        summary: '声明环境的 YAML 唯一事实来源：软件包、工具链、文件、安装步骤与环境变量。',
        anchor: '#envspec',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Home 环境',
        icon: 'i-lucide-house',
        summary: '决定 runner 镜像与初始 home 内容；每 Workspace 至多一个且始终激活。',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Prefix 环境',
        icon: 'i-lucide-folder-tree',
        summary: '只读挂载于 /opt/rc/envs/<name>；可挂载多个并按 shell 切换激活。',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Revision',
        icon: 'i-lucide-git-commit-horizontal',
        summary: '不可变环境快照（EnvSpec、Activation、缓存卷），由 Workspace 启动时锁定。',
        anchor: '#revision',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Draft',
        icon: 'i-lucide-pencil',
        summary: 'rcctl env edit 打开的隔离可编辑副本，提交前不影响任何 Workspace。',
        anchor: '#draft',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Build',
        icon: 'i-lucide-hammer',
        summary: '在构建 Pod 空白存储上执行 EnvSpec，产出下一个 Revision（rcctl env build）。',
        anchor: '#build',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Commit',
        icon: 'i-lucide-git-commit-vertical',
        summary: '将 Draft 发布为新 Revision（rcctl env commit），并据改动生成建议 EnvSpec。',
        anchor: '#commit',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
      {
        name: 'Activation',
        icon: 'i-lucide-zap',
        summary: '环境激活时注入 shell 的 PATH、环境变量与钩子。',
        anchor: '#activation',
        guides: [{ text: '环境', link: '../environments/README.md' }],
      },
    ],
  },
  {
    id: 'credentials',
    title: '凭据',
    icon: 'i-lucide-key-round',
    anchor: '#credentials',
    terms: [
      {
        name: 'Credential',
        icon: 'i-lucide-key',
        summary: '关联同命名空间 Secret 的按需 Git 或进程凭据，经 --credential 显式选择。',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/credential.md',
        guides: [{ text: '凭据', link: '../operate/security/credentials.md' }],
      },
      {
        name: 'AgentCredential',
        icon: 'i-lucide-bot',
        summary: '编码 Agent 的按需凭据文件（如 Codex auth.json），经 --agent-credential 选择。',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/agent-credential.md',
        guides: [{ text: '凭据', link: '../operate/security/credentials.md' }],
      },
    ],
  },
  {
    id: 'processes',
    title: '进程',
    icon: 'i-lucide-terminal',
    anchor: '#processes',
    terms: [
      {
        name: '托管程序（rc-kube）',
        icon: 'i-lucide-cpu',
        summary: 'Pod 内守护进程，负责托管进程、记录输出、常驻服务与 Pod 侧 datad，断连不中断。',
        anchor: '#supervisor-rc-kube',
        guides: [{ text: '管理进程', link: '../cli/ps.md#manage-processes' }],
      },
      {
        name: 'WorkspaceExec',
        icon: 'i-lucide-square-terminal',
        summary: 'rcctl exec 或 rcctl run 创建的至多执行一次命令，结束 10 分钟后自动清理。',
        anchor: '#workspaceexec',
        reference: '../../reference/crds/workspaces/workspace-exec.md',
        guides: [{ text: '管理进程', link: '../cli/ps.md#manage-processes' }],
      },
    ],
  },
  {
    id: 'datad',
    title: 'datad',
    icon: 'i-lucide-network',
    anchor: '#datad',
    terms: [
      {
        name: 'datad',
        icon: 'i-lucide-plug',
        summary: '面向非 K8s 客户端的沙箱数据平面（Gateway + Pod 内 envd/execd/SSH），经 spec.dataPlane.enabled 开启。',
        anchor: '#datad',
        guides: [{ text: '连接到 Workspace', link: '../connect/README.md' }],
      },
      {
        name: 'Sandbox Gateway',
        icon: 'i-lucide-shield-check',
        summary: 'datad 入口（rc-data-plane-gateway），校验令牌或 SSH 密钥后经 mTLS 转发至 Pod。',
        anchor: '#datad',
        guides: [{ text: '网关与 mTLS', link: '../operate/security/sandbox-gateway.md' }],
      },
    ],
  },
  {
    id: 'devices',
    title: '设备',
    icon: 'i-lucide-smartphone',
    anchor: '#devices',
    terms: [
      {
        name: 'DeviceDefinition',
        icon: 'i-lucide-clipboard-list',
        summary: '集群级设备目录条目，定义平台、驱动、只读资产与端点。',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-definition.md',
      },
      {
        name: 'Device',
        icon: 'i-lucide-tablet-smartphone',
        summary: '独立 Pod 中的实验性设备实例，供同命名空间 Workspace 挂载。',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device.md',
      },
      {
        name: 'DeviceWarmPool',
        icon: 'i-lucide-thermometer',
        summary: '预启动（可选暂停）的 Device Pod 池，供新 Device 认领跳过冷启动。',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-warm-pool.md',
      },
    ],
  },
]
</script>

# 概念

rc 中的一切都是 <Kubernetes /> <KubernetesCRD>自定义资源</KubernetesCRD>，可用 <Rcctl />、<KubernetesKubectl /> 或任意 Kubernetes 客户端操作。日常使用只需掌握前四层核心概念：

- **代码**：持久化 <TechGit /> 镜像（<RcRepository />）与快速、隔离的工作副本（<RcWorktree />）
- **Workspace**：持久化 <RcWorkspace />，底层 <KubernetesPod /> 可替换
- **环境**：可复用、版本化的工具链与 dotfiles（<RcWorkspaceEnvironment />）
- **凭据**：按需投射的 <KubernetesSecret />（<RcCredential />、<RcAgentCredential />），默认不注入

进程托管（<RcKube />）、预热池（<RcWorkspaceWarmPool />）、沙箱数据平面（<RcDatad />）与实验性 <RcDevice>Device</RcDevice> 等平台及底层主题集中在页面后半部分，需要时再查阅即可。

<ConceptMap :groups="groups" :labels="labels" />

## 资源一览 {#resources-at-a-glance}

| 资源 | API 组 | 常见创建方式 | 层级 |
| --- | --- | --- | --- |
| [Repository](../../reference/crds/repositories/repository.md) | `repositories` | `rcctl repo clone` | 日常使用 |
| [RepositorySync](../../reference/crds/repositories/repository-sync.md) | `repositories` | `rcctl repo sync` | 日常使用 |
| [Worktree](../../reference/crds/repositories/worktree.md) | `repositories` | `rcctl worktree add` | 日常使用 |
| [Workspace](../../reference/crds/workspaces/workspace.md) | `workspaces` | `rcctl workspace create`、`rcctl run` | 日常使用 |
| [WorkspaceEnvironment](../../reference/crds/workspaces/workspace-environment.md) | `workspaces` | `rcctl env create` | 日常使用 |
| [Credential](../../reference/crds/configs/credential.md) | `configs` | `rcctl credentials import` | 日常使用 |
| [AgentCredential](../../reference/crds/configs/agent-credential.md) | `configs` | `rcctl credentials import --type agent` | 日常使用 |
| [WorkspaceExec](../../reference/crds/workspaces/workspace-exec.md) | `workspaces` | `rcctl exec`、`rcctl run` | 底层 |
| [WorkspaceWarmPool](../../reference/crds/workspaces/workspace-warm-pool.md) | `workspaces` | `kubectl apply` | 平台 |

所有 API 组以 `.rc.ayaka.io` 结尾（如 `workspaces.rc.ayaka.io`）。16 种 <KubernetesCRD>CRD</KubernetesCRD> 中的其余 7 种——[RepositoryExec](../../reference/crds/repositories/repository-exec.md)、[WorktreeExec](../../reference/crds/repositories/worktree-exec.md)、[Actor](../../reference/crds/workspaces/actor.md)、[RuntimeDefinition](../../reference/crds/configs/runtime-definition.md) 及[设备](#devices)——见[自定义资源](../../reference/crds/README.md)。

## 代码：Repository 与 Worktree {#code-repositories-and-worktrees}

rc 在父 <KubernetesPVC /> 上维护一份 <TechGit /> 远端镜像，再经 <KubernetesCSIVolumeClone /> 派生出可写副本：新分支秒级就绪、无需反复从远端拉取，且并发分支与 Agent 互不干扰。

```mermaid
flowchart TB
  remote["Git 远端"] -- "clone、sync" --> repo["Repository<br/>父 PVC"]
  repo -- "CSI 卷克隆" --> wt1["Worktree<br/>子 PVC"]
  repo -- "CSI 卷克隆" --> wt2["Worktree<br/>子 PVC"]
  wt1 -- "可写挂载" --> ws["Workspace<br/>/workspace/..."]
  repo -. "只读挂载" .-> ws
  class remote external
  class repo repo
  class wt1,wt2 worktree
  class ws workspace
```

### Repository {#repository}

每个 <RcRepository /> 都是存放在父 PersistentVolumeClaim（<KubernetesPVC />）上的 <TechGit /> 远端镜像。不直接编辑，用于派生 <RcWorktree /> 或只读挂载。

- **跟踪 ref**：单个完整 <RcGitRef />、提交 SHA，留空则跟踪远端默认分支。
- **同步（<RcRepositorySync />）**：`rcctl repo sync` 发起一次性同步，与远端及目标 ref 对齐。
- **隔离性**：同步覆盖父 PVC 的本地改动，不触碰已有 Worktree。

### Worktree {#worktree}

每个 <RcWorktree /> 都是经 <KubernetesCSIVolumeClone /> 自 <RcRepository /> 生成的独立子 <KubernetesPVC />，克隆后检出目标分支或 ref。

- **完整 Git 隔离**：独立分支、reflog、stash 和工作文件，与父 PVC 及其他 Worktree 隔离。
- **独立**（`rcctl worktree add`）：删除挂载它的 <RcWorkspace /> 不会影响它。
- **归属 Workspace**（如 `rcctl run --repo`）：随所属 Workspace 级联删除。
- **变更所有权**：`rcctl worktree detach` 转为独立；`rcctl worktree adopt` 绑定到 Workspace。

### Workspace 挂载 {#workspace-mount}

通过 <RcWorkspaceMount /> 将可写 <RcWorktree /> 或只读 <RcRepository /> 映射到 `/workspace` 下，单个 <RcWorkspace /> 支持同时挂载多个。

见 [Repository](../cli/repo.md) 和 [Worktree](../cli/worktree.md)。

## Workspace {#workspaces}

### Workspace {#workspace}

每个 <RcWorkspace /> 将开发会话要素组合在单个资源中：

- **home 卷**：可写 <KubernetesPVC />（默认 <RcRunnerImage /> 中位于 `/home/agent`）
- **环境**：至多一个 <RcHomeEnvironment />，任意数量 <RcPrefixEnvironment />
- **挂载**：`/workspace` 下的 <RcWorktree /> 与 <RcRepository />
- **凭据**：显式选择的 <KubernetesSecret />
- **算力**：并发进程共享的 CPU、内存及可选 GPU

状态：

- **运行**：由活跃 <RcWorkspacePod /> 承载。
- **暂停**：删除 <KubernetesPod />、保留存储（`rcctl workspace stop`、`idleTimeout` 或 `maxRunDuration` 触发）；重启时用新 Pod 挂回原存储与挂载。

### Workspace Pod {#workspace-pod}

承载运行中 <RcWorkspace /> 的临时、可替换 <KubernetesPod />（即 <RcWorkspacePod />）。home <KubernetesPVC />、进程记录和 <RcWorktree /> 认领归 Workspace 所有。

### Runner 镜像 {#runner-image}

提供 shell、<TechGit />、根证书、系统库和基础工具的 <RcRunnerImage />：

- **默认镜像**：`ghcr.io/nekomeowww/rc/runner`
- **<TechLinux /> 自动注入**：启动时自动注入 <RcKube />，常见镜像无需改造

### 临时 Workspace {#temporary-workspace}

不带 `--name` 执行 `rcctl run` 会创建 <RcTemporaryWorkspace />。所有进程退出后不久连同其创建的 <RcWorktree /> 自动删除；具名 <RcWorkspace /> 保留至手动删除。

见 [Workspace](../cli/workspace.md) 和[运维](../operate/README.md)。

## 环境 {#environments}

将工具链、dotfiles 和运行时打包一次，通过不可变 <RcEnvironmentRevision /> 跨 <RcWorkspace /> 共享，无需每次重打镜像。

```mermaid
flowchart LR
  spec["EnvSpec"] -- "Build" --> rev["Revision"]
  draft["Draft"] -- "Commit" --> rev
  rev -- "被固定到" --> ws["Workspace"]
  ws -- "shell 启动" --> act["Activation"]
  class spec,draft,rev,act env
  class ws workspace
```

### WorkspaceEnvironment {#workspaceenvironment}

每个 <RcWorkspaceEnvironment /> 管理单个可复用环境，绑定 <RcEnvSpec />、作用域（`Home` 或 `Prefix`）及缓存卷配置。多 <RcWorkspace /> 可共享，启动时各自获得副本。

### EnvSpec {#envspec}

声明环境的 YAML 文件 <RcEnvSpec />（类似 Dockerfile）：

- **声明内容**：系统软件包、工具链、home 文件、初始化步骤、环境变量与 `PATH`
- **唯一事实来源**：所有缓存卷和产物均可据此重建

### Home 与 Prefix 环境 {#home-and-prefix-environments}

创建时二选一指定作用域：

- **<RcHomeEnvironment />**：决定 <RcRunnerImage /> 与初始 home 内容；每 <RcWorkspace /> 至多一个、始终激活，复制为独立可写 home 卷。
- **<RcPrefixEnvironment />**：安装于 `/opt/rc/envs/<name>` 并只读挂载；可挂载多个，按 shell 激活。

常见组合：一个 Home 环境放个人 dotfiles，每种语言工具链各建一个 Prefix 环境。

### Revision {#revision}

每个 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 是不可变编号快照，包含 <RcEnvSpec />、<RcActivation />、缓存卷及可选镜像。每次 Build 或 Commit 递增编号；<RcWorkspace /> 锁定启动时的 Revision，不受后续更新影响。

### Build {#build}

执行 `rcctl env build` 会触发一次 <RcEnvironmentBuild>Build</RcEnvironmentBuild>，在构建 <KubernetesPod /> 空白存储上执行 <RcEnvSpec />，产出下一个 Revision。

### Draft {#draft}

执行 `rcctl env edit` 会打开隔离可编辑副本 <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 并提供交互式 shell；提交前不影响任何 <RcWorkspace />。

### Commit {#commit}

执行 `rcctl env commit` 会执行 <RcEnvironmentCommit>Commit</RcEnvironmentCommit>，将 Draft 发布为新 Revision，并据改动文件生成建议 <RcEnvSpec /> 供审阅。

### Activation {#activation}

环境 <RcActivation /> 在激活时向 shell 注入 `PATH` 前缀、环境变量和钩子（生成 Revision 时计算）：

- **自动激活**：<RcHomeEnvironment /> 与默认 <RcPrefixEnvironment /> 在每个 shell 自动生效。
- **按 shell 切换**：用 <RcEnva />（`enva shell <name>` 或 `enva run <name>`）切换 Prefix 环境。

见[环境](../environments/README.md)、[创建与构建](../environments/build.md)和[交互式配置](../environments/capture.md)。

## 凭据 {#credentials}

让 <RcRepository /> 和进程安全访问私有 <TechGit /> 远端、API 和编码 Agent，不把密钥写进镜像或 <RcEnvSpec />。

| 资源 | 用途 | 支持类型 |
| --- | --- | --- |
| [Credential](../../reference/crds/configs/credential.md) | Git 远端与进程 | `SSHPrivateKey`、`HTTPBasicAuth`、`HTTPBearerToken`、`HTTPHeaders`、`Process`（向选定进程投射文件与环境变量） |
| [AgentCredential](../../reference/crds/configs/agent-credential.md) | 编码 Agent | 每种 Agent 对应一份凭据文件（目前支持 `codex`） |

- **同命名空间 <KubernetesSecret />**：每个凭据引用同 <KubernetesNamespace /> 下的 <KubernetesSecret />。
- **按需注入**：仅在显式选择时注入（<RcCredential /> 用 `--credential`，<RcAgentCredential /> 用 `--agent-credential`，适用于 `rcctl workspace create`、`rcctl run`、`rcctl exec`）。

见[导入凭据](../cli/credentials.md)和[凭据](../operate/security/credentials.md)。

---

> [!NOTE]
> **平台、集成与底层概念** —— 以下章节介绍进程托管、预热池、沙箱数据平面与实验性设备等平台侧或底层能力。日常开发初次阅读可先跳过，需要运维集群或接入外部 SDK 时再回来查阅。

## 进程 {#processes}

与 <KubernetesKubectl>kubectl exec</KubernetesKubectl> 不同，rc 中的进程不随客户端断连而终止。

### 托管程序（`rc-kube`） {#supervisor-rc-kube}

运行在每个 <RcWorkspacePod /> 内的守护进程 <RcKube />：

- **持有进程**：启动并监控命令，断连后继续运行
- **输出记录**：保存 transcript，支持 `rcctl attach` 重连与 `rcctl logs` 查看
- **服务与 `datad`**：运行常驻服务并提供 Pod 侧 <RcDatad />

### WorkspaceExec {#workspaceexec}

每个 <RcWorkspaceExec /> 表示在 <RcWorkspace /> 或 <RcEnvironmentDraft /> 中至多运行一次的单条命令：

- **按命令创建**：每次 `rcctl exec` / `rcctl run` 创建一个（支持伪终端、交互附着或后台运行）
- **资源清理**：进程结束 10 分钟后自动删除
- **记录保留**：底层记录与输出由 <RcKube /> 按 `spec.executionRetention` 保留更久

见[管理进程](../cli/ps.md#manage-processes)。

## WorkspaceWarmPool {#workspacewarmpool}

通过 <RcWorkspaceWarmPool /> 维护预启动的 <TechLinux /> <RcWorkspacePod /> 和 home <KubernetesPVC />，供新 Workspace 认领跳过冷启动；池空时自动回退冷启动。

见[预热池](../operate/warm-pools.md)。

## 沙箱数据平面（`datad`） {#datad}

面向不走 <Kubernetes /> API 的客户端（<TechE2B /> SDK、<TechOpenSandbox /> SDK、标准 <TechSSH />）的专用数据平面 <RcDatad />：

- **<RcSandboxGateway />（`rc-data-plane-gateway`）**：部署在控制器管理器旁的公共入口；校验访问令牌或 <TechSSH /> 密钥后经 mTLS 转发至目标 Pod。
- **Pod 内服务（<RcKube />）**：在 <RcWorkspacePod /> 内处理协议；默认关闭，经 `spec.dataPlane.enabled` 按 Workspace 开启。

| 端点 | 端口 | 协议 |
| --- | --- | --- |
| `envd` | `49983` | E2B `envd`（HTTP、ConnectRPC、WebSocket） |
| `execd` | `44772` | OpenSandbox `execd`（HTTP、WebSocket） |
| SSH | `2222` | OpenSSH |

```mermaid
flowchart LR
  client["客户端<br/>SDK 或 SSH"] -- "访问令牌或 SSH 密钥" --> gw["rc-data-plane-gateway"]
  gw -- "mTLS" --> kube["rc-kube<br/>envd、execd、SSH"]
  subgraph pod["Workspace Pod"]
    kube
  end
  class client client
  class gw gateway
  class kube workspace
```

见[连接到 Workspace](../connect/README.md)和[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)。

## 设备 {#devices}

**实验性**功能（`v1alpha1`，`devices.rc.ayaka.io`），在独立 <KubernetesPod /> 中运行受管 <RcDevice>Device</RcDevice> 实例（如移动模拟器）供 <RcWorkspace /> 连接：

- **当前支持**：通过 `x86Sim` 运行 iOS 模拟器（无 root <TechX86sim />，无需 <TechKVM />）。
- **提议中**：<TechAndroid /> 模拟器、QEMU <TechLinux /> 虚拟机与 <TechRaspberryPi /> 目标（API 接受驱动配置，暂未实现运行）。

| 资源 | 说明 |
| --- | --- |
| [DeviceDefinition](../../reference/crds/devices/device-definition.md) | 集群级目录条目：定义平台、驱动、只读资产与端点。 |
| [Device](../../reference/crds/devices/device.md) | 独立 Pod 中的设备实例，同命名空间 Workspace 可挂载。 |
| [DeviceWarmPool](../../reference/crds/devices/device-warm-pool.md) | 预启动（可选暂停）的 Device Pod 池，供新 Device 认领跳过冷启动。 |

见 [Device](../deploy/targets/devices.md#devices) 和[设备运行时设计](../../../../design/device-runtime.md)。

## 下一步 {#next-steps}

- [快速开始](quick-start.md)：几条命令串起 Repository、Worktree 和 Workspace。
- [命令行界面](../cli/README.md)：各资源的 `rcctl` 命令参考。
- [环境](../environments/README.md)：构建、编辑和共享可复用环境。
- [术语与概念](../../../../TERMS_AND_CONCEPTS.md)：完整的贡献者词汇表。
