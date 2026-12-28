# Use cases

Whether you are running desktop apps for Computer Use agents, serving coding sandboxes over E2B or OpenSandbox, or standardizing toolchains across a team, pick the guide that matches what you want to build on `rc`.

These guides assume you already have a cluster running `rc`. If you are starting from scratch, follow [Installation](../guide/deploy/installation.md) and the [Quick start](../guide/get-started/quick-start.md) first.

## Pick a guide

| What you want to do | Where to start |
| --- | --- |
| Run desktop apps, headless browsers, or Computer Use with AUV on <TechLinux /> | [Run GUI applications](run-gui-apps.md) |
| Run Electron or other GUI apps on native <TechWindows /> | [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md) |
| Build an agent platform on the `e2b` or `opensandbox` SDKs | [Protocols & SDKs](../guide/connect/README.md) ([SSH](../guide/connect/ssh.md), [E2B](../guide/connect/e2b.md), [OpenSandbox](../guide/connect/opensandbox.md)) |
| Share reproducible toolchains across <RcWorkspace>Workspaces</RcWorkspace> | [Environments](../guide/environments/README.md) |
| Work with <TechGit /> mirrors, <RcWorktree>Worktrees</RcWorktree>, and supervised processes from a terminal | [Command Line Interface](../guide/cli/README.md) |
| Run Workspaces on <TechMacOS /> or Windows <KubernetesNode>nodes</KubernetesNode> | [macOS (Virtual Kubelet)](../guide/deploy/targets/for-macos-cluster.md), [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md), [Windows Hyper-V VMs](../guide/deploy/targets/for-windows-hyperv-cluster.md) |

## Next steps

- [Concepts](../guide/get-started/concepts.md): how the core `rc` resources fit together.
- [Support matrix](../guide/deploy/support-matrix.md): feature coverage and maturity across platforms and runtimes.
