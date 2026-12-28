# macOS (Virtual Kubelet)

Darwin (<TechMacOS />) <RcWorkspace>Workspaces</RcWorkspace> run as virtual machines on a Mac host registered through [`agoda-com/macOS-vz-kubelet`](https://github.com/agoda-com/macOS-vz-kubelet) (Beta in the [Support Matrix](../support-matrix.md)). The `rc` <RcManager>manager</RcManager> remains on <TechLinux />; Workspaces with `spec.os: darwin` schedule onto the macOS Virtual Kubelet <KubernetesNode>node</KubernetesNode>, use macOS paths, and communicate with in-guest <RcKube>rc-kube</RcKube> over Pod exec. Use this target for Xcode, the iOS Simulator, and other macOS-only toolchains.

`rc` treats `macOS-vz-kubelet` as a VM provider rather than a Darwin container runtime:

- **VM image:** The first container image is a macOS VM OCI artifact.
- **Persistent home:** Workspace home data lives in a node-local host directory shared into the guest via VirtioFS.
- **Supervisor startup:** A `postStart` hook launches the in-guest `rc-kube` supervisor.
- **Scheduling:** The <KubernetesPod /> omits `spec.os` (Kubernetes admits only `linux` and `windows`) and selects `kubernetes.io/os: darwin` instead.

## Prerequisites {#prerequisites}

- A Mac host running `macOS-vz-kubelet`, registered as a <KubernetesNode>node</KubernetesNode>, with support for exec `postStart` hooks and exact <Kubernetes /> argv.
- A macOS VM image containing an `arm64` `rc-kube` binary at `/usr/local/bin/rc-kube`.
- Guest <TechSSH /> user permissions to execute `/usr/local/bin/rc-kube` and write to the VirtioFS share at `/Volumes/My Shared Files/home`.

## Build `rc-kube` into the VM image {#build-rc-kube-into-the-vm-image}

Build the macOS binary from a checkout, then install `bin/darwin-arm64/rc-kube` at `/usr/local/bin/rc-kube` inside the VM image with execute permissions:

```sh
make build-darwin
```

`rc` injects `MACOS_VZ_KUBERNETES_EXEC_ARGV=1` into the VM container so the provider enables exact argv without altering its default line-oriented hook behavior for other <KubernetesPod>Pods</KubernetesPod>.

## Configure the manager {#configure-the-manager}

Configure the default macOS VM image and the host root directory for <RcWorkspace /> homes.

With <TechHelm />:

```yaml
managerConfig:
  config:
    runtime:
      darwinRunnerImage: registry.example.com/team/macos-xcode:26.3
      darwinWorkspaceRoot: /Users/user/.local/share/rc/workspaces
```

With Kustomize manifests (manager container `env`):

```yaml
env:
  - name: RC_DARWIN_RUNNER_IMAGE
    value: registry.example.com/team/macos-xcode:26.3
  - name: RC_DARWIN_WORKSPACE_ROOT
    value: /Users/user/.local/share/rc/workspaces
```

`darwinWorkspaceRoot` is a path on the `macOS-vz-kubelet` host, not inside the manager <KubernetesPod />. Each Workspace receives `<root>/<namespace>/<workspace>` via `DirectoryOrCreate`.

> [!IMPORTANT]
> Keep Darwin Workspaces pinned to the <KubernetesNode>node</KubernetesNode> that owns this directory. Home data exists only on that host.

## Create and use a Workspace {#create-and-use-a-workspace}

Targeting a <KubernetesNode>node</KubernetesNode> with the default `macOS-vz-kubelet` taint:

```sh
rcctl -n rc-dev workspace create xcode \
  --os darwin \
  --image registry.example.com/team/macos-xcode:26.3 \
  --node-selector kubernetes.io/hostname=<macos-node> \
  --toleration virtual-kubelet.io/provider=macos-vz:NoSchedule

rcctl -n rc-dev exec xcode -- xcodebuild -version
rcctl -n rc-dev exec --detach xcode -- your-gui-process
```

By default, <KubernetesServiceAccount /> token mounting is disabled on Darwin. <RcAgentCredential /> and <RcCredential /> data are delivered over the `rc` process protocol and do not require <Kubernetes /> volume projection.

## Limits {#limits}

| Area | Behavior |
| --- | --- |
| Not supported | Darwin <RcWorkspaceEnvironment /> clones, <RcRepository /> and <RcWorktree /> <KubernetesPVC /> mounts, <KubernetesConfigMap /> mounts, <KubernetesSecret /> mounts, and `rcctl workspace port-forward`. The controller reports a condition before it creates a <KubernetesPod /> when one of these is requested. |
| Storage size | Set by the macOS host filesystem. `--size` and `--storage-class` do not apply. |
| Suspend and resume | Deletes and recreates the VM Pod and keeps the shared <RcWorkspace /> home. The VM root filesystem is lost, so install system-wide tools and Xcode and Simulator runtimes in the base VM image. |
| Delete | Does not delete the host directory. An administrator can archive or remove it on the macOS host. |
| Logs | `rcctl logs` uses Pod exec while the Workspace runs. `rc` cannot start a transcript-reader container after the VM Pod is suspended, so resume the Workspace before you read its logs. |

## Next steps {#next-steps}

- [Support Matrix](../support-matrix.md): feature coverage for macOS Workspaces.
- [Run GUI apps](../../../use-cases/run-gui-apps.md): drive desktop applications inside a Workspace.
- [Command Line Interface](../../cli/README.md): exec, logs, and process management.
