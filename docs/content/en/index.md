---
layout: home
title: rc
hero:
  kicker: Kubernetes-native · Apache-2.0
  title: The building blocks
  accent: of a software factory
  tagline: rc is a remote computer on Kubernetes—giving developers and coding agents persistent, high-performance, scalable development environments, sandboxes, and RL environments.
  install: brew install --cask nekomeowww/rc/rcctl
  figureLabel: A software factory running on a Kubernetes cluster. A Repository mirror feeds Worktree clones and shared Environment layers into bays of running Workspaces behind a single mTLS gateway. Scrolling zooms out to show many pipelines scaling across the cluster.
story:
  stats:
    repositories: Repositories
    worktrees: Worktrees
    workspaces: Workspaces
    agents: Active agents
  things:
    repository:
      title: Repository
      body: A Git remote mirrored once into a cluster volume. Every Worktree clones from this local copy.
    worktree:
      title: Worktree
      body: An independent volume clone of the Repository on its own branch. Each lit band marks a commit pushed from its Workspace.
    environment:
      title: Environment
      body: A toolchain built once into OCI layers and shared read-only across every Workspace that uses it.
    layers:
      title: Environment layers
      body: Shared read-only toolchain layers mounted into this Workspace.
    workspace:
      title: Workspace
      body: A persistent remote machine with its own home directory, credentials, and supervised processes. Each color represents its isolation runtime.
    agent:
      title: Agent
      body: A coding agent. Not pinned to any single Workspace—attach it wherever a task runs, and discard the Workspace when finished.
    feature:
      title: Workspace feature
      body: Optional capabilities—Docker, GPUs, or LXCFS—attached wherever the chosen runtime supports them.
    device:
      title: Device
      body: An iOS Simulator launched from a Workspace with live screen streaming and command control. One Workspace can run several (experimental).
    gateway:
      title: Gateway
      body: A single mTLS entry point routing SSH, E2B SDK, and OpenSandbox SDK traffic directly to each Workspace.
  chapters:
    - id: repository
      kicker: 01 · Repository
      title: Mirror a repository once
      body: rc mirrors the Git remote into a cluster volume once. Every checkout after that reads from the local copy—never re-cloning over the network.
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc
      link:
        text: Repositories and Worktrees
        link: /en/guide/get-started/concepts
    - id: worktree
      kicker: 02 · Worktree
      title: Clone a Worktree per branch
      body: Each Worktree is an independent volume clone of the Repository with its own branch, reflog, and stash—branching in seconds with no network clone.
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
      link:
        text: Manage Worktrees
        link: /en/guide/cli/worktree
    - id: environment
      kicker: 03 · Environment
      title: Build toolchains once
      body: An Environment packages compilers, runtimes, and dependencies into OCI layers. Every Workspace that references it mounts the same read-only layers.
      command: rcctl env build dev --file envspec.yaml --wait
      link:
        text: Environments
        link: /en/guide/environments/
    - id: workspace
      kicker: 04 · Workspace
      title: One Workspace per task, on the runtime it needs
      body: Each Workspace mounts its own Worktree and shared Environment layers, keeps a persistent home and supervised processes, and picks its isolation runtime independently.
      legend: runtimes
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest
      link:
        text: Choose a runtime
        link: /en/guide/deploy/runtimes/
    - id: agent
      kicker: 05 · Agents
      title: Fan out parallel agents, tear down cleanly
      body: Give each task its own Workspace and Worktree so coding agents work side by side without colliding. Delete the Workspace when done and start the next task clean.
      legend: agents
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
      link:
        text: Work in a Workspace
        link: /en/guide/cli/
    - id: device
      kicker: 06 · Devices
      title: Launch devices from a Workspace
      body: A Workspace can spin up multiple Devices such as iOS Simulators. Agents inside the Workspace stream their screens and drive them without holding Kubernetes credentials (experimental).
      link:
        text: Devices
        link: /en/guide/deploy/targets/devices
    - id: features
      kicker: 07 · Features
      title: Attach the capabilities each job needs
      body: Enable features matched to each runtime—run Docker inside a Kata microVM, pass GPUs into gVisor through nvproxy, or isolate /proc on runc with LXCFS.
      link:
        text: Workspace features
        link: /en/guide/deploy/features/gpu
    - id: gateway
      kicker: 08 · Gateway
      title: One entry point for every client
      body: External clients connect through a single mTLS gateway, routing SSH, E2B SDK, and OpenSandbox SDK traffic directly to the requested Workspace.
      link:
        text: Connect to a Workspace
        link: /en/guide/connect/
    - id: field
      kicker: 09 · Your cluster
      title: Scale across every team
      body: Every pipeline is just a handful of declarative Kubernetes resources—replicate it across teams while sharing one controller and gateway on the clusters you already operate.
      link:
        text: Read the quick start
        link: /en/guide/get-started/quick-start
featuresTitle: Runs on the cluster you already have
features:
  - icon: i-lucide-git-branch
    title: Git-native storage
    details: Mirror a repository once, then branch Worktrees in seconds as copy-on-write volume clones.
    link: /en/guide/get-started/concepts
  - icon: i-lucide-box
    title: Persistent Workspaces
    details: Home directories, credentials, and background processes outlive your terminal.
    link: /en/guide/cli/
  - icon: i-lucide-layers
    title: Reusable environments
    details: Build toolchains once and mount them read-only across Workspaces as OCI layers.
    link: /en/guide/environments/
  - icon: i-lucide-plug
    title: Sandbox SDK compatible
    details: Run E2B and OpenSandbox workloads behind one SPIFFE mTLS gateway.
    link: /en/guide/connect/
  - icon: i-lucide-monitor-smartphone
    title: Linux, Windows, macOS
    details: Choose runc, gVisor, Kata, or Sysbox on Linux, plus Windows and macOS nodes.
    link: /en/guide/deploy/support-matrix
  - icon: i-lucide-bot
    title: Agent-ready
    details: First-class rcctl workflows and installable Agent Skills for coding agents.
    link: /en/guide/deploy/installation
quickstart:
  title: From zero to your first Workspace
  lead: Mirror a repository, clone a Worktree, and step into a Workspace. Processes stay alive after you disconnect, ready whenever you return.
  link:
    text: Read the quick start
    link: /en/guide/get-started/quick-start
  steps:
    - label: Install rcctl
      command: brew install --cask nekomeowww/rc/rcctl
    - label: Mirror a repository
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc --storage-class csi-hostpath-sc
    - label: Clone a Worktree
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
    - label: Create a Workspace
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest --storage-class csi-hostpath-sc
    - label: Mount the Worktree
      command: rcctl workspace mount worktree rc-dev --workspace dev --path rc
    - label: Run, detach, reconnect
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
connectTitle: Connect with the tools you already use
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: Manage Workspaces and run commands over the Kubernetes API using your existing kubeconfig.
    link: /en/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: Standard OpenSSH, SFTP, and remote editors routed through the mTLS gateway.
    link: /en/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: Point existing E2B SDK code at rc by changing only the sandbox URL.
    link: /en/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: Connect OpenSandbox clients directly to a Workspace's execd endpoint via the gateway.
    link: /en/guide/connect/opensandbox
    badge: ":44772"
footer:
  navLabel: Footer
  links:
    - text: Guide
      link: /en/guide/get-started/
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
