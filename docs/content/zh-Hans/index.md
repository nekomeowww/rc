---
layout: home
title: rc
hero:
  kicker: Kubernetes 原生 · Apache-2.0
  title: 软件工厂的
  accent: 基础构件。
  tagline: 基于标准 Kubernetes 资源构建的持久化云端开发环境与 Agent 沙箱。
  install: brew install --cask nekomeowww/rc/rcctl
  figureLabel: 一个 Kubernetes 集群上的工厂地板：Repository 机器把分支送进 Worktree 克隆机和 Environment 压机，再装进一排排运行中的 Workspace，前面是网关。向下滚动时视角拉远，越来越多这样的产线铺满整个集群。
story:
  stats:
    repositories: Repository
    worktrees: Worktree
    workspaces: Workspace
    agents: 工作中的 Agent
  things:
    repository:
      title: Repository
      body: Git 远端被镜像进集群里的一个卷，只镜像一次。每个 Worktree 都从它克隆出来。
    worktree:
      title: Worktree
      body: Repository 的卷克隆，有自己的分支。顶上的薄片是这条线上 Agent 提交的 commit。
    environment:
      title: Environment
      body: 工具链只构建一次，做成 OCI 层，所有用它的 Workspace 共享。
    layers:
      title: Environment 层
      body: 同一套工具链层，挂进了这个 Workspace。
    workspace:
      title: Workspace
      body: 一台持久的机器，有 home 目录、凭据和进程。颜色代表它的运行时。
    agent:
      title: Agent
      body: 一个编码 Agent，在自己的 Workspace 里、自己的 Worktree 上工作。悬停可以看到它所在的那条线。
    device:
      title: Device
      body: 挂到某个 Workspace 上的 iOS 模拟器，可以推流屏幕、接收指令。实验性功能。
    actor:
      title: needy Actor
      body: 跑在无网络 Firecracker 虚拟机里的驱动程序，把命令分发给执行器 Workspace。
    gateway:
      title: 网关
      body: mTLS 入口。SSH、E2B SDK 和 OpenSandbox SDK 都经由它连到 Workspace。
  chapters:
    - id: repository
      kicker: 01 · Repository
      title: 仓库只镜像一次。
      body: rc 把 Git 远端克隆进集群里的一个卷，只做一次。之后的一切都从这份副本读取，不再走网络。
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc
      link:
        text: Repository 与 Worktree
        link: /zh-Hans/guide/get-started/concepts
    - id: worktree
      kicker: 02 · Worktree
      title: 每个分支克隆一个 Worktree。
      body: 每个 Worktree 都是 Repository 的卷克隆，有自己的分支、reflog 和 stash。开新分支不需要再从网络克隆一次。
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
      link:
        text: 管理 Worktree
        link: /zh-Hans/guide/cli/worktree
    - id: environment
      kicker: 03 · Environment
      title: 工具链只构建一次。
      body: Environment 把编译器、运行时和软件包构建成 OCI 层。用它的每个 Workspace 拿到的都是同一套层。
      command: rcctl env build dev --file envspec.yaml --wait
      link:
        text: Environment
        link: /zh-Hans/guide/environments/
    - id: workspace
      kicker: 04 · Workspace
      title: 每条线一个 Workspace，跑在它需要的运行时上。
      body: 每个 Workspace 挂载自己的 Worktree，拿到 Environment 的层，保留自己的 home 和进程。隔离方式按 Workspace 选。
      legend: runtimes
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest
      link:
        text: 选择运行时
        link: /zh-Hans/guide/deploy/runtimes/
    - id: agent
      kicker: 05 · Agent
      title: 每个 Agent 都有自己的一条线。
      body: Agent 在各自的 Workspace 里工作，提交到各自的 Worktree，从不共用工作区。每个 Agent 都有自己的 Agent Home 和凭据。
      legend: agents
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
      link:
        text: 在 Workspace 里工作
        link: /zh-Hans/guide/cli/
    - id: device
      kicker: 06 · Device
      title: 给 Agent 一台设备。
      body: Device（比如 iOS 模拟器）挂到某个 Workspace 上。那里的 Agent 可以操控它、看到它的屏幕，而不需要 Kubernetes 凭据。实验性功能。
      link:
        text: Device
        link: /zh-Hans/guide/deploy/targets/devices
    - id: collaborate
      kicker: 07 · 协作
      title: 一个驱动程序，多个 Workspace。
      body: needy Actor 在无网络的 Firecracker 虚拟机里运行驱动程序，把命令发给执行器 Workspace。
      link:
        text: needy Actor
        link: /zh-Hans/configuration/components#needy-actors
    - id: gateway
      kicker: 08 · 网关
      title: 所有工具，一个入口。
      body: 客户端都经由同一个 mTLS 网关连到 Workspace。SSH、E2B SDK 和 OpenSandbox SDK 各自到达它们请求的那个 Workspace。
      link:
        text: 连接 Workspace
        link: /zh-Hans/guide/connect/
    - id: field
      kicker: 09 · 你的集群
      title: 然后给每个团队都来一套。
      body: 一套配置只是几个 Kubernetes 资源，团队要多少就可以铺多少。一个控制器在你已有的集群上把它们都跑起来。
      link:
        text: 阅读快速开始
        link: /zh-Hans/guide/get-started/quick-start
featuresTitle: 一个控制器、几个 CRD、一个 CLI。
features:
  - icon: i-lucide-git-branch
    title: Git 原生存储
    details: 仓库只需镜像一次，通过卷克隆秒级分出独立 Worktree。
    link: /zh-Hans/guide/get-started/concepts
  - icon: i-lucide-box
    title: 持久化 Workspace
    details: 主目录、凭据和后台进程独立于终端，断开重连也能无缝继续。
    link: /zh-Hans/guide/cli/
  - icon: i-lucide-layers
    title: 可复用的环境
    details: 工具链一次构建，以 OCI 层的形式在多台 Workspace 间直接复用。
    link: /zh-Hans/guide/environments/
  - icon: i-lucide-plug
    title: 兼容沙箱 SDK
    details: 在 mTLS 网关后原生提供 E2B 与 OpenSandbox 协议。
    link: /zh-Hans/guide/connect/
  - icon: i-lucide-monitor-smartphone
    title: Linux、Windows 与 macOS
    details: Linux 支持 runc、gVisor 与 Kata，同时覆盖 Windows 和 macOS 节点。
    link: /zh-Hans/guide/deploy/support-matrix
  - icon: i-lucide-bot
    title: 为 Agent 而生
    details: 内置面向编码 Agent 的 rcctl 工作流与 Agent Skills。
    link: /zh-Hans/guide/deploy/installation
quickstart:
  title: 从零拉起第一台 Workspace
  lead: 镜像一次仓库、分出独立 Worktree，连上离开后依然持续运行的 Workspace。
  link:
    text: 阅读快速开始
    link: /zh-Hans/guide/get-started/quick-start
  steps:
    - label: 安装 rcctl
      command: brew install --cask nekomeowww/rc/rcctl
    - label: 镜像仓库
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc --storage-class csi-hostpath-sc
    - label: 分出 Worktree
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
    - label: 创建 Workspace
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest --storage-class csi-hostpath-sc
    - label: 挂载 Worktree
      command: rcctl workspace mount worktree rc-dev --workspace dev --path rc
    - label: 运行、断开、随时回来
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
connectTitle: 用你顺手的工具直接连。
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: 通过 Kubernetes API 管理开发机并执行命令。
    link: /zh-Hans/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: 经由 mTLS 网关使用标准 OpenSSH、SFTP 与远程编辑器。
    link: /zh-Hans/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: 把现有 E2B SDK 代码直接指向网关即可使用。
    link: /zh-Hans/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: 经由网关接入 execd，驱动隔离沙箱。
    link: /zh-Hans/guide/connect/opensandbox
    badge: ":44772"
footer:
  tagline: 软件工厂的基础构件，运行在你自己的 Kubernetes 集群上。
  navLabel: 页脚
  links:
    - text: 指南
      link: /zh-Hans/guide/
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
  license: 基于 Apache License 2.0 发布。使用
  theme: Project AIRI VitePress 主题构建。
---
