<script setup>
import Feature from '../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../.vitepress/components/features/FeatureGrid.vue'

// The runtime lines match the matrix on "Choose a Runtime"
// (`.vitepress/components/runtimes/capabilities.ts`).
const runtimeItems = {
  runc: [
    { mark: 'no', text: 'Untrusted code' },
    { mark: 'partial', text: 'Docker behind a gate' },
  ],
  gvisor: [
    { mark: 'yes', text: 'Untrusted code' },
    { mark: 'yes', text: 'No `/dev/kvm` needed' },
  ],
  kata: [
    { mark: 'yes', text: 'Docker in the guest' },
    { mark: 'partial', text: 'Needs `/dev/kvm`' },
  ],
  sysbox: [
    { mark: 'yes', text: 'Unprivileged Docker' },
    { mark: 'unknown', text: 'Not rated for untrusted code' },
  ],
}

const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }
</script>

# Features

`rc` brings persistent development <RcWorkspace>Workspaces</RcWorkspace> and isolated agent sandboxes to <Kubernetes />. Every capability below is backed by standard Kubernetes resources and settings, so you can drive it with <Rcctl />, <KubernetesKubectl />, or your existing GitOps workflow. If you are new to `rc`, start with the [Overview](README.md) and [Concepts](concepts.md).

<FeatureGrid min="16rem">

<Feature icon="i-lucide-git-fork" title="Git worktree first" tone="amber" link="concepts.md#code-repositories-and-worktrees">

A Repository mirrors a Git remote onto a PVC, and each Worktree branches from it as a CSI clone.

</Feature>

<Feature icon="i-lucide-hard-drive" title="Workspace-like sandboxes" tone="violet" link="concepts.md#workspaces">

Home directories, credentials, and mounts survive Pod restarts. Idle Workspaces suspend and resume cleanly.

</Feature>

<Feature icon="i-lucide-layers" title="Environments" tone="cyan" link="../environments/README.md">

Reusable toolchains built from an EnvSpec file or captured from an interactive session, switchable per shell.

</Feature>

<Feature icon="i-lucide-activity" title="Detachable processes" tone="emerald" link="concepts.md#processes">

`rc-kube` supervises every process so you can close your terminal and reattach or inspect logs later.

</Feature>

<Feature icon="i-lucide-key-round" title="Credentials" tone="orange" link="../cli/credentials.md">

Git keys, tokens, and coding agent logins scoped strictly to the processes you choose.

</Feature>

<Feature icon="i-lucide-terminal" title="SSH" tone="zinc" link="../connect/ssh.md">

Standard OpenSSH, `scp`, `sftp`, and remote editor sessions through the gateway—no kubeconfig required.

</Feature>

<Feature icon="i-lucide-box" title="E2B SDK" tone="rose" link="../connect/e2b.md">

Speaks the E2B `envd` protocol so existing E2B SDK code can drive a Workspace directly as a sandbox.

</Feature>

<Feature icon="i-lucide-package-open" title="OpenSandbox SDK" tone="fuchsia" link="../connect/opensandbox.md">

Speaks the OpenSandbox `execd` protocol for agent orchestrators and sandbox clients.

</Feature>

<Feature icon="i-lucide-cpu" title="GPUs" tone="lime" link="../deploy/features/gpu.md">

Whole or shared GPUs via a device plugin, HAMi, or Kubernetes DRA, including inside nested Docker.

</Feature>

<Feature icon="i-lucide-microchip" title="KVM" tone="orange" link="../deploy/features/kvm.md">

Schedules Kata microVMs and needy Actors onto nodes with `/dev/kvm`.

</Feature>

<Feature icon="i-lucide-container" title="Docker" tone="blue" link="../deploy/features/docker.md">

A dedicated `dockerd` sidecar per Workspace, with optional lazy startup on first socket access.

</Feature>

<Feature icon="i-lucide-shield-check" title="Sandbox isolation" tone="emerald" link="../deploy/runtimes/README.md">

Run Workspaces on `runc`, gVisor, Kata Containers, or Sysbox—single-runtime or mixed across node pools.

</Feature>

<Feature icon="i-lucide-archive" title="Archives and snapshots" tone="sky" link="../operate/storage-archive.md">

Offload idle home volumes to S3 or a CSI VolumeSnapshot, then restore them on the next start.

</Feature>

<Feature icon="i-lucide-zap" title="Warm pools" tone="amber" link="../operate/warm-pools.md">

Pre-booted Pods and formatted PVCs so new Workspaces start in under a second.

</Feature>

<Feature icon="i-mingcute-linux-fill" title="Linux (with GUI)" tone="violet" link="../../use-cases/run-gui-apps.md">

Headless Wayland sessions for desktop apps, browsers, and Computer Use agents.

</Feature>

<Feature icon="i-mingcute-apple-fill" title="macOS (with GUI)" tone="zinc" :badges="['Beta']" link="../deploy/targets/for-macos-cluster.md">

macOS virtual machines via the `macOS-vz-kubelet` Virtual Kubelet provider for Xcode and macOS-only tooling.

</Feature>

<Feature icon="i-mingcute-windows-fill" title="Windows (with GUI)" tone="blue" link="../deploy/targets/for-windows-hyperv-cluster.md">

Hyper-V virtual machines with a full interactive desktop via the `hyperv-vk` Virtual Kubelet provider.

</Feature>

<Feature icon="i-mingcute-cellphone-line" title="iOS Simulators" tone="sky" :badges="['Experimental']" link="../deploy/targets/devices.md">

Apple iOS simulators managed as Devices through the rootless `x86sim` driver.

</Feature>

</FeatureGrid>

## Code and storage

Rather than baking code into container images, `rc` keeps repositories and checkouts on <Kubernetes /> volumes:

- **Repositories and Worktrees**: a <RcRepository /> mirrors a <TechGit /> remote onto a parent <KubernetesPVC />, and each <RcWorktree /> is an independent <KubernetesCSIVolumeClone /> with its own complete Git repository—no repeated remote clones when starting a new branch. See [Concepts](concepts.md#code-repositories-and-worktrees) and [Command Line Interface](../cli/worktree.md).
- **Hot mounts on Linux**: on <TechLinux />, attach new Worktrees to a running <RcWorkspace /> without restarting it. See [Mount Worktrees](../cli/workspace.md#mount-worktrees).
- **Filesystem and Block volumes**: home volumes support both `Filesystem` and raw `Block` PVCs; under <TechKata>Kata</TechKata>, a `Block` PVC attaches directly to the microVM as a `virtio-blk` disk. See [Filesystem & Block Volumes](../operate/storage-volumes.md).
- **Storage archives** *(Linux only)*: after a Workspace stays suspended past a threshold, `rc` can archive its home volume to <TechS3 /> (`kopia` or `ext4-block`) or a CSI <KubernetesVolumeSnapshot />, release the PVC, and restore it automatically on start. See [Archives & Snapshots](../operate/storage-archive.md).

## Workspaces and processes

- **Lifecycle and auto-suspension**: a <RcWorkspace /> brings together a home volume, environments, mounts, credentials, and compute. Suspending deletes the <KubernetesPod /> while keeping storage intact, and idle timeouts or maximum runtimes can suspend Workspaces automatically. See [Lifetimes and auto-suspension](../cli/workspace.md#lifetimes-and-auto-suspension).
- **Supervised processes**: `rc-kube` runs inside every <RcWorkspacePod />, owning each process and recording its transcript so `rcctl attach` and `rcctl logs` stay available even after you disconnect. See [Manage processes](../cli/ps.md#manage-processes).
- **Declarative or captured environments**: build a <RcWorkspaceEnvironment /> from an <RcEnvSpec /> (including <TechDevContainer>Dev Container Features</TechDevContainer>), or capture an interactive setup with `rcctl env edit` and `rcctl env commit`. See [Environments](../environments/README.md).
- **Warm pools**: a <RcWorkspaceWarmPool /> keeps Linux Pods booted and home PVCs formatted ahead of time, letting new Workspaces claim a ready slot instead of cold-starting. See [Warm Pools](../operate/warm-pools.md).

## Connect

Clients can reach a <RcWorkspace /> through two paths:

- **Kubernetes API (`rcctl`)**: `rcctl exec`, `rcctl cp`, and `rcctl workspace port-forward` talk straight to the <Kubernetes /> API using your kubeconfig.
- **Sandbox data plane (`datad`)**: optionally, <RcDatad /> exposes <TechSSH />, <TechE2B /> `envd`, and <TechOpenSandbox /> `execd` from `rc-kube`. External clients connect through the <RcSandboxGateway /> (`rc-data-plane-gateway`), which validates a per-Workspace access token or SSH key and forwards traffic over mTLS. See [Protocols & SDKs](../connect/README.md) and [datad prerequisites](../connect/data-plane.md).

## Hardware and isolation

- **GPUs**: request GPUs on a <RcWorkspace /> via `spec.gpu`; the <RcManager>manager</RcManager> maps that to extended resources (device plugin or HAMi) or a <KubernetesDRA /> claim. See [GPUs](../deploy/features/gpu.md).
- **Docker**: run <TechDocker /> through a per-Workspace `dockerd` sidecar. Prefer <TechKata>Kata</TechKata> for untrusted workloads, since Docker on `runc` requires a privileged container. See [Docker (DinD)](../deploy/features/docker.md) and [Runtimes](../deploy/runtimes/README.md).
- **Runtime isolation**: `runc` shares the host kernel, <TechGvisor /> provides a user-space kernel per <KubernetesPod />, Kata CLH isolates each Pod in a <TechKVM /> microVM, and <TechSysbox /> enables unprivileged Docker. See [Runtimes](../deploy/runtimes/README.md) and [Isolation](../operate/security/isolation.md).
- **KVM placement**: Kata CLH Workspaces and <RcActor>needy Actors</RcActor> require <KubernetesNode>nodes</KubernetesNode> with `/dev/kvm`; `rc` schedules them via node labels and exposes the KVM device to needy runner Pods. See [KVM](../deploy/features/kvm.md).
- **LXCFS**: on `runc`, <TechLXCFS /> makes `free`, `top`, and `nproc` reflect the Workspace's own resource limits rather than the host's. See [LXCFS](../deploy/features/lxcfs.md).

<FeatureGrid min="10.5rem">

<Feature logo="runc" kind="Container" title="runc" :badges="['Default']" link="../deploy/runtimes/runc.md" :items="runtimeItems.runc" :mark-labels="markLabels" />

<Feature logo="gvisor" kind="User-space kernel" title="gVisor" :badges="['Multi-tenant']" link="../deploy/runtimes/gvisor.md" :items="runtimeItems.gvisor" :mark-labels="markLabels" />

<Feature logo="kata-containers" kind="MicroVM" title="Kata Containers" :badges="['Multi-tenant']" link="../deploy/features/kvm.md" :items="runtimeItems.kata" :mark-labels="markLabels" />

<Feature logo="sysbox" kind="Container" title="Sysbox" :badges="['GA']" link="../deploy/runtimes/sysbox.md" :items="runtimeItems.sysbox" :mark-labels="markLabels" />

</FeatureGrid>

## Platforms

Linux is the default platform and supports every `rc` feature. <TechWindows /> <RcWorkspace>Workspaces</RcWorkspace> run either in Windows containers or, when you need a full desktop, in Hyper-V virtual machines; <TechMacOS /> Workspaces run in virtual machines on a Mac host. Check the [Support Matrix](../deploy/support-matrix.md) for feature compatibility and maturity levels across every platform and runtime.

- [macOS (Virtual Kubelet)](../deploy/targets/for-macos-cluster.md)
- [Windows (Hyper-V)](../deploy/targets/for-windows-hyperv-cluster.md)
- [Windows 11](../deploy/targets/for-windows-11-cluster.md) (Experimental, Headless)
- [Devices & Runtimes](../deploy/targets/devices.md)

## Operations

- **Observability**: export <TechPrometheus /> metrics from the <RcManager>manager</RcManager>, alongside <TechOpenTelemetry /> metrics and traces from both the manager and the <RcSandboxGateway>gateway</RcSandboxGateway>. See [Observability](../operate/observability.md).
- **Read-only diagnostics**: run `rcctl doctor` to surface broken storage, stale status, and deletion blockers without modifying any cluster state. See [Doctor](../operate/doctor.md).
- **Air-gapped registries and upgrades**: mirror images to a private registry and roll out updates with <TechHelm />. See [Registries & Upgrades](../operate/registries-and-upgrades.md).
