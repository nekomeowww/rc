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

This page lists what rc can do, and links each feature to the page that
explains how it works.

rc runs persistent development <RcWorkspace>Workspaces</RcWorkspace> and agent sandboxes on <Kubernetes />.
Everything below is an ordinary Kubernetes resource or setting, so you can
drive it with `rcctl`, `kubectl`, or GitOps tools. If you are new to rc, read
the [Overview](README.md) and [Concepts](concepts.md) first.

<FeatureGrid min="16rem">

<Feature icon="i-lucide-git-fork" title="Git worktree first" tone="amber" link="concepts.md#code-repositories-and-worktrees">

A Repository mirrors a Git remote on a PVC. Each Worktree is a CSI clone of it, with its own branch.

</Feature>

<Feature icon="i-lucide-hard-drive" title="Workspace like sandboxes" tone="violet" link="concepts.md#workspaces">

Home, credentials, and mounts survive a stopped Pod. Idle Workspaces suspend and start again.

</Feature>

<Feature icon="i-lucide-layers" title="../Environments" tone="cyan" link="../environments/README.md">

Reusable toolchains from an EnvSpec file, or captured from a hand-made setup. Switch per shell.

</Feature>

<Feature icon="i-lucide-activity" title="Detachable processes" tone="emerald" link="concepts.md#processes">

`rc-kube` owns every process. Close your terminal, then attach again or read the logs.

</Feature>

<Feature icon="i-lucide-key-round" title="Credentials" tone="orange" link="../cli/credentials.md">

Git keys, tokens, and coding agent logins, given only to the processes you select.

</Feature>

<Feature icon="i-lucide-terminal" title="SSH" tone="zinc" link="../connect/ssh.md">

Plain OpenSSH, `scp`, `sftp`, and editor remote SSH, through the gateway. No kubeconfig needed.

</Feature>

<Feature icon="i-lucide-box" title="E2B SDK" tone="rose" link="../connect/e2b.md">

Serves the E2B `envd` protocol, so E2B SDK code can use a Workspace as its sandbox.

</Feature>

<Feature icon="i-lucide-package-open" title="OpenSandbox SDK" tone="fuchsia" link="../connect/opensandbox.md">

Serves the OpenSandbox `execd` protocol for orchestrators and coding agents.

</Feature>

<Feature icon="i-lucide-cpu" title="GPUs" tone="lime" link="../deploy/features/gpu.md">

Whole or shared GPUs with a device plugin, HAMi, or Kubernetes DRA, also inside Docker.

</Feature>

<Feature icon="i-lucide-microchip" title="KVM" tone="orange" link="../deploy/features/kvm.md">

Place Kata microVMs and needy Actors on nodes with `/dev/kvm`.

</Feature>

<Feature icon="i-lucide-container" title="Docker" tone="blue" link="../deploy/features/docker.md">

A `dockerd` sidecar per Workspace. It can start lazily, on first use of the Docker socket.

</Feature>

<Feature icon="i-lucide-shield-check" title="Sandbox isolation" tone="emerald" link="../deploy/runtimes/README.md">

Run Workspaces on `runc`, gVisor, Kata Containers, or Sysbox, alone or mixed in one cluster.

</Feature>

<Feature icon="i-lucide-archive" title="Archives and snapshots" tone="sky" link="../operate/storage-archive.md">

Move idle home volumes to S3 or a CSI VolumeSnapshot, and restore them on start.

</Feature>

<Feature icon="i-lucide-zap" title="Warm pools" tone="amber" link="../operate/warm-pools.md">

Pre-started Pods and PVCs, so a fresh Workspace starts in under one second.

</Feature>

<Feature icon="i-mingcute-linux-fill" title="Linux (with GUI)" tone="violet" link="../../use-cases/run-gui-apps.md">

A headless Wayland session for desktop apps, browsers, and Computer Use agents.

</Feature>

<Feature icon="i-mingcute-apple-fill" title="macOS (with GUI)" tone="zinc" :badges="['Beta']" link="../deploy/targets/for-macos-cluster.md">

macOS virtual machines through the macOS-vz-kubelet Virtual Kubelet provider, for Xcode and other macOS-only tools.

</Feature>

<Feature icon="i-mingcute-windows-fill" title="Windows (with GUI)" tone="blue" link="../deploy/targets/for-windows-hyperv-cluster.md">

Hyper-V virtual machines with a full interactive desktop, through the hyperv-vk Virtual Kubelet provider.

</Feature>

<Feature icon="i-mingcute-cellphone-line" title="iOS Simulators" tone="sky" :badges="['Experimental']" link="../deploy/targets/devices.md">

Apple iOS simulators as managed Devices, run by the rootless x86sim driver.

</Feature>

</FeatureGrid>

## Code and storage

rc keeps code on <Kubernetes /> volumes, not inside container images.

- **Repositories and Worktrees.** A <RcRepository /> is a persistent mirror of
  a <TechGit /> remote on a parent <KubernetesPVC />. A <RcWorktree /> is a <KubernetesCSIVolumeClone /> of that PVC, so a
  new branch does not clone the remote again. Each Worktree has its own
  complete Git repository. See [Concepts](concepts.md#code-repositories-and-worktrees)
  and [Command Line Interface](../cli/worktree.md).
- **Mounts without a restart.** On <TechLinux />, you can mount a Worktree into a
  running <RcWorkspace />. See [Mount Worktrees](../cli/workspace.md#mount-worktrees).
- **Volume modes.** Home volumes use `Filesystem` or raw `Block` PVCs.
  Under <TechKata>Kata</TechKata>, a `Block` PVC reaches the microVM as a `virtio-blk` disk. See
  [Filesystem & Block Volumes](../operate/storage-volumes.md).
- **Archives.** After a Workspace has been suspended for a while, rc can copy
  its home volume to <TechS3 /> (`kopia` or `ext4-block`) or to a CSI <KubernetesVolumeSnapshot />,
  delete the PVC, and restore it on the next start. This is Linux only. See
  [Archives & Snapshots](../operate/storage-archive.md).

## Workspaces and processes

- **Workspace like sandboxes.** A <RcWorkspace /> combines a home volume, environments,
  mounts, credentials, and compute. Suspending it deletes its <KubernetesPod /> and keeps its
  storage. It can suspend on its own after an idle timeout or a maximum run
  time. See [Lifetimes and auto-suspension](../cli/workspace.md#lifetimes-and-auto-suspension).
- **Detachable processes.** `rc-kube` runs in every <RcWorkspacePod />. It owns each
  process and keeps its transcript, so `rcctl attach` and `rcctl logs` work
  after you disconnect. See [Manage processes](../cli/ps.md#manage-processes).
- **Environments.** A <RcWorkspaceEnvironment /> describes tools, dotfiles, and
  language runtimes. Build it from an <RcEnvSpec />, which can
  use <TechDevContainer>Dev Container Features</TechDevContainer>, or capture an interactive setup with `rcctl env edit` and
  `rcctl env commit`. See [Environments](../environments/README.md).
- **Warm pools.** A <RcWorkspaceWarmPool /> keeps Linux Pods booted and home PVCs
  formatted. A new Workspace claims one instead of starting cold. See
  [Warm Pools](../operate/warm-pools.md).

## Connect

There are two ways into a <RcWorkspace />. `rcctl exec`, `rcctl cp`, and
`rcctl workspace port-forward` use the <Kubernetes /> API and your kubeconfig.
Optionally, <RcDatad /> (the data plane of sandboxes) serves <TechSSH />, <TechE2B /> `envd`, and <TechOpenSandbox /> `execd` from
`rc-kube`. Clients reach it through the <RcSandboxGateway /> (`rc-data-plane-gateway`), which checks a
per-Workspace access token or SSH key and forwards over mTLS. See
[Protocols & SDKs](../connect/README.md) and
[datad prerequisites](../connect/data-plane.md).

## Hardware and isolation

- **GPUs.** A <RcWorkspace /> asks for GPUs with `spec.gpu`. The <RcManager>manager</RcManager> turns that
  into extended resources (device plugin or HAMi) or a <KubernetesDRA /> claim. See
  [GPUs](../deploy/features/gpu.md).
- **Docker.** Workspaces can run <TechDocker /> through a `dockerd` sidecar. Use <TechKata>Kata</TechKata>
  for untrusted workloads: on `runc`, Docker needs a privileged container. See
  [Docker (DinD)](../deploy/features/docker.md) and
  [Runtimes](../deploy/runtimes/README.md).
- **Sandbox isolation.** `runc` shares the host kernel, <TechGvisor /> adds a user-space kernel
  per <KubernetesPod />, Kata CLH runs each Pod in a <TechKVM /> microVM, and <TechSysbox /> runs Docker
  without a privileged container. See
  [Runtimes](../deploy/runtimes/README.md) and [Isolation](../operate/security/isolation.md).
- **KVM.** Kata CLH Workspaces and <RcActor>needy Actors</RcActor> need <KubernetesNode>nodes</KubernetesNode> with `/dev/kvm`. rc
  places them with a node label, and gives needy runner Pods the KVM device.
  See [KVM](../deploy/features/kvm.md).
- **LXCFS.** On `runc`, <TechLXCFS /> makes `free`, `top`, and `nproc` show the
  Workspace's own limits. See [LXCFS](../deploy/features/lxcfs.md).

<FeatureGrid min="10.5rem">

<Feature logo="runc" kind="Container" title="runc" :badges="['Default']" link="../deploy/runtimes/runc.md" :items="runtimeItems.runc" :mark-labels="markLabels" />

<Feature logo="gvisor" kind="User-space kernel" title="gVisor" :badges="['Multi-tenant']" link="../deploy/runtimes/gvisor.md" :items="runtimeItems.gvisor" :mark-labels="markLabels" />

<Feature logo="kata-containers" kind="MicroVM" title="Kata Containers" :badges="['Multi-tenant']" link="../deploy/features/kvm.md" :items="runtimeItems.kata" :mark-labels="markLabels" />

<Feature logo="sysbox" kind="Container" title="Sysbox" :badges="['GA']" link="../deploy/runtimes/sysbox.md" :items="runtimeItems.sysbox" :mark-labels="markLabels" />

</FeatureGrid>

## Platforms

Linux is the default and supports every feature. <TechWindows /> <RcWorkspace>Workspaces</RcWorkspace> run in
Windows containers or, with a full desktop, in Hyper-V virtual machines. <TechMacOS />
Workspaces run in virtual machines on a Mac host. The
[Support Matrix](../deploy/support-matrix.md) lists what works on each platform
and runtime, and at which maturity.

- [macOS (Virtual Kubelet)](../deploy/targets/for-macos-cluster.md)
- [Windows (Hyper-V)](../deploy/targets/for-windows-hyperv-cluster.md)
- [Windows 11](../deploy/targets/for-windows-11-cluster.md) (Experimental, Headless)
- [Devices & Runtimes](../deploy/targets/devices.md)

## Operations

- **Observability.** <TechPrometheus /> metrics from the <RcManager>manager</RcManager>, and <TechOpenTelemetry />
  metrics and traces from the manager and the <RcSandboxGateway>gateway</RcSandboxGateway>. See
  [Observability](../operate/observability.md).
- **Doctor.** `rcctl doctor` finds broken storage, stale status, and deletion
  blockers. It never changes anything. See [Doctor](../operate/doctor.md).
- **Upgrades.** Mirror images to a private registry and upgrade with <TechHelm />. See
  [Registries & Upgrades](../operate/registries-and-upgrades.md).
