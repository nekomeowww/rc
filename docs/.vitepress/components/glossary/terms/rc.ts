import type { GlossaryTerm } from '../types'

import { defineTerms } from '../define'

/** rc terms: concepts, kinds, and programs, grouped by family. See `../index.ts` for what the fields mean and where summaries come from. */
export const rcTerms: GlossaryTerm[] = [
  ...defineTerms({ kind: 'rc', family: 'code' }, [
    {
      id: 'repository',
      component: 'RcRepository',
      name: 'Repository',
      aliases: { 'en': ['Repositories', 'repo', 'parent PVC'], 'zh-Hans': ['父 PVC'] },
      icon: 'i-mingcute-folder-git-line',
      summary: {
        'en': 'A named mirror of a Git remote, stored on a parent PVC. It tracks one Git ref; you create Worktrees from it.',
        'zh-Hans': 'Git 远端的一个有名称的镜像，存放在父 PVC 上，跟踪一个 Git ref。你从它创建 Worktree。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#repository',
        guide: 'guide/cli/repo.md',
        reference: 'reference/crds/repositories/repository.md',
      },
    },
    {
      id: 'repository-sync',
      component: 'RcRepositorySync',
      name: 'RepositorySync',
      aliases: { 'en': ['Repository sync', 'RepositorySyncs', 'Repository syncs'], 'zh-Hans': ['Repository 同步'] },
      icon: 'i-mingcute-refresh-2-line',
      summary: {
        'en': 'A one-time request that makes the parent PVC match the remote and the tracked ref again. It never touches existing Worktrees.',
        'zh-Hans': '一次性请求，让父 PVC 重新与远端及所跟踪的 ref 保持一致。它从不触碰已有的 Worktree。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#repository',
        guide: 'guide/cli/repo.md',
        reference: 'reference/crds/repositories/repository-sync.md',
      },
    },
    {
      id: 'git-ref',
      component: 'RcGitRef',
      name: 'Git ref',
      aliases: { en: ['Git refs'] },
      icon: 'i-mingcute-git-commit-line',
      summary: {
        'en': 'The full Git reference or commit a Repository tracks. When unset, it is the remote\'s default branch.',
        'zh-Hans': 'Repository 跟踪的完整 Git 引用或提交。不设置时为远端的默认分支。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#repository',
        guide: 'guide/cli/repo.md',
        reference: 'reference/crds/repositories/repository.md',
      },
    },
    {
      id: 'worktree',
      component: 'RcWorktree',
      tone: 'worktree',
      name: 'Worktree',
      aliases: { 'en': ['Worktrees', 'child PVC'], 'zh-Hans': ['子 PVC'] },
      icon: 'i-mingcute-git-branch-line',
      summary: {
        'en': 'An independent child PVC cloned from a Repository\'s parent PVC, with its own complete Git repository.',
        'zh-Hans': '从 Repository 父 PVC 克隆出的独立子 PVC，拥有自己完整的 Git 仓库。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#worktree',
        guide: 'guide/cli/worktree.md',
        reference: 'reference/crds/repositories/worktree.md',
      },
    },
    {
      id: 'workspace-mount',
      component: 'RcWorkspaceMount',
      name: { 'en': 'Workspace mount', 'zh-Hans': 'Workspace 挂载' },
      aliases: { en: ['Workspace mounts'] },
      icon: 'i-mingcute-folder-symlink-line',
      summary: {
        'en': 'Connects a path under /workspace in a Workspace to a writable Worktree or a read-only Repository.',
        'zh-Hans': '把 Workspace 中 /workspace 下的路径连接到一个可写的 Worktree 或一个只读的 Repository。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#workspace-mount',
        guide: 'guide/cli/workspace.md#mount-worktrees',
        reference: 'reference/crds/workspaces/workspace.md',
      },
    },
    {
      id: 'hold-set',
      component: 'RcHoldSet',
      name: 'Hold set',
      aliases: { en: ['Hold sets'] },
      icon: 'i-mingcute-safe-lock-line',
      summary: {
        'en': 'The record of who may use a Repository or Worktree volume now, with a fence that deletion sets. status.usedBy mirrors it.',
        'zh-Hans': '记录当前谁可以使用某个 Repository 或 Worktree 卷，并带有删除时设置的屏障。status.usedBy 是它的镜像。',
      },
      links: {
        guide: 'reference/labels-and-annotations.md',
        reference: 'reference/crds/repositories/worktree.md',
      },
    },
  ]),

  // rc: credentials
  ...defineTerms({ kind: 'rc', family: 'credentials' }, [
    {
      id: 'credential',
      component: 'RcCredential',
      name: 'Credential',
      aliases: { 'en': ['Credentials'], 'zh-Hans': ['凭据'] },
      icon: 'i-mingcute-key-2-line',
      summary: {
        'en': 'A Git or process credential that refers to a Secret in the same namespace. A process gets it only when you select it.',
        'zh-Hans': '引用同一命名空间中某个 Secret 的 Git 或进程凭据。只有你选择它时，进程才会获得它。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#credentials',
        guide: 'guide/cli/credentials.md',
        reference: 'reference/crds/configs/credential.md',
      },
    },
    {
      id: 'agent-credential',
      component: 'RcAgentCredential',
      name: 'AgentCredential',
      aliases: { 'en': ['AgentCredentials', 'Agent credential', 'Agent credentials'], 'zh-Hans': ['Agent 凭据'] },
      icon: 'i-mingcute-user-security-line',
      summary: {
        'en': 'The credential file of one coding agent type, such as a Codex auth.json. You select it with --agent-credential.',
        'zh-Hans': '一种编码 Agent 的凭据文件，例如 Codex 的 auth.json。用 --agent-credential 选择它。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#credentials',
        guide: 'guide/cli/credentials.md#agent-credential',
        reference: 'reference/crds/configs/agent-credential.md',
      },
    },
  ]),

  // rc: workspace
  ...defineTerms({ kind: 'rc', family: 'workspace' }, [
    {
      id: 'workspace',
      component: 'RcWorkspace',
      name: 'Workspace',
      aliases: { en: ['Workspaces'] },
      icon: 'i-mingcute-laptop-line',
      summary: {
        'en': 'A named, persistent development machine: a home volume, environments, mounts, credentials, and compute.',
        'zh-Hans': '一台有名称、持久化的开发机：home 卷、环境、挂载、凭据和计算资源。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#workspace',
        guide: 'guide/cli/workspace.md',
        reference: 'reference/crds/workspaces/workspace.md',
      },
    },
    {
      id: 'workspace-pod',
      component: 'RcWorkspacePod',
      name: 'Workspace Pod',
      aliases: { en: ['Workspace Pods'] },
      icon: 'i-mingcute-box-3-line',
      summary: {
        'en': 'The replaceable Kubernetes Pod that runs a Workspace. The Workspace, not the Pod, owns the home and process records.',
        'zh-Hans': '运行 Workspace 的可替换 Kubernetes Pod。拥有 home 和进程记录的是 Workspace，而不是 Pod。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#workspace-pod',
        guide: 'guide/cli/workspace.md',
        reference: 'reference/crds/workspaces/workspace.md',
      },
    },
    {
      id: 'runner-image',
      component: 'RcRunnerImage',
      name: { 'en': 'Runner image', 'zh-Hans': 'Runner 镜像' },
      aliases: { en: ['Runner images'] },
      icon: 'i-mingcute-layers-line',
      summary: {
        'en': 'The container image of the Workspace Pod, with the shell, Git, and common tools. On Linux the controller injects rc-kube.',
        'zh-Hans': 'Workspace Pod 的容器镜像，包含 shell、Git 和常用工具。在 Linux 上控制器会注入 rc-kube。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#runner-image',
        guide: 'guide/cli/workspace.md#choose-a-runner-image',
      },
    },
    {
      id: 'temporary-workspace',
      component: 'RcTemporaryWorkspace',
      name: { 'en': 'Temporary Workspace', 'zh-Hans': '临时 Workspace' },
      aliases: { en: ['Temporary Workspaces'] },
      icon: 'i-mingcute-time-line',
      summary: {
        'en': 'What rcctl run creates without --name. rc deletes it, with the Worktrees it created, shortly after its processes exit.',
        'zh-Hans': '不带 --name 的 rcctl run 会创建它。在它的进程退出后不久，rc 会删除它以及它创建的 Worktree。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#temporary-workspace',
        guide: 'guide/cli/workspace.md#lifetimes-and-auto-suspension',
        reference: 'reference/crds/workspaces/workspace.md',
      },
    },
    {
      id: 'workspace-warm-pool',
      component: 'RcWorkspaceWarmPool',
      name: 'WorkspaceWarmPool',
      aliases: { 'en': ['WorkspaceWarmPools', 'warm pool', 'warm pools'], 'zh-Hans': ['预热池'] },
      icon: 'i-mingcute-fire-line',
      summary: {
        'en': 'Keeps Linux Workspace Pods and home PVCs started ahead of time, so a new Workspace can claim one instead of starting cold.',
        'zh-Hans': '预先启动 Linux Workspace Pod 和 home PVC，新的 Workspace 可以认领其中一个，而不必冷启动。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#workspacewarmpool',
        guide: 'guide/operate/warm-pools.md',
        reference: 'reference/crds/workspaces/workspace-warm-pool.md',
      },
    },
  ]),

  // rc: environment
  ...defineTerms({ kind: 'rc', family: 'environment' }, [
    {
      id: 'workspace-environment',
      component: 'RcWorkspaceEnvironment',
      name: 'WorkspaceEnvironment',
      aliases: {
        'en': ['WorkspaceEnvironments', 'Workspace Environment', 'Workspace Environments', 'Environment', 'Environments'],
        'zh-Hans': ['环境'],
      },
      icon: 'i-mingcute-package-2-line',
      summary: {
        'en': 'A reusable, versioned setup that Workspaces start from: tools, dotfiles, and language runtimes, defined by an EnvSpec.',
        'zh-Hans': 'Workspace 启动时所基于的可复用、带版本的配置：工具、dotfiles 和语言运行时，由一份 EnvSpec 定义。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#workspaceenvironment',
        guide: 'guide/environments/README.md',
        reference: 'reference/crds/workspaces/workspace-environment.md',
      },
    },
    {
      id: 'envspec',
      component: 'RcEnvSpec',
      name: 'EnvSpec',
      aliases: { en: ['EnvSpecs', 'Environment Spec'] },
      icon: 'i-mingcute-file-code-line',
      summary: {
        'en': 'The YAML file that describes an environment. It is the source of truth; everything else can be rebuilt from it.',
        'zh-Hans': '描述环境的 YAML 文件。它是唯一的事实来源，其他一切都可以从它重新构建。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#envspec',
        guide: 'guide/environments/README.md#the-envspec-is-the-environment',
        reference: 'reference/envspec.md',
      },
    },
    {
      id: 'home-environment',
      component: 'RcHomeEnvironment',
      name: { 'en': 'Home environment', 'zh-Hans': 'Home 环境' },
      aliases: { en: ['Home environments'] },
      icon: 'i-mingcute-home-4-line',
      summary: {
        'en': 'An environment with scope Home. It provides the runner image and the starting home. A Workspace has at most one.',
        'zh-Hans': '作用域为 Home 的环境，提供 runner 镜像和 home 的初始内容。一个 Workspace 至多有一个。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#home-and-prefix-environments',
        guide: 'guide/environments/README.md#home-and-prefix-environments',
        reference: 'reference/crds/workspaces/workspace-environment.md',
      },
    },
    {
      id: 'prefix-environment',
      component: 'RcPrefixEnvironment',
      name: { 'en': 'Prefix environment', 'zh-Hans': 'Prefix 环境' },
      aliases: { en: ['Prefix environments'] },
      icon: 'i-mingcute-folder-code-line',
      summary: {
        'en': 'An environment with scope Prefix, kept under /opt/rc/envs/<name>. A Workspace can mount many and activate one per shell.',
        'zh-Hans': '作用域为 Prefix 的环境，放在 /opt/rc/envs/<name> 下。一个 Workspace 可以挂载多个，并在每个 shell 中激活一个。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#home-and-prefix-environments',
        guide: 'guide/environments/README.md#home-and-prefix-environments',
        reference: 'reference/crds/workspaces/workspace-environment.md',
      },
    },
    {
      id: 'environment-revision',
      component: 'RcEnvironmentRevision',
      name: { 'en': 'Environment revision', 'zh-Hans': '环境 Revision' },
      aliases: { 'en': ['Environment revisions', 'Revision', 'Revisions'], 'zh-Hans': ['Revision', '修订版本', '环境修订版本'] },
      icon: 'i-mingcute-history-line',
      summary: {
        'en': 'A committed state of an environment: its EnvSpec, its activation, and a cached volume. Each Workspace pins one.',
        'zh-Hans': '环境的一个已提交状态：EnvSpec、激活信息和一个缓存卷。每个 Workspace 都固定在其中一个上。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#revision',
        guide: 'guide/environments/README.md#revisions-and-pinning',
        reference: 'reference/crds/workspaces/workspace-environment.md',
      },
    },
    {
      id: 'environment-draft',
      component: 'RcEnvironmentDraft',
      name: { 'en': 'Environment draft', 'zh-Hans': '环境 Draft' },
      aliases: { 'en': ['Environment drafts', 'Draft'], 'zh-Hans': ['Draft', '草稿', '环境草稿'] },
      icon: 'i-mingcute-pencil-line',
      summary: {
        'en': 'The editable copy of an environment, opened with rcctl env edit. New Workspaces do not see it until you commit.',
        'zh-Hans': '环境的可编辑副本，用 rcctl env edit 打开。在你提交之前，新的 Workspace 看不到它。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#draft',
        guide: 'guide/environments/capture.md',
        reference: 'reference/crds/workspaces/workspace-environment.md',
      },
    },
    {
      id: 'environment-build',
      component: 'RcEnvironmentBuild',
      name: { 'en': 'Environment build', 'zh-Hans': '环境 Build' },
      aliases: { 'en': ['Environment builds'], 'zh-Hans': ['Build', '构建', '环境构建'] },
      icon: 'i-mingcute-hammer-line',
      summary: {
        'en': 'Runs an EnvSpec on blank storage to make a new revision (rcctl env build).',
        'zh-Hans': '在空白存储上运行 EnvSpec，生成一个新修订版本（rcctl env build）。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#build',
        guide: 'guide/environments/build.md',
        reference: 'reference/envspec.md',
      },
    },
    {
      id: 'environment-commit',
      component: 'RcEnvironmentCommit',
      name: { 'en': 'Environment commit', 'zh-Hans': '环境 Commit' },
      aliases: { 'en': ['Environment commits'], 'zh-Hans': ['Commit', '提交', '环境提交'] },
      icon: 'i-mingcute-git-commit-horizontal-line',
      summary: {
        'en': 'Promotes a draft to the next revision (rcctl env commit), with an EnvSpec proposed from the files you changed.',
        'zh-Hans': '把草稿提升为下一个修订版本（rcctl env commit），并根据你修改的文件提议一份 EnvSpec。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#commit',
        guide: 'guide/environments/capture.md#how-a-commit-proposes-an-envspec',
        reference: 'reference/crds/workspaces/workspace-environment.md',
      },
    },
    {
      id: 'activation',
      component: 'RcActivation',
      name: 'Activation',
      aliases: { 'en': ['Environment activation'], 'zh-Hans': ['激活', '环境激活', '环境 Activation'] },
      icon: 'i-mingcute-flash-line',
      summary: {
        'en': 'What a shell gets from an active environment: variables, PATH entries, and shell hooks.',
        'zh-Hans': 'shell 从一个激活的环境中获得的内容：变量、PATH 条目和 shell 钩子。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#activation',
        guide: 'guide/environments/use.md#activate-environments-in-a-shell',
        reference: 'reference/envspec.md',
      },
    },
  ]),

  // rc: execution
  ...defineTerms({ kind: 'rc', family: 'execution' }, [
    {
      id: 'workspace-exec',
      component: 'RcWorkspaceExec',
      name: 'WorkspaceExec',
      aliases: { en: ['WorkspaceExecs', 'Workspace Exec'] },
      icon: 'i-mingcute-terminal-box-line',
      summary: {
        'en': 'One command that rc runs at most once in a Workspace or an environment draft. rcctl exec and rcctl run create one.',
        'zh-Hans': 'rc 在 Workspace 或环境草稿中至多运行一次的一条命令。rcctl exec 和 rcctl run 会创建它。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#workspaceexec',
        guide: 'guide/cli/run-and-exec.md',
        reference: 'reference/crds/workspaces/workspace-exec.md',
      },
    },
    {
      id: 'repository-exec',
      component: 'RcRepositoryExec',
      name: 'RepositoryExec',
      aliases: { en: ['RepositoryExecs', 'Repository Exec'] },
      icon: 'i-mingcute-file-terminal-line',
      summary: {
        'en': 'A user-requested run of an arbitrary command against a Repository.',
        'zh-Hans': '用户请求的、针对某个 Repository 运行任意命令的一次执行。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#resources-at-a-glance',
        reference: 'reference/crds/repositories/repository-exec.md',
      },
    },
    {
      id: 'worktree-exec',
      component: 'RcWorktreeExec',
      name: 'WorktreeExec',
      aliases: { en: ['WorktreeExecs', 'Worktree Exec'] },
      icon: 'i-mingcute-code-line',
      summary: {
        'en': 'A user-requested run of an arbitrary command against a Worktree child PVC.',
        'zh-Hans': '用户请求的、针对某个 Worktree 子 PVC 运行任意命令的一次执行。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#resources-at-a-glance',
        reference: 'reference/crds/repositories/worktree-exec.md',
      },
    },
    {
      id: 'actor',
      component: 'RcActor',
      name: 'Actor',
      aliases: { 'en': ['Actors', 'needy Actor', 'needy Actors'], 'zh-Hans': ['needy Actor'] },
      icon: 'i-mingcute-robot-line',
      summary: {
        'en': 'One needy run: its driving program runs in a Firecracker VM in its own Pod on a KVM node, and its commands go to executor Workspaces.',
        'zh-Hans': '一次 needy 运行：驱动程序在 KVM 节点上自己 Pod 中的 Firecracker VM 里运行，命令发往执行器 Workspace。',
      },
      links: {
        concept: 'guide/get-started/components/README.md#actor',
        guide: 'configuration/components.md#needy-actors',
        reference: 'reference/crds/workspaces/actor.md',
      },
    },
  ]),

  // rc: runtime
  ...defineTerms({ kind: 'rc', family: 'runtime' }, [
    {
      id: 'runtime-definition',
      component: 'RcRuntimeDefinition',
      name: 'RuntimeDefinition',
      aliases: { en: ['RuntimeDefinitions', 'Runtime Definition', 'Runtime Definitions'] },
      icon: 'i-mingcute-settings-6-line',
      summary: {
        'en': 'A cluster-scoped description of one container runtime: what it can do (its Capabilities) and the Pod placement it needs.',
        'zh-Hans': '集群级资源，描述一种容器运行时：它能做什么（Capability），以及它需要的 Pod 放置。',
      },
      links: {
        concept: 'configuration/runtime-definitions.md',
        guide: 'guide/deploy/runtimes/README.md',
        reference: 'reference/crds/configs/runtime-definition.md',
      },
    },
    {
      id: 'capability',
      component: 'RcCapability',
      name: 'Capability',
      aliases: { 'en': ['Capabilities'], 'zh-Hans': ['能力'] },
      icon: 'i-mingcute-tool-line',
      summary: {
        'en': 'Something a container runtime can provide, such as nested Docker, a GPU, or in-place resize. A RuntimeDefinition declares them.',
        'zh-Hans': '容器运行时能提供的东西，例如嵌套 Docker、GPU 或原地扩缩容。由 RuntimeDefinition 声明。',
      },
      links: {
        concept: 'configuration/runtime-definitions.md',
        guide: 'guide/deploy/runtimes/README.md',
        reference: 'reference/crds/configs/runtime-definition.md',
      },
    },
    {
      id: 'resolved-runtime',
      component: 'RcResolvedRuntime',
      name: 'Resolved Runtime',
      aliases: { en: ['Resolved Runtimes'] },
      icon: 'i-mingcute-check-circle-line',
      summary: {
        'en': 'The runtime settings that apply to one Workspace or Device. Its summary is published in status.runtime.',
        'zh-Hans': '应用到某个 Workspace 或 Device 的运行时设置。其摘要发布在 status.runtime 中。',
      },
      links: {
        concept: 'configuration/runtime-definitions.md',
        guide: 'guide/deploy/runtimes/README.md',
        reference: 'reference/crds/workspaces/workspace.md',
      },
    },
    {
      id: 'pod-manifest',
      component: 'RcPodManifest',
      name: 'Pod Manifest',
      aliases: { en: ['Pod Manifests'] },
      icon: 'i-mingcute-file-certificate-line',
      summary: {
        'en': 'The document the manager writes into a Pod that tells rc-kube which Modules run in each container, and in which mode.',
        'zh-Hans': 'manager 写入 Pod 的文档，告诉 rc-kube 每个容器中运行哪些 Module，以及以什么模式运行。',
      },
      links: {
        concept: 'guide/get-started/components/README.md',
        guide: 'configuration/components.md#rc-kube',
        reference: 'reference/cli/rc-kube.md',
      },
    },
    {
      id: 'module',
      component: 'RcModule',
      name: 'Module',
      aliases: { en: ['Modules', 'rc-kube Module', 'rc-kube Modules'] },
      icon: 'i-mingcute-plugin-2-line',
      summary: {
        'en': 'One part of rc-kube inside a Pod with its own state, such as the supervisor, an SSH listener, or the docker sidecar.',
        'zh-Hans': 'Pod 内 rc-kube 中有自身状态的一部分，例如 supervisor、SSH 监听器或 docker sidecar。',
      },
      links: {
        concept: 'guide/get-started/components/README.md',
        guide: 'configuration/components.md#rc-kube',
        reference: 'reference/cli/rc-kube.md',
      },
    },
  ]),

  // rc: devices
  ...defineTerms({ kind: 'rc', family: 'devices' }, [
    {
      id: 'device-definition',
      component: 'RcDeviceDefinition',
      name: 'DeviceDefinition',
      aliases: { en: ['DeviceDefinitions'] },
      icon: 'i-mingcute-clipboard-line',
      summary: {
        'en': 'A cluster-scoped catalog entry for a supported virtual or physical device: its platform, driver, assets, and endpoints.',
        'zh-Hans': '集群级的目录条目，描述一种受支持的虚拟或物理设备：平台、驱动、资产和端点。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#devices',
        guide: 'guide/deploy/targets/devices.md#devices',
        reference: 'reference/crds/devices/device-definition.md',
      },
    },
    {
      id: 'device',
      component: 'RcDevice',
      name: 'Device',
      aliases: { 'en': ['Devices'], 'zh-Hans': ['设备'] },
      icon: 'i-mingcute-cellphone-line',
      summary: {
        'en': 'An experimental device instance, such as an iOS simulator, created from a DeviceDefinition and run in its own Pod.',
        'zh-Hans': '实验性的设备实例，例如 iOS 模拟器，从 DeviceDefinition 创建并在自己的 Pod 中运行。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#devices',
        guide: 'guide/cli/devices.md',
        reference: 'reference/crds/devices/device.md',
      },
    },
    {
      id: 'device-warm-pool',
      component: 'RcDeviceWarmPool',
      name: 'DeviceWarmPool',
      aliases: { en: ['DeviceWarmPools'] },
      icon: 'i-mingcute-cellphone-vibration-line',
      summary: {
        'en': 'Pre-booted, optionally paused Device Pods for a DeviceDefinition. A new Device can claim one to skip a cold boot.',
        'zh-Hans': '为某个 DeviceDefinition 预先启动、可选暂停的 Device Pod。新的 Device 可以认领其中一个，跳过冷启动。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#devices',
        guide: 'guide/deploy/targets/devices.md#devices',
        reference: 'reference/crds/devices/device-warm-pool.md',
      },
    },
  ]),

  // rc: storage
  ...defineTerms({ kind: 'rc', family: 'storage' }, [
    {
      id: 'storage-archive',
      component: 'RcStorageArchive',
      name: { 'en': 'Storage archive', 'zh-Hans': '存储归档' },
      aliases: { en: ['Storage archives', 'Workspace archive'] },
      icon: 'i-mingcute-archive-line',
      summary: {
        'en': 'Saves the home of a stopped Workspace and restores it when the Workspace starts again.',
        'zh-Hans': '保存已停止 Workspace 的 home，并在它再次启动时恢复。',
      },
      links: {
        concept: 'guide/get-started/components/README.md#storage-archive',
        guide: 'guide/operate/storage-archive.md',
        reference: 'reference/manager-config.md',
      },
    },
  ]),

  // rc: components
  ...defineTerms({ kind: 'rc', family: 'components' }, [
    {
      id: 'rc-manager',
      component: 'RcManager',
      name: 'rc-manager',
      aliases: { en: ['controller manager'] },
      icon: 'i-mingcute-server-line',
      summary: {
        'en': 'The controllers that turn rc resources into Pods, PVCs, Jobs, and Secrets.',
        'zh-Hans': '把 rc 资源变成 Pod、PVC、Job 和 Secret 的控制器。',
      },
      links: {
        concept: 'guide/get-started/components/README.md#rc-manager',
        guide: 'configuration/components.md#rc-manager',
        reference: 'reference/cli/rc-manager.md',
      },
    },
    {
      id: 'rc-kube',
      component: 'RcKube',
      tone: 'workspace',
      name: 'rc-kube',
      aliases: { 'en': ['Supervisor', 'Pod supervisor', 'Supervisor (rc-kube)'], 'zh-Hans': ['托管程序', 'Pod 监管进程', '托管程序（rc-kube）'] },
      icon: 'i-mingcute-chip-line',
      summary: {
        'en': 'The in-Pod daemon. It runs the Modules of its container, supervises processes and their transcripts, and serves the in-Pod side of datad.',
        'zh-Hans': 'Pod 内的守护进程。它运行所在容器的 Module，托管进程及其输出记录，并提供 datad 在 Pod 内的服务。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#supervisor-rc-kube',
        guide: 'configuration/components.md#rc-kube',
        reference: 'reference/cli/rc-kube.md',
      },
    },
    {
      id: 'rc-node',
      component: 'RcNode',
      name: 'rc-node',
      aliases: { 'en': ['node plugin', 'hot-mount node plugin'], 'zh-Hans': ['节点插件', '热挂载节点插件'] },
      icon: 'i-mingcute-plugin-line',
      summary: {
        'en': 'The privileged node plugin, a DaemonSet in the rc system namespace, that mounts Worktrees into running Linux Workspace Pods and unmounts them, without restarting the Pod.',
        'zh-Hans': '特权节点插件，以 DaemonSet 运行在 rc 系统命名空间中。它把 Worktree 挂载进运行中的 Linux Workspace Pod 或卸载出来，不会重启 Pod。',
      },
      links: {
        guide: 'guide/deploy/features/hot-mounts.md',
        reference: 'reference/helm-values.md#values-rcnode',
      },
    },
    {
      id: 'rcctl',
      component: 'Rcctl',
      tone: 'client',
      name: 'rcctl',
      icon: 'i-mingcute-terminal-line',
      summary: {
        'en': 'The command line tool for users, agents, and operators. It talks to the Kubernetes API server with your kubeconfig.',
        'zh-Hans': '面向用户、Agent 和运维人员的命令行工具。它用你的 kubeconfig 访问 Kubernetes API server。',
      },
      links: {
        concept: 'guide/get-started/components/README.md#rcctl',
        guide: 'guide/cli/README.md',
        reference: 'reference/cli/rcctl.md',
      },
    },
    {
      id: 'sandbox-gateway',
      component: 'RcSandboxGateway',
      tone: 'gateway',
      name: 'Sandbox Gateway',
      aliases: {
        'en': ['Data Plane Gateway', 'rc-data-plane-gateway'],
        'zh-Hans': ['数据面网关'],
      },
      icon: 'i-mingcute-safe-shield-line',
      summary: {
        'en': 'The public entry point of datad (rc-data-plane-gateway) for E2B, OpenSandbox, and SSH clients. It checks a token or SSH key and forwards over mTLS.',
        'zh-Hans': 'datad 的公共入口（rc-data-plane-gateway），供 E2B、OpenSandbox 和 SSH 客户端连接。它校验令牌或 SSH 密钥，再通过 mTLS 转发。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#datad',
        guide: 'guide/operate/security/sandbox-gateway.md',
        reference: 'configuration/components.md#data-plane-gateway',
      },
    },
    {
      id: 'datad',
      component: 'RcDatad',
      tone: 'gateway',
      name: 'datad',
      aliases: { 'en': ['Data plane', 'data plane', 'Sandbox API'], 'zh-Hans': ['数据面', '数据平面', '沙箱 API'] },
      icon: 'i-mingcute-signal-line',
      summary: {
        'en': 'rc\'s dedicated data plane for sandboxes: the Sandbox Gateway that clients connect to, and the E2B envd, OpenSandbox execd, and SSH servers that rc-kube runs in each Workspace Pod.',
        'zh-Hans': 'rc 专用的沙箱数据平面：客户端连接的 Sandbox Gateway，以及 rc-kube 在每个 Workspace Pod 中运行的 E2B envd、OpenSandbox execd 和 SSH 服务器。',
      },
      links: {
        concept: 'guide/get-started/concepts.md#datad',
        guide: 'guide/connect/data-plane.md',
        reference: 'reference/crds/workspaces/workspace.md',
      },
    },
    {
      id: 'enva',
      component: 'RcEnva',
      tone: 'env',
      name: 'enva',
      aliases: { 'en': ['Environment builder'], 'zh-Hans': ['环境构建器'] },
      icon: 'i-mingcute-magic-2-line',
      summary: {
        'en': 'The environment builder: it detects, plans, builds, and activates EnvSpecs inside the Pod.',
        'zh-Hans': '环境构建器：在 Pod 内检测、规划、构建并激活 EnvSpec。',
      },
      links: {
        concept: 'guide/get-started/components/README.md#enva',
        guide: 'guide/environments/README.md#activation-and-enva',
        reference: 'reference/envspec.md',
      },
    },
    {
      id: 'reconcilex',
      component: 'RcReconcilex',
      name: 'reconcilex',
      icon: 'i-mingcute-refresh-3-line',
      summary: {
        'en': 'The library that runs every rc controller as a table of phases, with one status write per pass.',
        'zh-Hans': '把每个 rc 控制器写成一张阶段表来运行的库，每次处理只写一次状态。',
      },
      links: {
        concept: 'guide/get-started/components/README.md#reconcilex',
        guide: 'developer/tools/reconcilex.md',
      },
    },
  ]),
]
