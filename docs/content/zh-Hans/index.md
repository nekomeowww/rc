---
layout: home
title: rc
hero:
  kicker: Kubernetes 原生 · Apache-2.0
  title: 软件工厂的
  accent: 基础构件。
  tagline: 由 Kubernetes 资源组合而成的持久化 Workspace 与 Agent 沙箱。
  install: brew install --cask nekomeowww/rc/rcctl
  figureLabel: 一个 Repository 分支出两个 Worktree，它们汇入一个 Environment 和一个由 Agent 驱动的 Workspace，全部运行在同一个 Kubernetes 集群上。
blocks:
  repository: Repository
  worktreeA: Worktree
  environment: Environment
  workspace: Workspace
  agent: Agent
featuresTitle: 一个控制器、几个 CRD、一个 CLI。
features:
  - icon: i-lucide-git-branch
    title: Git 原生存储
    details: 只镜像一次，以卷克隆的方式分支 Worktree。
    link: /zh-Hans/guide/get-started/concepts
  - icon: i-lucide-box
    title: 持久化 Workspace
    details: home、凭据和进程，关掉终端也不会丢。
    link: /zh-Hans/guide/cli/
  - icon: i-lucide-layers
    title: 可复用的环境
    details: 工具链只构建一次，以 OCI 层复用。
    link: /zh-Hans/guide/environments/
  - icon: i-lucide-plug
    title: 兼容沙箱 SDK
    details: 在 mTLS 网关之后提供 E2B 与 OpenSandbox 协议。
    link: /zh-Hans/guide/connect/
  - icon: i-lucide-monitor-smartphone
    title: Linux、Windows 与 macOS
    details: runc、gVisor 或 Kata，以及 Windows 和 macOS 节点。
    link: /zh-Hans/guide/deploy/support-matrix
  - icon: i-lucide-bot
    title: 为 Agent 准备
    details: 为编码 Agent 准备的 rcctl 工作流与 Agent Skills。
    link: /zh-Hans/guide/deploy/installation
quickstart:
  title: 从零到一个运行中的 Agent
  lead: 镜像一次，分支一个 Worktree，再连接到一个你离开后仍在运行的 Workspace。
  link:
    text: 阅读快速开始
    link: /zh-Hans/guide/get-started/quick-start
  steps:
    - label: 安装 rcctl
      command: brew install --cask nekomeowww/rc/rcctl
    - label: 镜像一个仓库
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc --storage-class csi-hostpath-sc
    - label: 分支一个 Worktree
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
    - label: 创建 Workspace
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest --storage-class csi-hostpath-sc
    - label: 挂载 Worktree
      command: rcctl workspace mount worktree rc-dev --workspace dev --path rc
    - label: 运行、断开、回来继续
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
connectTitle: 用你熟悉的工具连接。
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: 基于 Kubernetes API 的 CLI。
    link: /zh-Hans/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: 经由网关、基于 mTLS 的 OpenSSH。
    link: /zh-Hans/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: 把 e2b SDK 指向网关。
    link: /zh-Hans/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: 经由网关与 execd 通信。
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
