# Windows (Virtual Kubelet)

Interactive-desktop <TechWindows /> <RcWorkspace>Workspaces</RcWorkspace> run inside Hyper-V virtual machines through the [`hyperv-vk`](https://github.com/LemonNekoGH/hyperv-vk) Virtual Kubelet provider. `hyperv-vk` registers a Windows Hyper-V host as a <Kubernetes /> <KubernetesNode>node</KubernetesNode> while the `rc` <RcManager>manager</RcManager> remains on <TechLinux />. Workspaces set `spec.os: windows` and target `virtual-kubelet.io/provider=hyperv` when desktop capture, GUI automation, or Hyper-V GPU Partitioning (GPU-P) is needed; for headless builds with <RcRepository />/<RcWorktree /> mounts or <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment>, use [Windows 11](for-windows-11-cluster.md) (Windows containers).

## How it differs from Windows containers {#how-it-differs-from-windows-containers}

- **VM & disk:** Each <KubernetesPod /> is a Generation 2 Windows VM backed by a per-Pod differencing VHDX over a read-only golden template.
- **Interactive session 1:** `rc-kube.exe run --container=rc-kube` executes inside interactive desktop session 1 (`AutoAdminLogon` plus a Task Scheduler task with `-LogonType Interactive -AtLogOn`), enabling DWM/DXGI desktop capture, GUI automation, and optional Hyper-V GPU-P.
- **No cluster volumes:** `rc` does not create a home <KubernetesPVC /> for Hyper-V VM <RcWorkspace>Workspaces</RcWorkspace> because Virtual Kubelet VM <KubernetesNode>nodes</KubernetesNode> do not mount cluster volumes. When targeting `virtual-kubelet.io/provider=hyperv`, `rc` also omits Kubernetes PVC and `emptyDir` volumes from the Pod spec.
- **Standard Windows control contract:** `rcctl exec`, `rcctl logs` (while running), resident `spec.services`, and `rcctl workspace port-forward` operate over the standard Windows `rc-kube.exe` named pipe (`\\.\pipe\rc-kube`).

## Prerequisites {#prerequisites}

1. A <TechWindows /> Hyper-V host running `hyperv-vk` (see the [`hyperv-vk` repository](https://github.com/LemonNekoGH/hyperv-vk) for golden template VHDX creation and WinSW service setup).
2. Matching `rc-kube.exe` and `rc-vm-exec.exe` binaries placed in `C:\rc\bin` inside the sealed, read-only template VHDX.
3. The `hyperv-vk` <KubernetesNode>node</KubernetesNode> registered with:
   - label `kubernetes.io/os=windows`;
   - label `virtual-kubelet.io/provider=hyperv`;
   - taint `virtual-kubelet.io/provider=hyperv:NoSchedule`.
4. A default Windows image configured on the manager (`managerConfig.config.runtime.windowsRunnerImage` in <TechHelm />, or `--windows-runner-image` / `RC_WINDOWS_RUNNER_IMAGE`), or `--image` passed per <RcWorkspace />.

## Create and use a Workspace {#create-and-use-a-workspace}

Omit `--size` and `--storage-class`:

```sh
rcctl -n rc-dev workspace create win-desktop \
  --os windows \
  --image hyperv/win11:base \
  --node-selector virtual-kubelet.io/provider=hyperv \
  --toleration virtual-kubelet.io/provider=hyperv:NoSchedule

rcctl -n rc-dev exec win-desktop -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
rcctl -n rc-dev exec --detach win-desktop -- your-gui-app.exe
```

- **Pinning to one host:** Add `--node-selector kubernetes.io/hostname=<hyperv-node>` alongside `--toleration` to target a specific Hyper-V <KubernetesNode>node</KubernetesNode>.
- **Credentials & tokens:** <KubernetesServiceAccount /> token mounting is disabled by default for Hyper-V VM Workspaces; <RcAgentCredential /> and <RcCredential /> data are delivered over the `rc` process protocol without <Kubernetes /> volume projection.

## Configure GPU Partitioning {#configure-gpu-partitioning}

On hosts with a partitionable GPU, `hyperv-vk` running with `--gpu-partition=auto` attaches GPU-P automatically. Override GPU-P per <RcWorkspace /> via `spec.podMetadata.annotations`:

| Annotation | Values | Default |
| --- | --- | --- |
| `hyperv.rc.ayaka.io/gpu-partition` | `auto`, `on`, `off` | the node's `--gpu-partition` |
| `hyperv.rc.ayaka.io/gpu-instance-path` | Host GPU instance path | auto-detect |
| `hyperv.rc.ayaka.io/gpu-low-mmio-gb` | integer `1`-`4` | `1` |
| `hyperv.rc.ayaka.io/gpu-high-mmio-gb` | integer `1`-`64` | `8` |
| `hyperv.rc.ayaka.io/sync-gpu-drivers` | `true`, `false` | `true` |

> [!WARNING]
> `spec.podMetadata` rejects keys under `rc.ayaka.io` and its subdomains, which includes `hyperv.rc.ayaka.io`. Verify that your `rc` version permits these annotation keys before relying on them.

## Limits {#limits}

| Area | Behavior |
| --- | --- |
| Not supported | <RcWorkspaceEnvironment /> references, <RcRepository /> and <RcWorktree /> <KubernetesCSI /> <KubernetesPVC /> mounts, <KubernetesConfigMap /> volume mounts, <KubernetesSecret /> volume mounts, `--docker`, and `--warm-pool`. Both `rcctl` and the controller reject them before a <KubernetesPod /> is created. |
| Storage flags | `--size`, `--storage-class`, and `--volume-mode` do not apply. Each Pod's root disk is a node-local differencing VHDX that `hyperv-vk` manages. |
| Suspend, replace, or delete | Deletes the VM and its differencing VHDX. Local disk changes are lost unless you sync them elsewhere. |
| Logs | `rcctl logs` reads transcripts through Pod exec while the VM runs. `rc` cannot start a transcript-reader Pod after suspension, so resume the <RcWorkspace /> before you read its logs. |

## Next steps {#next-steps}

- [Windows 11](for-windows-11-cluster.md): Windows containers with PVC mounts and Environments.
- [Run GUI apps](../../../use-cases/run-gui-apps.md): drive desktop applications in a Workspace.
- [Support Matrix](../support-matrix.md): feature coverage for Windows Workspaces.
