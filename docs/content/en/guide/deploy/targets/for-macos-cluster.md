# macOS (Virtual Kubelet)

This page helps you run <TechMacOS /> (Darwin) <RcWorkspace>Workspaces</RcWorkspace> as virtual machines on a <KubernetesNode>node</KubernetesNode> provided by the [`agoda-com/macOS-vz-kubelet`](https://github.com/agoda-com/macOS-vz-kubelet) Virtual Kubelet provider. The [Support Matrix](../support-matrix.md) lists macOS as Beta.

macOS-vz-kubelet is a Virtual Kubelet provider: each of its <KubernetesPod>Pods</KubernetesPod> is a macOS virtual machine on a Mac host. The `rc` manager still runs on <TechLinux />. A Workspace with `spec.os: darwin` is scheduled on the macOS virtual kubelet node, uses macOS paths, and talks to `rc-kube` in the guest through Pod exec. Use this when you need Xcode, the iOS Simulator, or other macOS-only tools.

`rc` treats the provider as a virtual machine, not as a Darwin container runtime:

- The first container image is a macOS VM OCI artifact.
- Persistent Workspace home data is a node-local host directory that VirtioFS shares into the guest.
- A `postStart` hook starts the guest `rc-kube` supervisor.
- The Pod omits `spec.os`, which admits only Linux and Windows, and is scheduled by `kubernetes.io/os: darwin` instead.

## Prerequisites

- A Mac host that runs macOS-vz-kubelet and is registered as a <KubernetesNode>node</KubernetesNode>. The provider must support exec `postStart` hooks and exact <Kubernetes /> argv.
- A macOS VM image with an arm64 `rc-kube` binary at `/usr/local/bin/rc-kube`.
- The guest <TechSSH /> user can run that file and write the VirtioFS share at `/Volumes/My Shared Files/home`.

## Build `rc-kube` into the VM image

Build the macOS binary from a checkout:

```sh
make build-darwin
```

Install `bin/darwin-arm64/rc-kube` into the VM image at `/usr/local/bin/rc-kube` and make it executable.

`rc` sets `MACOS_VZ_KUBERNETES_EXEC_ARGV=1` in the VM container. This turns on exact argv in the provider and keeps the provider's older line-oriented hook behavior for other <KubernetesPod>Pods</KubernetesPod>.

## Configure the manager

Set two values: the default macOS VM image and the host directory for <RcWorkspace /> homes.

With <TechHelm />:

```yaml
managerConfig:
  config:
    runtime:
      darwinRunnerImage: registry.example.com/team/macos-xcode:26.3
      darwinWorkspaceRoot: /Users/user/.local/share/rc/workspaces
```

With the Kustomize manifests, set the environment variables on the manager container:

```yaml
env:
  - name: RC_DARWIN_RUNNER_IMAGE
    value: registry.example.com/team/macos-xcode:26.3
  - name: RC_DARWIN_WORKSPACE_ROOT
    value: /Users/user/.local/share/rc/workspaces
```

The root is a path on the macOS-vz-kubelet host, not in the manager <KubernetesPod />. Each Workspace gets `<root>/<namespace>/<workspace>`, created with `DirectoryOrCreate`.

> [!IMPORTANT]
> Keep Darwin Workspaces pinned to the <KubernetesNode>node</KubernetesNode> that owns this directory. The home data exists only on that host.

## Create and use a Workspace

For a <KubernetesNode>node</KubernetesNode> with the default macOS-vz-kubelet taint:

```sh
rcctl -n rc-dev workspace create xcode \
  --os darwin \
  --image registry.example.com/team/macos-xcode:26.3 \
  --node-selector kubernetes.io/hostname=<macos-node> \
  --toleration virtual-kubelet.io/provider=macos-vz:NoSchedule

rcctl -n rc-dev exec xcode -- xcodebuild -version
rcctl -n rc-dev exec --detach xcode -- your-gui-process
```

ServiceAccount token mounting is off by default for Darwin. <RcAgentCredential /> and <RcCredential /> data still reach processes through the `rc` process protocol and do not need <Kubernetes /> volume projection.

## Limits

| Area | Behavior |
| --- | --- |
| Not supported | Darwin <RcWorkspaceEnvironment /> clones, <RcRepository /> and <RcWorktree /> <KubernetesPVC /> mounts, <KubernetesConfigMap /> mounts, <KubernetesSecret /> mounts, and `rcctl workspace port-forward`. The controller reports a condition before it creates a <KubernetesPod /> when one of these is requested. |
| Storage size | Set by the macOS host filesystem. `--size` and `--storage-class` do not apply. |
| Suspend and resume | Deletes and recreates the VM Pod and keeps the shared <RcWorkspace /> home. The VM root filesystem is lost, so install system-wide tools and Xcode and Simulator runtimes in the base VM image. |
| Delete | Does not delete the host directory. An administrator can archive or remove it on the macOS host. |
| Logs | `rcctl logs` uses Pod exec while the Workspace runs. `rc` cannot start a transcript-reader container after the VM Pod is suspended, so resume the Workspace before you read its logs. |

## Next steps

- [Support Matrix](../support-matrix.md): what macOS Workspaces support.
- [Run GUI apps](../../../use-cases/run-gui-apps.md): drive desktop applications in a Workspace.
- [Command Line Interface](../../cli/README.md): exec, logs, and processes.
