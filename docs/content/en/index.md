---
layout: home
title: rc
hero:
  kicker: Kubernetes-native · Apache-2.0
  title: The building blocks
  accent: of a software factory.
  tagline: Persistent workspaces and agent sandboxes, composed from Kubernetes resources.
  install: brew install --cask nekomeowww/rc/rcctl
  figureLabel: A Repository branches into two Worktrees, which feed an Environment and a Workspace that an agent drives, all on one Kubernetes cluster.
blocks:
  repository: Repository
  worktreeA: Worktrees
  environment: Environment
  workspace: Workspace
  agent: Agent
featuresTitle: One controller, a few CRDs, and a CLI.
features:
  - icon: i-lucide-git-branch
    title: Git-native storage
    details: Mirror once. Branch Worktrees as volume clones.
    link: /en/guide/get-started/concepts
  - icon: i-lucide-box
    title: Persistent Workspaces
    details: Home, credentials, and processes outlive the terminal.
    link: /en/guide/cli/
  - icon: i-lucide-layers
    title: Reusable environments
    details: Build toolchains once, reuse them as OCI layers.
    link: /en/guide/environments/
  - icon: i-lucide-plug
    title: Sandbox SDK compatible
    details: E2B and OpenSandbox protocols behind an mTLS gateway.
    link: /en/guide/connect/
  - icon: i-lucide-monitor-smartphone
    title: Linux, Windows, macOS
    details: runc, gVisor, or Kata, plus Windows and macOS nodes.
    link: /en/guide/deploy/support-matrix
  - icon: i-lucide-bot
    title: Agent-ready
    details: rcctl workflows and Agent Skills for coding agents.
    link: /en/guide/deploy/installation
quickstart:
  title: Zero to a running agent
  lead: Mirror once, branch a Worktree, and attach to a Workspace that keeps running after you leave.
  link:
    text: Read the quick start
    link: /en/guide/get-started/quick-start
  steps:
    - label: Install rcctl
      command: brew install --cask nekomeowww/rc/rcctl
    - label: Mirror a repository
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc --storage-class csi-hostpath-sc
    - label: Branch a Worktree
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
    - label: Create a Workspace
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest --storage-class csi-hostpath-sc
    - label: Mount the Worktree
      command: rcctl workspace mount worktree rc-dev --workspace dev --path rc
    - label: Run, detach, come back
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
connectTitle: Connect the way your tools already do.
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: The CLI, over the Kubernetes API.
    link: /en/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: OpenSSH through the gateway, over mTLS.
    link: /en/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: Point the e2b SDK at the gateway.
    link: /en/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: Talk to execd through the gateway.
    link: /en/guide/connect/opensandbox
    badge: ":44772"
footer:
  tagline: The building blocks of a software factory, on your own Kubernetes cluster.
  navLabel: Footer
  links:
    - text: Guide
      link: /en/guide/
    - text: Configuration
      link: /en/configuration/
    - text: Security
      link: /en/guide/operate/security/
    - text: Reference
      link: /en/reference/
    - text: Changelog
      link: /en/changelog
    - text: GitHub
      link: https://github.com/nekomeowww/rc
  license: Released under the Apache License 2.0. Built with
  theme: the Project AIRI VitePress theme.
---
