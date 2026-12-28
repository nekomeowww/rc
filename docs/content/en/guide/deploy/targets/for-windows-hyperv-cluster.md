# Windows (Virtual Kubelet)

This page helps you run <TechWindows /> <RcWorkspace>Workspaces</RcWorkspace> with a full interactive desktop inside Hyper-V virtual machines, through the [`hyperv-vk`](https://github.com/LemonNekoGH/hyperv-vk) Virtual Kubelet provider.

`hyperv-vk` registers a Windows Hyper-V host as a <Kubernetes /> <KubernetesNode>node</KubernetesNode>. The `rc` manager still runs on <TechLinux />. The Workspace keeps `spec.os: windows` and selects the Hyper-V node through `virtual-kubelet.io/provider=hyperv` placement. Use this when you need desktop capture, GUI automation, or GPU Partitioning. For fast startup, <RcRepository /> and <RcWorktree /> mounts, or <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> without a desktop, use [Windows 11](for-windows-11-cluster.md) (Windows containers) instead.

## How it differs from Windows containers

- Each <KubernetesPod /> is one Generation 2 Windows VM. Its disk is a per-Pod differencing VHDX on top of a read-only golden template.
- `rc-kube.exe run --container=rc-kube` runs in the guest's interactive desktop session 1 (`AutoAdminLogon` and a Task Scheduler task with `-LogonType Interactive -AtLogOn`). This makes DWM/DXGI desktop capture, GUI automation, and optional Hyper-V GPU Partitioning (GPU-P) possible.
- `rc` does not create a home <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC> (PVC) for these <RcWorkspace>Workspaces</RcWorkspace>, because Virtual Kubelet VM <KubernetesNode>nodes</KubernetesNode> do not mount cluster volumes. When a Windows Workspace targets `virtual-kubelet.io/provider=hyperv`, `rc` also leaves Kubernetes PVC and `emptyDir` volumes out of the Pod spec.
- `rcctl exec`, `rcctl logs` (while running), resident `spec.services`, and `rcctl workspace port-forward` work through the standard Windows `rc-kube.exe` named-pipe contract (`\\.\pipe\rc-kube`).

## Prerequisites

1. A <TechWindows /> Hyper-V host that runs `hyperv-vk`. See the [`hyperv-vk` repository](https://github.com/LemonNekoGH/hyperv-vk) for template VHDX creation and the WinSW service setup.
2. Matching `rc-kube.exe` and `rc-vm-exec.exe` binaries in `C:\rc\bin` inside the sealed, read-only template VHDX.
3. The `hyperv-vk` <KubernetesNode>node</KubernetesNode> registers with:
   - the label `kubernetes.io/os=windows`;
   - the label `virtual-kubelet.io/provider=hyperv`;
   - the taint `virtual-kubelet.io/provider=hyperv:NoSchedule`.
4. A default Windows image in the manager (`managerConfig.config.runtime.windowsRunnerImage` with <TechHelm />, or `--windows-runner-image` / `RC_WINDOWS_RUNNER_IMAGE`), or `--image` on each <RcWorkspace />.

## Create and use a Workspace

Do not pass `--size` or `--storage-class`:

```sh
rcctl -n rc-dev workspace create win-desktop \
  --os windows \
  --image hyperv/win11:base \
  --node-selector virtual-kubelet.io/provider=hyperv \
  --toleration virtual-kubelet.io/provider=hyperv:NoSchedule

rcctl -n rc-dev exec win-desktop -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
rcctl -n rc-dev exec --detach win-desktop -- your-gui-app.exe
```

To pin a <RcWorkspace /> to one Hyper-V <KubernetesNode>node</KubernetesNode>, add `--node-selector kubernetes.io/hostname=<hyperv-node>` and keep the `--toleration`.

ServiceAccount token mounting is off by default for Hyper-V VM Workspaces. `AgentCredential` and `Credential` data still reach processes through the `rc` process protocol, without <Kubernetes /> volume projection.

## Configure GPU Partitioning

When the host has a partitionable GPU, `hyperv-vk` in `--gpu-partition=auto` mode attaches GPU-P on its own. To change GPU-P for one <RcWorkspace />, set these <KubernetesPod /> annotations through `spec.podMetadata.annotations`:

| Annotation | Values | Default |
| --- | --- | --- |
| `hyperv.rc.ayaka.io/gpu-partition` | `auto`, `on`, `off` | the node's `--gpu-partition` |
| `hyperv.rc.ayaka.io/gpu-instance-path` | Host GPU instance path | auto-detect |
| `hyperv.rc.ayaka.io/gpu-low-mmio-gb` | integer `1`-`4` | `1` |
| `hyperv.rc.ayaka.io/gpu-high-mmio-gb` | integer `1`-`64` | `8` |
| `hyperv.rc.ayaka.io/sync-gpu-drivers` | `true`, `false` | `true` |

> [!WARNING]
> `spec.podMetadata` rejects keys under `rc.ayaka.io` and its subdomains, and `hyperv.rc.ayaka.io` is one of them. Check that your `rc` version accepts these keys before you rely on them.

## Limits

| Area | Behavior |
| --- | --- |
| Not supported | `WorkspaceEnvironment` references, <RcRepository /> and <RcWorktree /> <KubernetesCSI /> <KubernetesPVC /> mounts, <KubernetesConfigMap /> volume mounts, <KubernetesSecret /> volume mounts, `--docker`, and `--warm-pool`. Both `rcctl` and the controller reject them before a <KubernetesPod /> is created. |
| Storage flags | `--size`, `--storage-class`, and `--volume-mode` do not apply. Each Pod's root disk is a node-local differencing VHDX that `hyperv-vk` manages. |
| Suspend, replace, or delete | Deletes the VM and its differencing VHDX. Local disk changes are lost unless you sync them elsewhere. |
| Logs | `rcctl logs` reads transcripts through Pod exec while the VM runs. `rc` cannot start a transcript-reader Pod after suspension, so resume the <RcWorkspace /> before you read its logs. |

## Next steps

- [Windows 11](for-windows-11-cluster.md): Windows containers with PVC mounts and Environments.
- [Run GUI apps](../../../use-cases/run-gui-apps.md): drive desktop applications in a Workspace.
- [Support Matrix](../support-matrix.md): what Windows Workspaces support.
