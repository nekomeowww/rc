# Windows Hyper-V VM Workspaces with hyperv-vk

rc can schedule a full interactive Windows desktop Workspace onto a Hyper-V host
registered through the standalone
[`hyperv-vk`](https://github.com/LemonNekoGH/hyperv-vk) Virtual Kubelet
provider. The manager remains on Linux. The Workspace keeps `spec.os: windows`
and selects the Hyper-V node through `virtual-kubelet.io/provider=hyperv`
placement.

This complements native [Windows Workspaces](for-windows-11-cluster.md) on
Windows container nodes:

- each Pod maps 1:1 to a Generation 2 Windows VM backed by a per-Pod
  differencing VHDX from a read-only golden template;
- `rc-kube.exe run --container=rc-kube` runs inside the guest's Interactive Desktop Session 1
  (`AutoAdminLogon` + Task Scheduler `-LogonType Interactive -AtLogOn`),
  enabling DWM/DXGI desktop capture, GUI automation, and optional Hyper-V GPU
  Partitioning (GPU-P);
- `rc` skips Home PersistentVolumeClaim (PVC) creation—a PVC is a Kubernetes
  storage request that attaches a cluster-managed persistent disk to a
  container, which Virtual Kubelet VM nodes do not mount—and omits Kubernetes
  PVC/emptyDir volumes from the Pod spec when a Windows Workspace targets
  `virtual-kubelet.io/provider=hyperv`;
- `rcctl exec`, `rcctl logs` (while running), resident `spec.services`, and
  `rcctl workspace port-forward` work through the standard Windows `rc-kube.exe`
  named-pipe contract (`\\.\pipe\rc-kube`).

## Requirements

1. Provision a Windows Hyper-V host running `hyperv-vk` (see the
   [`hyperv-vk` repository](https://github.com/LemonNekoGH/hyperv-vk) for
   template VHDX creation and WinSW service setup).
2. Stage matching `rc-kube.exe` and `rc-vm-exec.exe` binaries in `C:\rc\bin`
   inside the sealed read-only template VHDX.
3. Ensure the `hyperv-vk` node registers with:
   - `kubernetes.io/os=windows`
   - `virtual-kubelet.io/provider=hyperv`
   - taint `virtual-kubelet.io/provider=hyperv:NoSchedule`
4. Configure `--windows-runner-image` / `RC_WINDOWS_RUNNER_IMAGE` on the manager
   or pass `--image` on each Workspace.

## Create and use a Workspace

Create a Hyper-V VM Workspace without specifying `--size` or `--storage-class`:

```sh
rcctl -n rc-dev workspace create win-desktop \
  --os windows \
  --image hyperv/win11:base \
  --node-selector virtual-kubelet.io/provider=hyperv \
  --toleration virtual-kubelet.io/provider=hyperv:NoSchedule

rcctl -n rc-dev exec win-desktop -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
rcctl -n rc-dev exec --detach win-desktop -- your-gui-app.exe
```

To pin a Workspace to a specific Hyper-V node, combine
`--node-selector kubernetes.io/hostname=<hyperv-node>` with
`--toleration virtual-kubelet.io/provider=hyperv:NoSchedule`.

### Optional GPU-P Pod annotations

When the host exposes a partitionable GPU, `hyperv-vk` attaches GPU-P
automatically in `--gpu-partition=auto` mode. Override per-Workspace GPU-P
behavior via `spec.podMetadata.annotations`:

| Annotation | Values | Default |
| --- | --- | --- |
| `hyperv.rc.ayaka.io/gpu-partition` | `auto`, `on`, `off` | node `--gpu-partition` |
| `hyperv.rc.ayaka.io/gpu-instance-path` | Host GPU instance path | auto-detect |
| `hyperv.rc.ayaka.io/gpu-low-mmio-gb` | integer `1`–`4` | `1` |
| `hyperv.rc.ayaka.io/gpu-high-mmio-gb` | integer `1`–`64` | `8` |
| `hyperv.rc.ayaka.io/sync-gpu-drivers` | `true`, `false` | `true` |

Service-account token mounting defaults off for Hyper-V VM Workspaces.
`AgentCredential` and `Credential` data still travel through the `rc` process
protocol without Kubernetes volume projection.

## Current boundaries

- `WorkspaceEnvironment` references, Repository/Worktree CSI PVC mounts,
  ConfigMap volume mounts, Secret volume mounts, `--docker`, and `--warm-pool`
  are not supported on Hyper-V VM Workspaces. Both `rcctl` and the controller
  reject them explicitly before creating a Pod.
- `--size`, `--storage-class`, and `--volume-mode` do not apply because each
  Pod's root disk is a node-local differencing VHDX managed by `hyperv-vk`.
- Suspending, replacing, or deleting a Workspace deletes its VM and differencing
  VHDX, discarding local disk changes unless synced externally.
- `rcctl logs` reads transcripts via Pod exec while the Hyper-V VM Workspace is
  running. Unlike PVC-backed runtimes, rc cannot launch a standalone
  transcript-reader Pod after suspension; resume the Workspace before reading
  logs.
- Use native [Windows Workspaces](for-windows-11-cluster.md) on Windows
  container nodes when you need fast startup, Repository/Worktree CSI PVC
  mounts, or `WorkspaceEnvironment` support without an interactive desktop.
