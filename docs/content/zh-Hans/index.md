---
layout: home
title: rc
hero:
  kicker: Kubernetes 原生 · Apache-2.0
  title: 软件工厂的
  accent: 基础构件
  tagline: rc 是基于 Kubernetes 的远程计算机，为开发者与编码 Agent 提供持久化、高性能、可扩展的开发环境，同时也适用于 Agent 沙箱与 RL 环境
  install: brew install --cask nekomeowww/rc/rcctl
  figureLabel: Kubernetes 集群上的软件工厂示意图：Repository 镜像驱动 Worktree 克隆与共享 Environment 工具链层，汇入网关后方的一排排 Workspace；向下滚动时视角拉远，多条产线在集群中并行展开
story:
  stats:
    repositories: Repository
    worktrees: Worktree
    workspaces: Workspace
    agents: 运行中的 Agent
  things:
    repository:
      title: Repository
      body: 将 Git 远程仓库镜像到集群存储卷中，只需拉取一次，后续所有 Worktree 均从此副本克隆
    worktree:
      title: Worktree
      body: 基于 Repository 卷克隆出的独立分支工作区，每一道亮起的环代表该 Workspace 推送的一次 commit
    environment:
      title: Environment
      body: 将工具链一次构建为 OCI 镜像层，供所有引用它的 Workspace 只读共享
    layers:
      title: Environment 层
      body: 挂载进当前 Workspace 的共享只读工具链层
    workspace:
      title: Workspace
      body: 持久化的远程工作环境，保有独立的 home 目录、凭据与常驻进程，不同颜色代表所选隔离运行时
    agent:
      title: Agent
      body: 编码 Agent，不与单一 Workspace 强绑定，按任务随时接入对应环境，完成后即可销毁 Workspace
    feature:
      title: Workspace 能力
      body: 按需附加的硬件与系统能力（Docker、GPU 或 LXCFS），仅挂载至支持该能力的运行时
    device:
      title: Device
      body: 由 Workspace 拉起的 iOS 模拟器，支持屏幕流与指令控制，单个 Workspace 可并行运行多个（实验性）
    gateway:
      title: 网关
      body: 统一的 mTLS 入口，将 SSH、E2B SDK 与 OpenSandbox SDK 流量安全路由至目标 Workspace
  chapters:
    - id: repository
      kicker: 01 · Repository
      title: 仓库只需镜像一次
      body: rc 只从远端拉取一次代码并镜像到集群存储卷，后续所有派生操作均直接读取本地副本，不再重复走网络
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc
      link:
        text: Repository 与 Worktree
        link: /zh-Hans/guide/get-started/concepts
    - id: worktree
      kicker: 02 · Worktree
      title: 按分支秒级克隆 Worktree
      body: 每个 Worktree 都是 Repository 的独立卷克隆，拥有完整的分支、reflog 与 stash，开新分支无需再次拉取远端
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
      link:
        text: 管理 Worktree
        link: /zh-Hans/guide/cli/worktree
    - id: environment
      kicker: 03 · Environment
      title: 工具链一次构建，全局复用
      body: Environment 将编译器、运行时与依赖预先构建为 OCI 层，所有引用它的 Workspace 共享同一份只读基座，免去重复安装
      command: rcctl env build dev --file envspec.yaml --wait
      link:
        text: Environment
        link: /zh-Hans/guide/environments/
    - id: workspace
      kicker: 04 · Workspace
      title: 一任务一 Workspace，按需选定运行时
      body: 每个 Workspace 挂载专属 Worktree 与共享 Environment 层，持久保留 home 目录与常驻进程，并可逐个指定隔离运行时
      legend: runtimes
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest
      link:
        text: 选择运行时
        link: /zh-Hans/guide/deploy/runtimes/
    - id: agent
      kicker: 05 · Agent
      title: 多 Agent 并发协作，用完即清
      body: 每个任务分配独立的 Workspace 与 Worktree，多个编码 Agent 并行工作互不干扰，任务完成后直接销毁，下个任务从干净状态启动
      legend: agents
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
      link:
        text: 在 Workspace 里工作
        link: /zh-Hans/guide/cli/
    - id: device
      kicker: 06 · Device
      title: 在 Workspace 内按需拉起设备
      body: 单个 Workspace 可拉起多台 Device（如 iOS 模拟器），Agent 无需持有 Kubernetes 凭据即可查看屏幕并下发操控指令（实验性）
      link:
        text: Device
        link: /zh-Hans/guide/deploy/targets/devices
    - id: features
      kicker: 07 · 扩展能力
      title: 按任务所需，挂载硬件与系统能力
      body: 按运行时支持按需启用特性：在 Kata 微虚拟机中运行 Docker，通过 nvproxy 将 GPU 透传进 gVisor，或用 LXCFS 为 runc 提供独立的 /proc 视图
      link:
        text: Workspace 能力
        link: /zh-Hans/guide/deploy/features/gpu
    - id: gateway
      kicker: 08 · 网关
      title: 所有客户端，一个安全入口
      body: 外部客户端统一经由 mTLS 网关接入，SSH、E2B SDK 与 OpenSandbox SDK 流量按身份直达目标 Workspace
      link:
        text: 连接 Workspace
        link: /zh-Hans/guide/connect/
    - id: field
      kicker: 09 · 你的集群
      title: 轻松扩展到每个团队
      body: 整套流水线仅由几个声明式 Kubernetes 资源构成，可按团队横向复制，共享同一套控制器与网关，直接运行在现有集群之上
      link:
        text: 阅读快速开始
        link: /zh-Hans/guide/get-started/quick-start
featuresTitle: 直接运行在你现有的集群上
features:
  - icon: i-lucide-git-branch
    title: Git 原生存储
    details: 仓库只需镜像一次，通过写时复制卷克隆秒级分出独立 Worktree
    link: /zh-Hans/guide/get-started/concepts
  - icon: i-lucide-box
    title: 持久化 Workspace
    details: 主目录、凭据与后台进程独立于终端，断开重连也能无缝继续
    link: /zh-Hans/guide/cli/
  - icon: i-lucide-layers
    title: 可复用的环境
    details: 工具链一次构建，以 OCI 层形式在多台 Workspace 间只读共享
    link: /zh-Hans/guide/environments/
  - icon: i-lucide-plug
    title: 兼容沙箱 SDK
    details: 在统一的 SPIFFE mTLS 网关后原生支持 E2B 与 OpenSandbox 协议
    link: /zh-Hans/guide/connect/
  - icon: i-lucide-monitor-smartphone
    title: Linux、Windows 与 macOS
    details: Linux 支持 runc、gVisor、Kata 与 Sysbox，同时覆盖 Windows 和 macOS 节点
    link: /zh-Hans/guide/deploy/support-matrix
  - icon: i-lucide-bot
    title: 为 Agent 而生
    details: 内置面向编码 Agent 的 rcctl 工作流与可安装的 Agent Skills
    link: /zh-Hans/guide/deploy/installation
quickstart:
  title: 从零到第一个 Workspace
  lead: 镜像仓库、克隆 Worktree、接入 Workspace，终端断开后进程依然常驻，随时重连继续
  link:
    text: 阅读快速开始
    link: /zh-Hans/guide/get-started/quick-start
  steps:
    - label: 安装 rcctl
      command: brew install --cask nekomeowww/rc/rcctl
    - label: 镜像仓库
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc --storage-class csi-hostpath-sc
    - label: 克隆 Worktree
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
    - label: 创建 Workspace
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest --storage-class csi-hostpath-sc
    - label: 挂载 Worktree
      command: rcctl workspace mount worktree rc-dev --workspace dev --path rc
    - label: 运行、断开、随时重连
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
connectTitle: 用你熟悉的工具直接接入
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: 经 Kubernetes API，使用现有 kubeconfig 管理 Workspace 并执行命令
    link: /zh-Hans/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: 原生支持 OpenSSH、SFTP 与远程编辑器，经 mTLS 网关直连
    link: /zh-Hans/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: 只需修改现有 E2B SDK 中的接入地址，即可无缝切换至 rc
    link: /zh-Hans/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: OpenSandbox 客户端经 mTLS 网关直连 Workspace 内的 execd
    link: /zh-Hans/guide/connect/opensandbox
    badge: ":44772"
footer:
  navLabel: 页脚
  links:
    - text: 指南
      link: /zh-Hans/guide/get-started/
    - text: 配置
      link: /zh-Hans/configuration/
    - text: 安全
      link: /zh-Hans/guide/operate/security/
    - text: 参考
      link: /zh-Hans/reference/
    - text: 更新日志
      link: /zh-Hans/changelog
    - text: GitHub
      link: https://github.com/nekomeowww/rc
  license: 基于 Apache License 2.0 发布，使用
  theme: Project AIRI VitePress 主题构建
---
