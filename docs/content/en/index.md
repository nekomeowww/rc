---
layout: home
title: rc
hero:
  kicker: Kubernetes-native · Apache-2.0
  title: The building blocks
  accent: of a software factory
  tagline: rc is a remote computer. It uses Kubernetes to give developers and agents persistent, high-performance, scalable development environments, and can also serve as a sandbox and RL env.
  install: brew install --cask nekomeowww/rc/rcctl
  figureLabel: A factory floor on one Kubernetes cluster. A Repository machine feeds a Worktree cloner and an Environment press, which fill bays of running Workspaces behind a gateway. Scrolling zooms out until many such production lines fill the cluster.
story:
  stats:
    repositories: Repositories
    worktrees: Worktrees
    workspaces: Workspaces
    agents: Agents at work
  things:
    repository:
      title: Repository
      body: A Git remote mirrored once into a volume in the cluster. Every Worktree is cloned from it.
    worktree:
      title: Worktree
      body: A volume clone of the Repository with its own branch. Each lit band is a commit the lane's agent sent down the mount.
    environment:
      title: Environment
      body: A toolchain built once into OCI layers and shared by every Workspace that uses it.
    layers:
      title: Environment layers
      body: The same toolchain layers, mounted into this Workspace.
    workspace:
      title: Workspace
      body: A persistent machine with a home directory, credentials, and processes. Its colour is its runtime.
    agent:
      title: Agent
      body: A coding agent. It is not tied to one Workspace; it works through whichever one its task needs, and can be thrown away when the task is done.
    feature:
      title: Workspace feature
      body: Docker, a GPU, or LXCFS, attached to the Workspace whose runtime supports it.
    device:
      title: Device
      body: An iOS Simulator started by a Workspace, which streams its screen and takes commands. One Workspace can run several. Experimental.
    gateway:
      title: Gateway
      body: The mTLS front door. SSH, the E2B SDK, and the OpenSandbox SDK reach Workspaces through it.
  chapters:
    - id: repository
      kicker: 01 · Repository
      title: Mirror a repository once
      body: rc clones the Git remote into a volume in the cluster one time. Everything after this reads from that copy, not from the network.
      command: rcctl repo clone https://github.com/nekomeowww/rc.git --name rc
      link:
        text: Repositories and Worktrees
        link: /en/guide/get-started/concepts
    - id: worktree
      kicker: 02 · Worktree
      title: Clone a Worktree for each branch
      body: Each Worktree is a volume clone of the Repository with its own branch, reflog, and stash. A new branch needs no second network clone.
      command: rcctl worktree add --repo rc --name rc-dev --branch feat/demo
      link:
        text: Manage Worktrees
        link: /en/guide/cli/worktree
    - id: environment
      kicker: 03 · Environment
      title: Build the toolchain once
      body: An Environment builds compilers, runtimes, and packages into OCI layers. Every Workspace that uses it gets the same layers.
      command: rcctl env build dev --file envspec.yaml --wait
      link:
        text: Environments
        link: /en/guide/environments/
    - id: workspace
      kicker: 04 · Workspace
      title: A Workspace per lane, on the runtime it needs
      body: Each Workspace mounts its Worktree, takes the Environment layers, and keeps its home and processes. Pick the isolation per Workspace.
      legend: runtimes
      command: rcctl workspace create dev --image ghcr.io/nekomeowww/rc/runner:latest
      link:
        text: Choose a runtime
        link: /en/guide/deploy/runtimes/
    - id: agent
      kicker: 05 · Agents
      title: Run as many agents as you need, then throw them away
      body: Each task gets a Workspace on its own Worktree, so agents work side by side without sharing a working tree. When the task is done, delete the Workspace and start the next one fresh.
      legend: agents
      command: rcctl exec -it --cwd /workspace/rc dev -- sh
      link:
        text: Work in a Workspace
        link: /en/guide/cli/
    - id: device
      kicker: 06 · Devices
      title: Start devices from a Workspace
      body: A Workspace can start several Devices, such as iOS Simulators. Agents there drive them and see their screens, without Kubernetes credentials. Experimental.
      link:
        text: Devices
        link: /en/guide/deploy/targets/devices
    - id: features
      kicker: 07 · Features
      title: Bolt on what the work needs
      body: Each Workspace takes the features its runtime supports. Docker runs inside a Kata microVM, a GPU reaches gVisor through nvproxy, and LXCFS gives a runc Workspace its own /proc.
      link:
        text: Workspace features
        link: /en/guide/deploy/features/gpu
    - id: gateway
      kicker: 08 · Gateway
      title: One way in for every tool
      body: Clients reach Workspaces through one mTLS gateway. SSH, the E2B SDK, and the OpenSandbox SDK each go to the Workspace they ask for.
      link:
        text: Connect to a Workspace
        link: /en/guide/connect/
    - id: field
      kicker: 09 · Your cluster
      title: Then do it for every team
      body: A setup is a few Kubernetes resources, so you can stamp out as many as your teams need. Setups that share a cluster share its controller and its gateway, on the clusters you already operate.
      link:
        text: Read the quick start
        link: /en/guide/get-started/quick-start
featuresTitle: Runs on the cluster you already have
features:
  - icon: i-lucide-git-branch
    title: Git-native storage
    details: Mirror a repository once, then branch Worktrees in seconds as volume clones.
    link: /en/guide/get-started/concepts
  - icon: i-lucide-box
    title: Persistent Workspaces
    details: Home directories, credentials, and background processes outlive your terminal.
    link: /en/guide/cli/
  - icon: i-lucide-layers
    title: Reusable environments
    details: Build toolchains once and share them across Workspaces as OCI layers.
    link: /en/guide/environments/
  - icon: i-lucide-plug
    title: Sandbox SDK compatible
    details: Run E2B and OpenSandbox workloads behind an mTLS gateway.
    link: /en/guide/connect/
  - icon: i-lucide-monitor-smartphone
    title: Linux, Windows, macOS
    details: Choose runc, gVisor, or Kata on Linux, plus Windows and macOS nodes.
    link: /en/guide/deploy/support-matrix
  - icon: i-lucide-bot
    title: Agent-ready
    details: Built-in rcctl workflows and Agent Skills for coding agents.
    link: /en/guide/deploy/installation
quickstart:
  title: From zero to your first Workspace
  lead: Mirror a repository, branch a Worktree, and step into a Workspace. It keeps running after you disconnect, so you can come back to it.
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
connectTitle: Connect with the tools you already use
connect:
  - icon: i-lucide-terminal
    title: rcctl
    details: Manage Workspaces and run commands over the Kubernetes API, with the kubeconfig you already have.
    link: /en/guide/cli/
    badge: kubeconfig
  - icon: i-lucide-key-round
    title: SSH
    details: Plain OpenSSH, SFTP, and remote editors, through the mTLS gateway.
    link: /en/guide/operate/security/sandbox-gateway
    badge: ":2222"
  - icon: i-lucide-cloud
    title: E2B SDK
    details: Change the address in existing E2B SDK code to point it at rc.
    link: /en/guide/connect/e2b
    badge: ":49983"
  - icon: i-lucide-package-open
    title: OpenSandbox SDK
    details: OpenSandbox clients reach execd in a Workspace through the gateway.
    link: /en/guide/connect/opensandbox
    badge: ":44772"
footer:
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
