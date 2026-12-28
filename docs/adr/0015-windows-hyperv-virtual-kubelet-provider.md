---
status: proposed
date: 2026-12-15
decision-makers: rc maintainers
---

# ADR 0015: Schedule full Windows desktop Workspaces with a Hyper-V Virtual Kubelet Provider

## Context

`rc` already runs native Windows Workspaces (`spec.os: windows`) on Windows container nodes using `containerd`, `kubelet`, ConPTY, nested Job Objects, and the owner-restricted named pipe `\\.\pipe\rc-kube` (see [Windows Workspaces](../content/guides/windows-workspaces.md) and [Experimental Windows 11 Kubernetes Worker](../content/guides/experimental-windows-11-worker.md)). For macOS, `rc` models non-container host virtualization by scheduling `spec.os: darwin` Workspaces onto Virtual Kubelet nodes backed by one virtual machine per Pod (see [Darwin Workspaces](../content/guides/darwin-workspaces.md) and [macOS Kubernetes node survey](../research/macos-kubernetes-node-projects.md)).

Ordinary Windows containers do not provide a complete interactive Windows desktop:

1. **No interactive desktop session (Session 1) or compositor.** Container processes execute inside Session 0 without Desktop Window Manager (DWM), DirectX Graphics Infrastructure (DXGI) desktop duplication, or standard interactive shell logon. Community workarounds such as `WinSta0\Default` launchers can start narrow Win32/WPF windows, but do not provide full desktop capture, physical input routing, or hardware-accelerated remote desktop streaming (see [Windows GUI community findings](../research/windows-gui-community-findings.md)).
2. **No shared host GPU acceleration for desktop media codecs.** Desktop automation and remote desktop streaming benefit from hardware video encode/decode (H.264, H.265, AV1) and hardware DWM compositing. Standard Windows containers on desktop Windows hosts lack general-purpose GPU sharing with interactive desktop rendering.
3. **Host OS-build and HNS coupling.** Process-isolated Windows containers require tight host-to-image Windows build alignment and depend on Windows Host Networking Service (HNS) policies that have known edge cases on desktop Windows releases.

`rc` needs a Kubernetes-native way to schedule isolated, full Windows desktop Workspaces—including optional hardware GPU acceleration—without abandoning the existing `Workspace` CRD, `rc-kube.exe` supervisor contract, or `rcctl` workflows.

## Decision

Adopt a standalone **Windows Hyper-V Virtual Kubelet Provider (`hyperv-vk`)** that presents a Hyper-V host as a Kubernetes Node and maps each scheduled `spec.os: windows` Pod 1:1 to an isolated Generation 2 Windows virtual machine.

### 1. Node identity, scheduling boundary, and Pod contract

- `hyperv-vk` runs on a Hyper-V-capable Windows host as a privileged Windows service (for example `LocalSystem` managed by WinSW) so it has Hyper-V administration and VHDX mount permissions without interactive UAC prompts.
- The provider registers a Kubernetes Node with:
  - Labels:
    - `kubernetes.io/os=windows`
    - `kubernetes.io/arch=amd64`
    - `type=virtual-kubelet`
    - `virtual-kubelet.io/provider=hyperv`
    - `hyperv.rc.ayaka.io/gpu-partition=<auto|on|off>`
    - `node.kubernetes.io/exclude-from-external-load-balancers=true`
  - Taint: `virtual-kubelet.io/provider=hyperv:NoSchedule` (configurable via `--taint-key` and `--taint-value`).
- Workspaces opt into Hyper-V VM scheduling by setting `spec.os: windows` together with an explicit `nodeSelector` (such as `virtual-kubelet.io/provider: hyperv` or `kubernetes.io/hostname: <hyperv-node>`) and matching toleration. No new `spec.os` value is added to the `Workspace` CRD.
- The provider preserves `rc`'s existing Windows Pod contract:
  - Launches the first container's command and args (defaulting to `rc-kube.exe serve --socket \\.\pipe\rc-kube --state-dir C:\home\agent\.rc\processes`).
  - Gates Pod `Ready` on the container's exec readiness probe (default `rc-kube.exe health --socket \\.\pipe\rc-kube`).
  - Implements Kubelet `RunInContainer` (Pod exec with optional TTY and window resize), `GetContainerLogs`, and `PortForward`.

### 2. Golden template and per-Pod differencing VHDX lifecycle

- **Read-only golden template VHDX (`--template-vhdx`).** Built offline via DISM (`install.wim`/`install.esd`) onto a GPT/UEFI Generation 2 dynamic VHDX and sealed once through unattended Windows OOBE (`Unattend.xml`) plus a first-boot script that:
  - Stages `rc-kube.exe` and `rc-vm-exec.exe` in `C:\rc\bin` and adds `C:\rc\bin` to the machine `PATH`.
  - Installs Win32-OpenSSH offline with key-based authentication for the guest user (default `agent`) and registers `sshd` as Automatic.
  - Configures permanent `AutoAdminLogon` for the guest user so every boot enters Interactive Desktop Session 1 (`explorer.exe`) without manual login.
  - Disables sleep, hibernation, lock screen, and guest firewall interference on the isolated virtual switch.
  - Registers an `AtStartup` `SYSTEM` scheduled task (`rc-vm-init`) for KVP network injection.
  - Pre-provisions Visual C++ x64 runtime DLLs (`vcruntime140.dll`, `vcruntime140_1.dll`, `msvcp140.dll`, and companion runtime DLLs, plus optional offline `vc_redist.x64.exe` installation) and, when a partitionable host GPU is present, pre-stages the host GPU `HostDriverStore` and vendor runtime DLLs.
  - Shuts down cleanly and marks the template VHDX read-only.
- **Per-Pod differencing VHDX (`--pods-dir`).**
  - On `CreatePod`, `hyperv-vk` creates `<pods-dir>\<namespace>-<name>.vhdx` as a differencing disk referencing `--template-vhdx` (`New-VHD -Differencing`), creates a Generation 2 VM (`rc-pod-<namespace>-<name>`), allocates a static IPv4 octet from the provider's host-local pool, and persists minimal Pod-to-VM state in `<pods-dir>\<namespace>-<name>.json` for provider restart recovery.
  - Checkpoints and save-state are disabled (`-CheckpointType Disabled -AutomaticCheckpointsEnabled $false -AutomaticStopAction TurnOff`) so differencing disk chains stay flat and remain compatible with Hyper-V GPU Partitioning.
  - On `DeletePod`, `hyperv-vk` powers off and removes the VM, deletes the differencing VHDX and state JSON, and returns the IPv4 octet to the pool.

### 3. Out-of-band network injection via Hyper-V KVP Exchange

- The host provides a dedicated Hyper-V virtual switch (`--vswitch`) routed or NATed into the cluster network so the Kubernetes API server and `hyperv-vk` can reach guest VM IPs directly.
- Before starting each VM, `hyperv-vk` writes four Hyper-V Key-Value Pair (KVP) Exchange entries (`Msvm_VirtualSystemManagementService.AddKvpItems`) into the VM's external KVP store:
  - `RC_VM_IP`
  - `RC_VM_GATEWAY`
  - `RC_VM_DNS`
  - `RC_VM_HOSTNAME`
- On every guest boot, the `rc-vm-init` `SYSTEM` task polls `HKLM:\SOFTWARE\Microsoft\Virtual Machine\External`, applies the static IPv4 address, gateway, and DNS server to the synthetic Hyper-V NIC, and ensures `sshd` is running.
- This avoids DHCP server dependencies, MAC-to-IP reservation drift, and cloud-init ISO generation.

### 4. Interactive Session 1 `rc-kube` hosting and reboot self-recovery

- OpenSSH sessions on Windows execute inside non-interactive Session 0 and terminate child processes when the SSH session Job Object closes. Running `rc-kube.exe serve` directly under SSH therefore breaks DWM/DXGI desktop capture and GUI child processes.
- After waiting for guest SSH readiness, `hyperv-vk` bootstraps `rc-kube` inside the auto-logged-in user's Interactive Session 1:
  1. Waits for `explorer.exe` to confirm the interactive desktop session has initialized.
  2. Writes `C:\rc\bootstrap\run-container.ps1` invoking `C:\rc\bin\rc-vm-exec.exe <base64-json-argv>` with stdout/stderr appended to `C:\rc\logs\rc-kube.log` and propagating `$LASTEXITCODE`.
  3. Registers and starts a Windows Scheduled Task named `rc-kube-serve` with:
     - Principal: `-UserId <ssh-user> -LogonType Interactive -RunLevel Highest`
     - Trigger: `New-ScheduledTaskTrigger -AtLogOn -User <ssh-user>`
     - Settings: `-AllowStartIfOnBatteries`, `-DontStopIfGoingOnBatteries`, `-ExecutionTimeLimit ([TimeSpan]::Zero)`, `-MultipleInstances IgnoreNew`, `-RestartCount 3`, `-RestartInterval (New-TimeSpan -Minutes 1)`.
- Because the task carries an `AtLogOn` trigger and restart policy, guest reboots (for example after driver reloads or Windows updates) and transient `rc-kube` exits automatically restore `rc-kube.exe serve` inside Interactive Session 1 without Pod recreation.
- All Kubelet `exec` (`RunInContainer`) and health-probe calls invoke `C:\rc\bin\rc-vm-exec.exe <base64-json-argv>` over SSH. Encoding `argv` as Base64 JSON avoids Windows `cmd.exe`/PowerShell quoting corruption and preserves exact Kubernetes `argv` semantics and process exit codes.

### 5. Optional Hyper-V GPU Partitioning (GPU-P)

- GPU-P is configured at the provider level with CLI flags and overridable per Pod via annotations:

| Setting | CLI Flag | Pod Annotation | Default |
| --- | --- | --- | --- |
| Mode (`auto`, `on`, `off`) | `--gpu-partition` | `hyperv.rc.ayaka.io/gpu-partition` | `auto` |
| Explicit GPU instance path | `--gpu-instance-path` | `hyperv.rc.ayaka.io/gpu-instance-path` | auto-detect (prefers discrete GPU) |
| Low MMIO aperture (GB) | `--gpu-low-mmio-gb` | `hyperv.rc.ayaka.io/gpu-low-mmio-gb` | `1` (valid range `1`–`4`) |
| High MMIO aperture (GB) | `--gpu-high-mmio-gb` | `hyperv.rc.ayaka.io/gpu-high-mmio-gb` | `8` (valid range `1`–`64`) |
| Offline VHDX driver/VC++ sync | `--sync-gpu-drivers` | `hyperv.rc.ayaka.io/sync-gpu-drivers` | `true` |

- When resolved mode is `auto` or `on` and the VM is `Off`:
  1. Queries `Get-VMHostPartitionableGpu`. In `on` mode, a missing partitionable GPU fails Pod startup; in `auto` mode, the VM boots cleanly without GPU-P.
  2. Attaches `Add-VMGpuPartitionAdapter` and sets `Set-VM -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace <low>GB -HighMemoryMappedIoSpace <high>GB -AutomaticStopAction TurnOff`. Enabling `GuestControlledCacheTypes` allows guest-controlled write-combining (WC) cache attributes on the GPU MMIO apertures.
  3. Applies default partition fractions via `Set-VMGpuPartitionAdapter` with a non-fatal fallback to Hyper-V defaults if the host driver rejects explicit fraction parameters.
  4. For newly created VMs when driver sync is enabled, mounts the differencing VHDX offline before first boot, dynamically discovers the selected GPU's `DriverStore\FileRepository\<folder>` from `Win32_VideoController`, and copies any missing `HostDriverStore` folder, vendor `nv*.dll` files, and VC++ x64 runtime DLLs from the host. If the golden template already contains the current host driver and VC++ DLLs, this step copies nothing and unmounts immediately; if the host display driver was upgraded after the template was sealed, new Pods automatically receive the matching driver without waiting for a full template rebuild.

### 6. Positioning relative to Windows Container nodes and Darwin Virtual Kubelet

`hyperv-vk` complements—rather than replaces—native Windows container nodes:

| Dimension | Windows Container Node (`containerd` + `kubelet`) | Windows Hyper-V Virtual Kubelet (`hyperv-vk`) | Darwin Virtual Kubelet (`macOS-vz-kubelet`) |
| --- | --- | --- | --- |
| Execution unit | Process-isolated Windows container | Generation 2 Windows VM (differencing VHDX) | Apple Virtualization.framework macOS VM |
| `Workspace.spec.os` | `windows` | `windows` (selected via node selector + taint) | `darwin` |
| Isolation boundary | Shared host Windows kernel / silo | Hyper-V hardware virtualization (guest kernel) | Apple Virtualization.framework guest kernel |
| Interactive Desktop / DWM / DXGI | No (Session 0; partial Win32 workarounds only) | Yes (full Interactive Session 1 via `AutoAdminLogon`) | Yes (full macOS guest desktop) |
| GPU hardware acceleration | Not available for desktop rendering/codecs | Optional Hyper-V GPU-P (hardware DXGI + H.264/H.265/AV1) | Apple paravirtualized graphics |
| Startup latency & memory overhead | Fast (seconds); lightweight | Moderate (VM boot + SSH/logon); multi-GB per VM | Moderate (VM boot); multi-GB per VM |
| Repository / Worktree CSI PVCs | Supported via Windows-compatible SMB/CSI StorageClass | Not mounted as K8s PVCs (ephemeral differencing VHDX) | Host-local VirtioFS home only (no CSI PVCs) |
| Host OS / image build coupling | Strict Windows build match required | Decoupled (guest OS is self-contained in VHDX) | Decoupled (guest OS in VM OCI artifact) |
| Best workload fit | Headless builds, CLI agents, unit tests, repo checkouts | Full Windows GUI automation, Electron/desktop testing, hardware-accelerated remote desktop | Xcode builds, iOS Simulator, macOS GUI workflows |

## Considered Options

### Option 1: Hyper-V Virtual Kubelet Provider (`hyperv-vk`) — Chosen

- **Pros:** Native Hyper-V virtualization on Windows hosts; supports Hyper-V GPU-P so a single host GPU can accelerate multiple guest desktop VMs while remaining usable by the host; reuses `rc`'s existing `spec.os: windows` Pod and `rc-kube.exe` named-pipe contract; Virtual Kubelet exposes standard Kubelet `exec`, `logs`, and `portforward` endpoints directly to the Kubernetes API server.
- **Cons:** Requires a privileged Windows service on the Hyper-V host; guest storage is node-local differencing VHDX rather than cluster-wide CSI PVCs; requires maintaining a golden Windows template VHDX and keeping host GPU drivers aligned.

### Option 2: Ordinary Windows Containers with `WinSta0\Default` or HostProcess brokers — Rejected for full desktop

- **Pros:** Lightweight startup, standard CSI SMB PVC support, already integrated into `rc` for CLI/build Workspaces.
- **Cons:** No true Interactive Session 1 DWM/DXGI desktop inside an isolated container; HostProcess breaks Pod isolation by launching onto the host's own logged-in desktop session (one desktop per host, unsafe for concurrent Workspaces); no GPU-P hardware video encode/decode path for isolated desktop streaming. Remains the preferred runtime for non-GUI Windows workloads.

### Option 3: QEMU/KVM Windows VMs on Linux nodes (`dockur/windows` or KubeVirt) — Rejected as primary Windows-host path

- **Pros:** Runs on standard Linux/KVM nodes and integrates cleanly with Linux CSI PVCs and standard CNI networking.
- **Cons:** Cannot use Hyper-V GPU-P to share a workstation GPU between the host and multiple Windows VMs (Linux KVM requires dedicated VFIO PCIe passthrough per VM or enterprise vGPU licensing); on a Windows host, running KVM inside WSL/nested virtualization adds an unnecessary hypervisor layer and loses host GPU-P access. Remains viable for headless Linux-cluster Windows VMs where GPU-P is not needed.

### Option 4: Running `rc-kube.exe` as a Windows Service or direct SSH background process — Rejected

- **Pros:** Simpler bootstrap without Task Scheduler or `AutoAdminLogon`.
- **Cons:** Windows Services and OpenSSH sessions run in Session 0. Every child process spawned by `rc-kube` would inherit Session 0 isolation, causing DWM/DXGI capture APIs and desktop UI automation to fail.

## Non-Goals

- Replacing native Windows Container nodes (`docs/guides/windows-workspaces.md`) for headless CLI, compilation, or Worktree-mounted workloads.
- Full Kubernetes Pod conformance: multi-container Pods, init containers, arbitrary ConfigMap/Secret/CSI PVC volume mounts inside the guest VM, or CNI `NetworkPolicy` enforcement on guest VM traffic.
- Live VM migration, Hyper-V checkpoint orchestration through Kubernetes APIs, or hard multi-tenant security guarantees across shared GPU-P partitions.
- Adding a new `spec.os` value (such as `windows-vm`) to the `Workspace` CRD before explicit controller-side capability differentiation is required.

## Consequences

- **Template lifecycle management:** Operators must build and periodically refresh the read-only golden template VHDX when upgrading Windows builds, `rc-kube.exe`, or `rc-vm-exec.exe`. Stale host GPU drivers in an older template are mitigated automatically by on-demand `HostDriverStore` sync on new differencing VHDXs.
- **Ephemeral VM root state across Pod deletion:** Because each Pod owns a node-local differencing VHDX that is deleted on `DeletePod`, suspending or replacing a `hyperv-vk` Workspace Pod discards changes written to the VM's local disk unless synced externally (for example via Git push or network storage).
- **Host privilege and network boundary:** The `hyperv-vk` service runs as `LocalSystem` with a node-scoped kubeconfig and manages a host-local subnet on `--vswitch`. Operators must restrict access to the provider's kubeconfig, TLS keys, and SSH private key with `SYSTEM`/`Administrators`-only ACLs, and route the VM subnet cleanly to the cluster control plane.
- **No automatic `rc-kube` injection from the controller:** Unlike Linux Pods ([ADR 0010](0010-inject-rc-kube-from-the-controller.md)), Windows VMs run the `rc-kube.exe` staged inside the template VHDX (or copied during Pod setup). Upgrading the `rc` manager with breaking `rc-kube` CLI flags requires updating `rc-kube.exe` in the template.
- **Follow-up tasks:**
  1. Add optional controller-side validation or node-capability detection if Hyper-V VM Workspaces need explicit early rejection of unsupported CSI PVC / ConfigMap / Secret volume mounts (mirroring `darwin` boundaries in `internal/runtime/platform/platform.go` (now `internal/k8s/podspec/platform.go`)).
  2. Add periodic VM health reconciliation and orphan VM / stale VHDX garbage collection in `hyperv-vk` after unexpected host reboots.
  3. Evaluate mounting a per-Workspace persistent data VHDX or SMB share into the guest (`C:\home\agent`) so Workspace state survives suspend/resume cycles.

## Implementation Plan

### Affected paths and component boundaries

- **Standalone companion repository (`hyperv-vk`)** — maintained outside `rc` core (mirroring `agoda-com/macOS-vz-kubelet`) so Windows-only Hyper-V, Virtual Kubelet, and WinSW dependencies stay decoupled from the Linux controller manager:
  - `cmd/hyperv-vk/main.go`: CLI flags (`--nodename`, `--node-ip`, `--port`, `--template-vhdx`, `--pods-dir`, `--vswitch`, `--ssh-key`, `--ssh-user`, `--client-auth`, `--gpu-partition`, `--gpu-instance-path`, `--gpu-low-mmio-gb`, `--gpu-high-mmio-gb`, `--sync-gpu-drivers`, `--taint-key`, `--taint-value`), TLS/mTLS server setup, and Virtual Kubelet node bootstrap.
  - `cmd/rc-vm-exec/`: Small Windows helper binary executing Base64-encoded JSON `argv` directly via `os/exec` with exact exit-code propagation.
  - `internal/provider/`: `HyperVProvider` implementing Virtual Kubelet's `PodLifecycleHandler`, `PodNotifier`, `ContainerLogs`, `RunInContainer`, and `PortForward`, plus `hyperv.rc.ayaka.io/*` Pod annotation resolution, node label/taint registration, startup Pod-to-VM reconciliation, and orphan VM/VHDX garbage collection.
  - `internal/hyperv/`: PowerShell orchestration for differencing VHDX creation, Generation 2 VM creation, KVP network metadata injection, optional GPU-P adapter + MMIO + `GuestControlledCacheTypes` configuration, on-demand `HostDriverStore` / `nv*.dll` / VC++ DLL sync, managed VM listing, and VM teardown.
  - `internal/guest/`: Guest SSH readiness polling, Interactive Session 1 `rc-kube-serve` Scheduled Task registration (`-AtLogOn`, `-LogonType Interactive`, `-ExecutionTimeLimit ([TimeSpan]::Zero)`, `-MultipleInstances IgnoreNew`, `-RestartCount 3`), exact-argv `Exec` via `rc-vm-exec.exe`, and TCP `PortForward`.
  - `scripts/`: Parameterized elevated PowerShell setup script for offline DISM template VHDX creation, unattended OOBE sealing, VC++ runtime and `HostDriverStore` pre-provisioning, and WinSW service installation.
- **Existing `rc` repository touchpoints (unchanged for V1):**
  - `internal/runtime/platform/platform.go` (now `internal/k8s/podspec/platform.go`): Continues compiling `spec.os: windows` Workspaces to `rc-kube.exe serve --socket \\.\pipe\rc-kube` and `rc-kube.exe health` without requiring Hyper-V-specific branches.
  - `docs/guides/windows-workspaces.md` and `docs/guides/experimental-windows-11-worker.md`: Continue documenting the native Windows Container node path; cross-link this ADR once accepted and implemented in-tree or as an official companion package.

### Patterns to follow and avoid

- **Follow:**
  - Keep script builders pure functions (`buildStartVMScript`, `buildInteractiveTaskScript`) covered by Go unit tests and PowerShell AST syntax checks.
  - Pass exact Kubernetes `argv` through Base64-encoded JSON to `rc-vm-exec.exe` instead of concatenating shell strings.
  - Keep the Hyper-V node tainted (`virtual-kubelet.io/provider=hyperv:NoSchedule`) so default workloads never schedule onto VM slots unexpectedly.
- **Avoid:**
  - Running `rc-kube.exe serve` directly inside an OpenSSH session or Windows Service (breaks Interactive Session 1 DWM/DXGI).
  - Hardcoding a single host display-driver folder name (always resolve the active driver store directory dynamically from `Win32_VideoController`).
  - Enabling Hyper-V checkpoints or `AutomaticStopAction Save` on GPU-P VMs.
  - Embedding real hostnames, cluster names, local filesystem paths, or private credentials in repository documentation or manifests.

## Verification

- [ ] Node registers with `kubernetes.io/os=windows`, `type=virtual-kubelet`, `virtual-kubelet.io/provider=hyperv`, and taint `virtual-kubelet.io/provider=hyperv:NoSchedule`.
- [ ] Creating a `spec.os: windows` `Workspace` targeting the Hyper-V node boots a differencing VHDX VM, injects IP/gateway/DNS via KVP, starts `rc-kube-serve` in Interactive Session 1, passes `rc-kube.exe health`, and reaches `Workspace` `Ready=True`.
- [ ] `rcctl exec <workspace> -- <command>` executes with exact `argv`, TTY resize support, and accurate non-zero exit-code propagation.
- [ ] Rebooting the guest VM automatically restores network configuration (`rc-vm-init`) and `rc-kube.exe serve` in Session 1 via the `AtLogOn` Scheduled Task trigger without recreating the Pod.
- [ ] With `--gpu-partition auto` on a host exposing a partitionable GPU (or `--gpu-partition on`), a newly created Pod receives a Hyper-V GPU-P adapter (`GuestControlledCacheTypes=True`, configured MMIO apertures), matching `HostDriverStore` drivers, and VC++ x64 runtime DLLs out of the box; with `--gpu-partition off` or `hyperv.rc.ayaka.io/gpu-partition: "off"`, the VM boots cleanly without a GPU-P adapter.
- [ ] Deleting the `Workspace` / Pod powers off and removes the Hyper-V VM, deletes the per-Pod differencing VHDX and state file, and releases the allocated IPv4 address.
- [ ] Unit tests validate GPU-P CLI/annotation resolution, MMIO bounds, generated PowerShell VM creation scripts, and interactive Scheduled Task scripts; `GOOS=windows GOARCH=amd64 go build` succeeds cleanly.
