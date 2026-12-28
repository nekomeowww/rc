---
layout: home
title: rc
hero:
  kicker: Kubernetes 原生 · Apache-2.0
  title: 软件工厂的
  accent: 基础构件
  tagline: rc 是 remote computer，利用 Kubernetes 向开发者和 Agent 提供持久化、高性能、可扩展的开发环境，也可以作为 Sandbox 和 RL env 使用。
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
      body: Repository 的卷克隆，有自己的分支。每一圈亮起的环，都是这条线上的 Agent 顺着挂载线送下来的一次 commit。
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
      body: 一个编码 Agent。它不绑定某个 Workspace，任务需要哪个就通过哪个工作，做完就可以丢掉。
    feature:
      title: Workspace 功能
      body: Docker、GPU 或 LXCFS，挂在运行时支持它的 Workspace 上。
    device:
      title: Device
      body: 由 Workspace 启动的 iOS 模拟器，可以推流屏幕、接收指令。一个 Workspace 可以同时跑多个。实验性功能。
    gateway:
      title: 网关
      body: mTLS 入口。SSH、E2B SDK 和 OpenSandbox SDK 都经由它连到 Workspace。
  chapters:
    - id: repository
      kicker: 01 · Repository
      title: 仓库只镜像一次
      body: rc 把 Git 远端克隆进集群里的一个卷，只做一次。之后的一切都从这份副本读取，不再走网络。
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc
      link:
        text: Repository 与 Worktree
        link: /zh-Hans/guide/get-started/concepts
    - id: worktree
      kicker: 02 · Worktree
      title: 每个分支克隆一个 Worktree
      body: 每个 Worktree 都是 Repository 的卷克隆，有自己的分支、reflog 和 stash。开新分支不需要再从网络克隆一次。
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
      link:
        text: 管理 Worktree
        link: /zh-Hans/guide/cli/worktree
    - id: environment
      kicker: 03 · Environment
      title: 工具链只构建一次
      body: Environment 把编译器、运行时和软件包构建成 OCI 层。用它的每个 Workspace 拿到的都是同一套层。
      command: rcctl env build dev --file envspec.yaml --wait
      link:
        text: Environment
        link: /zh-Hans/guide/environments/
    - id: workspace
      kicker: 04 · Workspace
      title: 每条线一个 Workspace，跑在它需要的运行时上
      body: 每个 Workspace 挂载自己的 Worktree，拿到 Environment 的层，保留自己的 home 和进程。隔离方式按 Workspace 选。
      legend: runtimes
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest
      link:
        text: 选择运行时
        link: /zh-Hans/guide/deploy/runtimes/
    - id: agent
      kicker: 05 · Agent
      title: Agent 想开多少开多少，用完就丢
      body: 每个任务一个 Workspace，挂着自己的 Worktree，多个 Agent 并行工作也不会共用工作区。任务做完，删掉 Workspace，下一个任务从干净的环境开始。
      legend: agents
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
      link:
        text: 在 Workspace 里工作
        link: /zh-Hans/guide/cli/
    - id: device
      kicker: 06 · Device
      title: 从 Workspace 启动设备
      body: 一个 Workspace 可以启动多个 Device，比如 iOS 模拟器。那里的 Agent 可以操控它们、看到它们的屏幕，而不需要 Kubernetes 凭据。实验性功能。
      link:
        text: Device
        link: /zh-Hans/guide/deploy/targets/devices
    - id: features
      kicker: 07 · 功能
      title: 工作需要什么，就挂上什么
      body: 每个 Workspace 都能挂上它的运行时支持的功能。Docker 跑在 Kata 微虚拟机里，GPU 通过 nvproxy 进入 gVisor，LXCFS 让 runc Workspace 有自己的 /proc。
      link:
        text: Workspace 功能
        link: /zh-Hans/guide/deploy/features/gpu
    - id: gateway
      kicker: 08 · 网关
      title: 所有工具，一个入口
      body: 客户端都经由同一个 mTLS 网关连到 Workspace。SSH、E2B SDK 和 OpenSandbox SDK 各自到达它们请求的那个 Workspace。
      link:
        text: 连接 Workspace
        link: /zh-Hans/guide/connect/
    - id: field
      kicker: 09 · 你的集群
      title: 然后给每个团队都来一套
      body: 一套配置只是几个 Kubernetes 资源，团队要多少就可以铺多少。同一个集群里的配置共用它的控制器和网关，跑在你已有的集群上。
      link:
        text: 阅读快速开始
        link: /zh-Hans/guide/get-started/quick-start
featuresTitle: 装进你现有的集群，不用另起一套平台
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
  title: 从零到第一个 Workspace
  lead: 镜像仓库、分出 Worktree、进入 Workspace。断开之后它还在运行，随时回来接着用。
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
connectTitle: 用你已经在用的工具连进来
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: 走 Kubernetes API，用你现有的 kubeconfig 管理 Workspace、执行命令。
    link: /zh-Hans/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: 标准的 OpenSSH、SFTP 和远程编辑器，经 mTLS 网关进入。
    link: /zh-Hans/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: 改一下现有 E2B SDK 代码里的地址，就能指向 rc。
    link: /zh-Hans/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: OpenSandbox 客户端经网关连到 Workspace 里的 execd。
    link: /zh-Hans/guide/connect/opensandbox
    badge: ":44772"
footer:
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
