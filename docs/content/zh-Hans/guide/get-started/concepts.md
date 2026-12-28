<script setup lang="ts">
import type { ConceptGroup, ConceptMapLabels } from '../../../../.vitepress/components/concepts/types'

import ConceptMap from '../../../../.vitepress/components/concepts/ConceptMap.vue'

const labels: ConceptMapLabels = {
  total: '个术语，分为 {groups} 组',
  count: '{count} 个术语',
  onPage: '本页说明',
  reference: '参考',
  proposed: '提议中',
  close: '关闭',
  hint: '把指针悬停在术语上、用键盘聚焦或轻点它，即可查看它如何工作。',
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
        summary: 'Git 远端的一个有名称的镜像，存放在父 PVC 上，跟踪一个 Git ref。你不直接在其中工作，而是从它创建 Worktree。',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository.md',
        guides: [{ text: '镜像并同步', link: '../cli/repo.md' }],
      },
      {
        name: 'Repository 同步',
        icon: 'i-lucide-refresh-cw',
        summary: '一次性请求，让父 PVC 重新与远端及所跟踪的 ref 保持一致。它会覆盖父 PVC 中的本地修改，但从不触碰已有的 Worktree。',
        anchor: '#repository',
        reference: '../../reference/crds/repositories/repository-sync.md',
        guides: [{ text: '镜像并同步', link: '../cli/repo.md' }],
      },
      {
        name: 'Worktree',
        icon: 'i-lucide-git-branch',
        summary: '通过 CSI 卷克隆从父 PVC 克隆出的独立子 PVC，拥有自己完整的 Git 仓库。所有权决定它是否随 Workspace 一起删除。',
        anchor: '#worktree',
        reference: '../../reference/crds/repositories/worktree.md',
        guides: [{ text: '创建 Worktree', link: '../cli/worktree.md' }],
      },
      {
        name: 'Workspace 挂载',
        icon: 'i-lucide-folder-input',
        summary: '把 Workspace 中 /workspace 下的某个路径连接到一个可写的 Worktree，或一个只读的 Repository。',
        anchor: '#workspace-mount',
        guides: [{ text: '挂载 Worktree', link: '../cli/workspace.md#mount-worktrees' }],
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
        summary: '引用同一命名空间中某个 Secret 的 Git 或进程凭据。只有你选择它时（例如使用 --credential），进程才会获得它。',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/credential.md',
        guides: [{ text: '凭据', link: '../operate/security/credentials.md' }],
      },
      {
        name: 'AgentCredential',
        icon: 'i-lucide-bot',
        summary: '一个编码 Agent 的凭据文件，例如 Codex 的 auth.json。用 --agent-credential 选择它。',
        anchor: '#credentials',
        reference: '../../reference/crds/configs/agent-credential.md',
        guides: [{ text: '凭据', link: '../operate/security/credentials.md' }],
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
        summary: '一台有名称、持久化的开发机：home 卷、环境、挂载、凭据和计算资源。暂停它会删除 Pod，但保留存储。',
        anchor: '#workspace',
        reference: '../../reference/crds/workspaces/workspace.md',
        guides: [{ text: '创建 Workspace', link: '../cli/workspace.md' }],
      },
      {
        name: 'Workspace Pod',
        icon: 'i-lucide-box',
        summary: '运行 Workspace 的 Kubernetes Pod。它可以被替换：拥有 home、进程记录和 Worktree 认领的是 Workspace，而不是 Pod。',
        anchor: '#workspace-pod',
      },
      {
        name: 'Runner 镜像',
        icon: 'i-lucide-layers',
        summary: 'Workspace Pod 的容器镜像，包含 shell、Git 和常用工具。在 Linux 上控制器会注入 rc-kube，所以大多数镜像都可以用作 runner 镜像。',
        anchor: '#runner-image',
        guides: [{ text: '运维', link: '../operate/README.md' }],
      },
      {
        name: '临时 Workspace',
        icon: 'i-lucide-timer',
        summary: '不带 --name 的 rcctl run 会创建它。在它的所有进程退出后不久，rc 会删除它以及它创建的 Worktree。',
        anchor: '#temporary-workspace',
        guides: [{ text: '生命周期', link: '../cli/workspace.md#lifetimes-and-auto-suspension' }],
      },
      {
        name: 'WorkspaceWarmPool',
        icon: 'i-lucide-flame',
        summary: '预先启动 Linux Workspace Pod 和 home PVC。指定该池的新 Workspace 会认领其中一个；池为空时退回冷启动。',
        anchor: '#workspacewarmpool',
        reference: '../../reference/crds/workspaces/workspace-warm-pool.md',
        guides: [{ text: '预热池', link: '../operate/warm-pools.md' }],
      },
    ],
  },
  {
    id: '../environments',
    title: '环境',
    icon: 'i-lucide-package',
    anchor: '#environments',
    terms: [
      {
        name: 'WorkspaceEnvironment',
        icon: 'i-lucide-package-open',
        summary: 'Workspace 启动时所基于的可复用、带版本的配置：工具、dotfiles 和语言运行时。它由一份 EnvSpec 定义。',
        anchor: '#workspaceenvironment',
        reference: '../../reference/crds/workspaces/workspace-environment.md',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'EnvSpec',
        icon: 'i-lucide-file-code',
        summary: '描述环境的 YAML 文件：软件包、工具链、文件、配置步骤和 shell 变量。它是唯一的事实来源，其他一切都可以从它重新构建。',
        anchor: '#envspec',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Home 环境',
        icon: 'i-lucide-house',
        summary: '作用域为 Home 的环境，提供 runner 镜像和 home 的初始内容。一个 Workspace 至多有一个，并且它始终处于激活状态。',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Prefix 环境',
        icon: 'i-lucide-folder-tree',
        summary: '作用域为 Prefix 的环境，放在 /opt/rc/envs/<name> 下并以只读方式挂载。一个 Workspace 可以挂载多个，并在每个 shell 中激活其中一个。',
        anchor: '#home-and-prefix-environments',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Revision（修订版本）',
        icon: 'i-lucide-git-commit-horizontal',
        summary: '环境的一个已提交状态：EnvSpec、Activation 和一个缓存卷。每个 Workspace 都固定在它启动时所用的 Revision 上。',
        anchor: '#revision',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Draft（草稿）',
        icon: 'i-lucide-pencil',
        summary: '环境的可编辑副本，用 rcctl env edit 打开。在你提交之前，修改不会影响新的 Workspace。',
        anchor: '#draft',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Build（构建）',
        icon: 'i-lucide-hammer',
        summary: '在空白存储上运行 EnvSpec，生成一个新 Revision（rcctl env build）。',
        anchor: '#build',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Commit（提交）',
        icon: 'i-lucide-git-commit-vertical',
        summary: '把 Draft 提升为下一个 Revision（rcctl env commit），并根据你修改的文件提议一份 EnvSpec。',
        anchor: '#commit',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
      },
      {
        name: 'Activation（激活）',
        icon: 'i-lucide-zap',
        summary: 'shell 从一个激活的环境中获得的内容：变量、PATH 条目和 shell 钩子。',
        anchor: '#activation',
        guides: [{ text: 'Workspace 环境', link: '../environments/README.md' }],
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
        summary: '运行在每个 Workspace Pod 中。它启动并托管进程、保存输出记录，并提供 datad 在 Pod 内的服务。断开连接后，进程会继续运行。',
        anchor: '#supervisor-rc-kube',
        guides: [{ text: '管理进程', link: '../cli/ps.md#manage-processes' }],
      },
      {
        name: 'WorkspaceExec',
        icon: 'i-lucide-square-terminal',
        summary: 'rc 在 Workspace 或环境 Draft 中至多运行一次的一条命令。rcctl exec 和 rcctl run 为每条命令创建一个；进程结束 10 分钟后它会被删除。',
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
        summary: 'rc 专用的沙箱数据平面：Sandbox Gateway，加上 rc-kube 在 Workspace Pod 中运行的 envd、execd 和 SSH 服务器，供不使用 Kubernetes API 的客户端访问。用 spec.dataPlane.enabled 开启。',
        anchor: '#datad',
        guides: [{ text: '连接到 Workspace', link: '../connect/README.md' }],
      },
      {
        name: 'Sandbox Gateway',
        icon: 'i-lucide-shield-check',
        summary: 'datad 的公共入口（rc-data-plane-gateway）。它校验每个 Workspace 的访问令牌或 SSH 密钥，再通过 mTLS 把请求转发到 Pod。',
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
        summary: '集群级的目录条目，描述一种受支持的虚拟或物理设备：平台、驱动、资产和端点。',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-definition.md',
      },
      {
        name: 'Device',
        icon: 'i-lucide-tablet-smartphone',
        summary: '从 DeviceDefinition 创建、在自己的 Pod 中运行的设备实例。同一命名空间中的 Workspace 可以连接到它。',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device.md',
      },
      {
        name: 'DeviceWarmPool',
        icon: 'i-lucide-thermometer',
        summary: '为某个 DeviceDefinition 预先启动、可选暂停的 Device Pod。新的 Device 可以认领其中一个，跳过冷启动。',
        anchor: '#devices',
        reference: '../../reference/crds/devices/device-warm-pool.md',
      },
    ],
  },
]
</script>

# 概念

本页定义使用 rc 时会遇到的资源和术语。

每个 rc 对象都是 <Kubernetes /> <KubernetesCRD>自定义资源</KubernetesCRD>，所以你可以用 `rcctl`、`kubectl` 或任何 Kubernetes 客户端读取和修改它。这里的术语与 `rcctl` 输出、CRD 字段以及本文档其他部分使用的术语一致。每个资源的完整字段列表见[自定义资源](../../reference/crds/README.md)。

<ConceptMap :groups="groups" :labels="labels" />

## 资源一览 {#resources-at-a-glance}

每个资源名称都链接到它自动生成的参考页。每种资源是什么、由哪篇指南讲解，见上方的概念图和下面各节。

| 资源 | API 组 | 通常的创建方式 |
| --- | --- | --- |
| [Repository](../../reference/crds/repositories/repository.md) | `repositories` | `rcctl repo clone` |
| [RepositorySync](../../reference/crds/repositories/repository-sync.md) | `repositories` | `rcctl repo sync` |
| [Worktree](../../reference/crds/repositories/worktree.md) | `repositories` | `rcctl worktree add` |
| [Credential](../../reference/crds/configs/credential.md) | `configs` | `rcctl credentials import` |
| [AgentCredential](../../reference/crds/configs/agent-credential.md) | `configs` | `rcctl credentials import --type agent` |
| [WorkspaceEnvironment](../../reference/crds/workspaces/workspace-environment.md) | `workspaces` | `rcctl env create` |
| [Workspace](../../reference/crds/workspaces/workspace.md) | `workspaces` | `rcctl workspace create`、`rcctl run` |
| [WorkspaceExec](../../reference/crds/workspaces/workspace-exec.md) | `workspaces` | `rcctl exec`、`rcctl run` |
| [WorkspaceWarmPool](../../reference/crds/workspaces/workspace-warm-pool.md) | `workspaces` | `kubectl apply` |

每个 API 组都以 `.rc.ayaka.io` 结尾（例如 `workspaces.rc.ayaka.io`）。rc 共定义 16 种资源。其余的资源，例如 [RepositoryExec](../../reference/crds/repositories/repository-exec.md)、[WorktreeExec](../../reference/crds/repositories/worktree-exec.md)、[Actor](../../reference/crds/workspaces/actor.md)、[RuntimeDefinition](../../reference/crds/configs/runtime-definition.md)，以及[设备](#devices)类资源，都列在[自定义资源](../../reference/crds/README.md)中。

## 代码：Repository 与 Worktree {#code-repositories-and-worktrees}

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

Repository（仓库）是一个有名称、持久化的 <TechGit /> 远端镜像。rc 把它存放在一个称为父 PVC 的 <KubernetesPVC /> 上。你不会直接在 <RcRepository /> 中工作，而是从它创建 <RcWorktree />。

Repository 跟踪一个 <RcGitRef />：一个完整的 ref 或提交；不设置时，跟踪远端的默认分支。**<RcRepositorySync>Repository 同步</RcRepositorySync>**（`rcctl repo sync`）会让父 PVC 重新与远端及该 ref 保持一致。它会覆盖父 PVC 中的本地修改，但从不触碰已有的 Worktree。

### Worktree {#worktree}

Worktree（工作树）是一个独立的子 PVC，通过 <KubernetesCSIVolumeClone>CSI 卷克隆</KubernetesCSIVolumeClone>从 Repository 的父 PVC 克隆而来。rc 在克隆中检出所请求的分支或 ref。Worktree 拥有自己完整的 Git 仓库：它的分支、reflog、stash 和文件都不依赖于父 PVC 或其他 Worktree。

所有权决定 Worktree 何时被删除：

- 用 `rcctl worktree add` 添加的 Worktree 是独立的。删除挂载它的 <RcWorkspace /> 不会删除它。
- Workspace 为自己创建的 Worktree（例如通过 `rcctl run --repo`）归该 Workspace 所有，会随它一起删除。`rcctl worktree detach` 让它变为独立的；`rcctl worktree adopt` 则让一个独立的 Worktree 随某个 Workspace 级联删除。

### Workspace 挂载 {#workspace-mount}

Workspace 挂载（<RcWorkspaceMount>Workspace mount</RcWorkspaceMount>）把 Workspace 中 `/workspace` 下的某个路径连接到一个可写的 Worktree，或一个只读的 Repository。

## 凭据 {#credentials}

凭据让 <RcRepository /> 和进程能够访问私有系统。每个凭据都引用同一<KubernetesNamespace>命名空间</KubernetesNamespace>中的一个 <KubernetesSecret />。

| 类别 | 用途 | 类型 |
| --- | --- | --- |
| <RcCredential /> | <TechGit /> 远端和进程 | `SSHPrivateKey`、`HTTPBasicAuth`、`HTTPBearerToken`、`HTTPHeaders` 和 `Process`（一个文件和一组变量，投射到选定的进程中） |
| <RcAgentCredential /> | 编码 Agent | 每种 Agent 类型一个凭据文件。目前支持的 Agent 类型是 `codex`。 |

只有在你选择某个凭据时，进程才会获得它，例如在 `rcctl workspace create`、`run` 或 `exec` 上使用 `--credential` 或 `--agent-credential`。见[导入凭据](../cli/credentials.md)和[凭据](../operate/security/credentials.md)。

## Workspace {#workspaces}

### Workspace {#workspace}

Workspace（工作区）是一台有名称、持久化的开发机。它包含：

- 一个可写的 home 卷（在 rc <RcRunnerImage>runner 镜像</RcRunnerImage>中为 `/home/agent`）；
- 至多一个 <RcHomeEnvironment />，以及任意数量的 <RcPrefixEnvironment />；
- Worktree 和 <RcRepository /> 的 Workspace 挂载；
- 凭据；以及
- 供任意数量并发进程使用的计算资源（CPU、内存，以及可选的 GPU）。

Workspace 要么处于运行状态，要么处于暂停状态。暂停 Workspace（`rcctl workspace stop`，或在达到 `idleTimeout` 或 `maxRunDuration` 后自动暂停）会删除它的 <KubernetesPod />，但保留存储。再次启动时，会创建一个新的 Pod，带有相同的 home 和挂载。

### Workspace Pod {#workspace-pod}

Workspace Pod 是运行 <RcWorkspace /> 的 <Kubernetes /> Pod。它可以被替换：拥有 home、进程记录和 Worktree 认领的是 Workspace，而不是它的 Pod。

### Runner 镜像 {#runner-image}

Runner 镜像是 <RcWorkspacePod /> 的容器镜像。它包含 shell、<TechGit />、证书、系统库和常用工具。rc 在 `ghcr.io/nekomeowww/rc/runner` 发布了一个默认 runner。在 <TechLinux /> 上，<RcManager>控制器</RcManager>会把 `rc-kube` 注入 Pod，所以大多数镜像都可以用作 runner 镜像。自定义镜像的要求见[运维](../operate/README.md)。

### 临时 Workspace {#temporary-workspace}

不带 `--name` 的 `rcctl run` 会创建一个<RcTemporaryWorkspace>临时 Workspace</RcTemporaryWorkspace>。在它的所有进程退出后不久，rc 会删除它，以及它创建的 Worktree。有名称的 Workspace 会被保留。见[生命周期与自动暂停](../cli/workspace.md#lifetimes-and-auto-suspension)。

### WorkspaceWarmPool {#workspacewarmpool}

WorkspaceWarmPool（预热池）预先启动一定数量的 Linux Workspace Pod 和 home <KubernetesPVC />。指定了该池的新 Workspace 会认领其中一个，而不是冷启动；池为空时则退回冷启动。见[预热池](../operate/warm-pools.md)。

## 环境 {#environments}

WorkspaceEnvironment（Workspace 环境）是 <RcWorkspace /> 启动时所基于的可复用配置：你希望每个新 Workspace 都具备的工具、dotfiles 和语言运行时。[Workspace 环境](../environments/README.md)介绍如何构建和使用它们。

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

WorkspaceEnvironment 是保存一个环境的资源。它指定一份 <RcEnvSpec />、一个作用域（Home 或 Prefix），以及它的卷所用的存储。Workspace 列出它需要的环境，rc 在 Workspace 启动时为它准备每个环境的一份副本。多个 Workspace 可以共用同一个环境。

### EnvSpec {#envspec}

EnvSpec 是描述一个环境的 YAML 文件，就像 Dockerfile 描述一个镜像。它列出系统软件包、工具链、要写入 home 的文件、配置步骤，以及 shell 获得的变量和 `PATH` 条目。EnvSpec 是唯一的事实来源，rc 为环境保存的其他一切都是缓存，都可以从它重新构建。参见 [EnvSpec 就是环境](../environments/README.md#the-envspec-is-the-environment)。

### Home 与 Prefix 环境 {#home-and-prefix-environments}

环境有两种作用域，在创建时设定：

- 一个 <RcHomeEnvironment /> 提供 Workspace 的 runner 镜像和 home 的初始内容。一个 Workspace 至多有一个，并且它始终处于激活状态。home 是 Workspace 自己的可写副本。
- 一个 <RcPrefixEnvironment /> 把所有内容放在 `/opt/rc/envs/<name>` 下，并以只读方式挂载。一个 Workspace 可以挂载任意数量的 Prefix 环境，每个 shell 可以激活不同的一个。

常见的做法是用一个 Home 环境放 dotfiles，每个工具链各用一个 Prefix 环境。参见 [Home 与 Prefix 环境](../environments/README.md#home-and-prefix-environments)。

### Revision {#revision}

一个 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）是环境的一个已保存状态。它保存 EnvSpec、Activation 和一个卷（以及可选的镜像）。每次 Build 或 Commit 都会生成一个编号更大的新 Revision。Workspace 固定在它第一次使用的 Revision 上，所以新的 Revision 不会改变正在运行的 Workspace。参见 [Revision 与固定](../environments/README.md#revisions-and-pinning)。

### Build {#build}

一次 <RcEnvironmentBuild>Build</RcEnvironmentBuild>（构建）会在 Build Pod 中、在空白存储上运行 EnvSpec，并把结果保存为下一个 Revision（`rcctl env build`）。当你自己编写 EnvSpec 时使用它。参见 [创建与构建](../environments/build.md)。

### Draft {#draft}

一个 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）是环境的可编辑副本。用 `rcctl env edit` 在其中打开一个 shell，手动完成配置。在你提交之前，Draft 中的修改不会影响任何 Workspace。

### Commit {#commit}

一次 <RcEnvironmentCommit>Commit</RcEnvironmentCommit>（提交）会把 Draft 保存为下一个 Revision（`rcctl env commit`）。rc 会根据你修改的文件生成一份提议的 EnvSpec 供你审阅，所以手动完成的配置最终也会成为可以重新构建的脚本。参见 [交互式配置](../environments/capture.md)。

### Activation {#activation}

环境的 <RcActivation>Activation</RcActivation>（激活）是环境处于激活状态时 shell 获得的内容：放在 `PATH` 前面的目录、环境变量和 shell 钩子。rc 在生成 Revision 时计算它。Home 环境和默认的 Prefix 环境始终处于激活状态；`enva shell <name>` 和 `enva run <name>` 可以按 shell 切换 Prefix 环境。参见 [Activation 与 `enva`](../environments/README.md#activation-and-enva)。

## 进程 {#processes}

### 托管程序（`rc-kube`） {#supervisor-rc-kube}

`rc-kube` 运行在每个 <RcWorkspacePod /> 中。它启动并托管进程，保存它们的输出记录（transcript，即记录下来的输出），运行常驻服务，并提供 <RcDatad /> 在 Pod 内的服务。由于每个进程归托管程序所有，而不是归你的终端所有，所以断开连接后进程会继续运行。你可以用 `rcctl attach` 和 `rcctl logs` 重新连接它，或读取它的输出记录。

### WorkspaceExec {#workspaceexec}

WorkspaceExec 是 rc 在 <RcWorkspace /> 或<RcEnvironmentDraft>环境 Draft</RcEnvironmentDraft>中运行的一条命令。`rcctl exec` 和 `rcctl run` 为每条命令创建一个 <RcWorkspaceExec />。rc 至多运行它一次。它可以使用终端、连接到你的终端，或在后台运行。

WorkspaceExec 资源会在其进程结束 10 分钟后被删除。托管程序会按 Workspace 的 `spec.executionRetention` 设置，更长时间地保留进程记录和输出记录。见[管理进程](../cli/ps.md#manage-processes)。

## datad {#datad}

rc 有一个专门处理沙箱流量的组件，叫作 <RcDatad />。它是沙箱的数据平面，承载不使用 <Kubernetes /> API 的客户端的请求，例如 <TechE2B /> 和 <TechOpenSandbox /> SDK，以及 SSH 客户端。datad 由两部分组成：

- 一是 <RcSandboxGateway />（`rc-data-plane-gateway`），运行在 manager 旁边，是客户端连接的公共入口。
- 二是 `rc-kube` 在每个 <RcWorkspacePod /> 中运行的服务器，负责提供各个沙箱协议。

Pod 内的服务器是可选的，每个服务器监听自己的端口：

| 端点 | 端口 | 协议 |
| --- | --- | --- |
| `envd` | `49983` | <TechE2B /> `envd`（HTTP、ConnectRPC 和 WebSocket） |
| `execd` | `44772` | <TechOpenSandbox /> `execd`（HTTP 和 WebSocket） |
| SSH | `2222` | <TechSSH>OpenSSH</TechSSH> |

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

你可以用 `spec.dataPlane.enabled` 按 <RcWorkspace /> 开启 Pod 内的服务器。客户端通过 Sandbox Gateway 访问它们。网关会校验每个 Workspace 的访问令牌（或 SSH 密钥），再通过 mTLS 把请求转发到 <KubernetesPod />。见[连接到 Workspace](../connect/README.md)和[Sandbox Gateway 与 mTLS](../operate/security/sandbox-gateway.md)。

## 设备 {#devices}

Device 是受管的设备实例，例如 iOS 模拟器，运行在自己的 <KubernetesPod /> 中，与 <RcWorkspace /> 并列。<RcDevice /> 是**实验性**功能，API 版本为 `devices.rc.ayaka.io` 组中的 `v1alpha1`。目前 rc 通过 `x86Sim` 驱动运行 iOS 模拟器，该驱动使用无需 root 的 `x86sim`，不需要 <TechKVM />。<TechAndroid /> 模拟器、QEMU <TechLinux /> 虚拟机和<TechRaspberryPi>树莓派</TechRaspberryPi>仍处于**提议**阶段：API 接受它们的驱动，但 rc 还不能运行它们。见 [Device](../deploy/targets/devices.md#devices) 和[设备运行时设计](../../../../design/device-runtime.md)。

| 资源 | 是什么 |
| --- | --- |
| [DeviceDefinition](../../reference/crds/devices/device-definition.md) | 集群级的目录条目，描述一种受支持的虚拟或物理设备：平台、驱动、只读资产和端点。 |
| [Device](../../reference/crds/devices/device.md) | 从 <RcDeviceDefinition /> 创建、在自己的 Pod 中运行的设备实例。同一<KubernetesNamespace>命名空间</KubernetesNamespace>中的 Workspace 可以连接到它。 |
| [DeviceWarmPool](../../reference/crds/devices/device-warm-pool.md) | 预先启动、可选暂停的 Device Pod，新的 Device 可以认领其中一个以跳过冷启动。 |

## 下一步 {#next-steps}

- [快速开始](quick-start.md)：用几条命令使用这些资源。
- [命令行界面](../cli/README.md)：每种资源对应的命令。
- [Workspace 环境](../environments/README.md)：构建和共享环境。
- [术语与概念](../../../../TERMS_AND_CONCEPTS.md)：完整的贡献者词汇表。
