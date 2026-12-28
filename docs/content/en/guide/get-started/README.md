<script setup>
import Feature from '../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../.vitepress/components/features/FeatureGrid.vue'
import Step from '../../../../.vitepress/components/steps/Step.vue'
import Steps from '../../../../.vitepress/components/steps/Steps.vue'

// Marks on the platform and runtime cards. The runtime lines match the matrix on
// "Choose a Runtime" (`.vitepress/components/runtimes/capabilities.ts`).
const platformItems = {
  linux: [
    { mark: 'yes', text: 'Every rc feature' },
    { mark: 'yes', text: 'Headless Wayland GUI apps' },
    { mark: 'yes', text: 'Worktree mounts without a restart' },
  ],
  macos: [
    { mark: 'yes', text: 'Xcode and the iOS Simulator' },
    { mark: 'no', text: '../Environments' },
    { mark: 'no', text: 'Repository and Worktree mounts' },
  ],
  hyperv: [
    { mark: 'yes', text: 'A full interactive desktop' },
    { mark: 'yes', text: 'Hyper-V GPU Partitioning' },
    { mark: 'no', text: 'Repository and Worktree mounts' },
  ],
  win11: [
    { mark: 'yes', text: 'Repository and Worktree mounts' },
    { mark: 'yes', text: '../Environments' },
    { mark: 'no', text: 'An interactive desktop' },
  ],
  runc: [
    { mark: 'no', text: 'Untrusted code' },
    { mark: 'partial', text: 'Docker, behind an unsafe gate' },
    { mark: 'yes', text: 'LXCFS resource view' },
  ],
  gvisor: [
    { mark: 'yes', text: 'Untrusted code' },
    { mark: 'no', text: 'Docker' },
    { mark: 'yes', text: 'No `/dev/kvm` needed' },
  ],
  kata: [
    { mark: 'yes', text: 'Untrusted code' },
    { mark: 'yes', text: 'Docker inside the guest' },
    { mark: 'partial', text: 'Needs `/dev/kvm`' },
  ],
  sysbox: [
    { mark: 'unknown', text: 'Not rated for untrusted code' },
    { mark: 'yes', text: 'Docker without `privileged: true`' },
    { mark: 'yes', text: 'No `/dev/kvm` needed' },
  ],
}

const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }
</script>

# Overview

This page explains what rc is, who it is for, and how its parts work together.

rc runs persistent development <RcWorkspace>Workspaces</RcWorkspace> and agent sandboxes on <Kubernetes />.
A Workspace is a long-lived development machine: it keeps its home directory,
credentials, and Git checkouts when its <KubernetesPod /> stops, and its processes keep
running when your terminal disconnects. Developers use Workspaces from a
terminal with <Rcctl />. Agent platforms use them as sandboxes through the <TechE2B />
or <TechOpenSandbox /> SDKs.

> [!NOTE]
> rc is under active development. Its CRDs are `v1alpha1` and may change
> between releases.

## Who rc is for

<Cards min="19rem">

<Card icon="i-lucide-square-terminal" title="Developers" link="quick-start.md">

Work on a repository in a persistent Workspace from your terminal. Start with the **Quick Start**.

</Card>

<Card icon="i-lucide-bot" title="Coding agents and agent platforms" link="../connect/README.md">

Give each agent run its own sandbox, through `rcctl` or the E2B and OpenSandbox SDKs. Start with **Protocols & SDKs**.

</Card>

<Card icon="i-lucide-layers" title="Platform teams" link="../environments/README.md">

Share reproducible toolchains across Workspaces. Start with **Environments**.

</Card>

<Card icon="i-lucide-server-cog" title="Cluster operators" link="../deploy/installation.md">

Install, scale, and secure rc. Start with **Installation**.

</Card>

</Cards>

## Platforms and runtimes

The `rc` manager always runs on <TechLinux />. <RcWorkspace>Workspaces</RcWorkspace> can run on these platforms.
Each item links to its setup page.

<FeatureGrid min="19rem">

<Feature icon="i-mingcute-linux-fill" kind="Containers" title="Linux" tone="amber" :badges="['Default']" link="../deploy/targets/devices.md" :items="platformItems.linux" :mark-labels="markLabels">

Every rc feature, including headless Wayland GUI apps.

</Feature>

<Feature icon="i-mingcute-apple-fill" kind="Virtual machines" title="macOS" tone="zinc" :badges="['Beta']" link="../deploy/targets/for-macos-cluster.md" :items="platformItems.macos" :mark-labels="markLabels">

macOS VMs on a Mac host, through `macOS-vz-kubelet`.

</Feature>

<Feature icon="i-mingcute-windows-fill" kind="Virtual machines" title="Windows (Hyper-V)" tone="sky" link="../deploy/targets/for-windows-hyperv-cluster.md" :items="platformItems.hyperv" :mark-labels="markLabels">

Hyper-V VMs with a full desktop, through `hyperv-vk`.

</Feature>

<Feature icon="i-mingcute-windows-fill" kind="Windows containers" title="Windows 11" tone="blue" :badges="['Experimental', 'Headless']" link="../deploy/targets/for-windows-11-cluster.md" :items="platformItems.win11" :mark-labels="markLabels">

Windows containers on Windows nodes, with no desktop.

</Feature>

</FeatureGrid>

On Linux, the <Kubernetes /> <KubernetesRuntimeClass /> of the <RcWorkspacePod /> picks the isolation
runtime. You can run one runtime or mix them in one cluster.

<FeatureGrid min="19rem">

<Feature logo="runc" kind="Container" title="runc" :badges="['Default']" link="../deploy/runtimes/runc.md" :items="platformItems.runc" :mark-labels="markLabels">

Shares the host kernel. For trusted clusters.

</Feature>

<Feature logo="gvisor" kind="User-space kernel" title="gVisor" :badges="['Multi-tenant']" link="../deploy/runtimes/gvisor.md" :items="platformItems.gvisor" :mark-labels="markLabels">

Agent sandboxes on nodes without KVM.

</Feature>

<Feature logo="kata-containers" kind="MicroVM" title="Kata Containers" :badges="['Multi-tenant']" link="../deploy/runtimes/kata.md" :items="platformItems.kata" :mark-labels="markLabels">

A KVM microVM per Pod. Runs Docker.

</Feature>

<Feature logo="sysbox" kind="Container" title="Sysbox" :badges="['GA']" link="../deploy/runtimes/sysbox.md" :items="platformItems.sysbox" :mark-labels="markLabels">

Docker without a privileged container.

</Feature>

</FeatureGrid>

The <TechRunc />, <TechGvisor />, and <TechKata>Kata</TechKata> labels are the maturity levels in the
[Support Matrix](../deploy/support-matrix.md), which also lists what works on each
combination. <TechSysbox /> is not in the Support Matrix: rc has a
built-in <RcRuntimeDefinition /> preset for `sysbox*` RuntimeClasses, and the end-to-end test
checks only the <KubernetesPod /> spec rc renders, on simulated (kwok) <KubernetesNode>nodes</KubernetesNode>.

## What rc does

- **Git-native storage.** A <RcRepository /> mirrors a <TechGit /> remote
  on a <KubernetesPVC>PersistentVolumeClaim</KubernetesPVC> (PVC). A <RcWorktree /> is an independent copy of that PVC,
  made by a <KubernetesCSIVolumeClone />, with its own branch. You do not clone the remote
  again for each Worktree.
- **Persistent Workspaces.** A <RcWorkspace /> keeps its home directory,
  credentials, and mounted Worktrees. On <TechLinux />, you can mount a Worktree into a
  running Workspace without restarting it.
- **Supervised processes.** Every command runs under `rc-kube`, the process
  supervisor inside the <RcWorkspacePod />. Commands survive terminal disconnects,
  and their output is kept, so you can attach again or read the logs later.
- **Reusable environments.** A <RcWorkspaceEnvironment /> describes the tools,
  dotfiles, and language runtimes a Workspace starts with. You define it in
  an <RcEnvSpec /> file, or set it up by hand and commit what you changed. One
  Workspace can mount several environments and switch between them per shell
  with `enva`.
- **Sandbox SDK compatibility.** A Workspace can serve the <TechE2B /> `envd`
  and <TechOpenSandbox /> `execd` wire protocols through the <RcSandboxGateway />, so agent
  SDKs can use it without <Kubernetes /> access.

See [Features](features.md) for every capability and the page that explains it.

## How the pieces fit

rc has four parts: `rc-controller` (the `rc-controller-manager` <KubernetesDeployment /> in
`rc-system`), `rc-kube` and `enva` inside every <RcWorkspacePod />, `rcctl` on your
machine, and the optional `rc-data-plane-gateway`.
[Components](components/README.md) explains where each one runs and what it
talks to.

A typical flow:

1. `rcctl` creates resources through the <Kubernetes /> API.
2. `rc-controller` sees them and creates the storage and <KubernetesPod>Pods</KubernetesPod>.
3. In the Workspace Pod, `rc-kube` starts and supervises your commands.
4. `rcctl` connects to `rc-kube` through Kubernetes Pod exec for terminals,
   logs, and file copies. SDK clients connect through
   `rc-data-plane-gateway` instead.

Because Workspaces are ordinary Kubernetes resources, you can also manage them
with `kubectl`, GitOps tools, or your own controllers. See
[Concepts](concepts.md) for each resource.

## Map of the Guide

Read the Guide in this order, or jump to the step you need.

<Steps>

<Step title="Get Started" icon="i-lucide-rocket">

New to rc? Learn what it does and make your first <RcWorkspace />.

[Overview](README.md) · [Features](features.md) · [Quick Start](quick-start.md) · [Concepts](concepts.md) · [Components](components/README.md)

</Step>

<Step title="Use rc" icon="i-lucide-square-terminal">

Work in Workspaces every day from your terminal.

[Command Line Interface](../cli/README.md) · [Environments](../environments/README.md)

</Step>

<Step title="../Deploy" icon="i-lucide-server">

Install rc on a cluster, then add the features and platforms you need.

[Installation](../deploy/installation.md) · [Deployment Guide](../deploy/README.md) · [Support Matrix](../deploy/support-matrix.md)

Features: [GPUs](../deploy/features/gpu.md) · [Docker (DinD)](../deploy/features/docker.md) · [LXCFS](../deploy/features/lxcfs.md) · [KVM](../deploy/features/kvm.md)

Platforms: [Devices & Runtimes](../deploy/targets/devices.md) · [macOS](../deploy/targets/for-macos-cluster.md) · [Windows (Hyper-V)](../deploy/targets/for-windows-hyperv-cluster.md) · [Windows 11](../deploy/targets/for-windows-11-cluster.md) · [Windows 11 worker](../deploy/targets/for-windows-11-worker.md)

</Step>

<Step title="../Connect" icon="i-lucide-plug">

Reach a Workspace from <TechSSH /> clients and sandbox SDKs, without a kubeconfig.

[Protocols & SDKs](../connect/README.md) · [Prerequisites](../connect/data-plane.md) · [SSH](../connect/ssh.md) · [E2B](../connect/e2b.md) · [OpenSandbox](../connect/opensandbox.md)

</Step>

<Step title="../Operate" icon="i-lucide-activity">

Run rc in production day to day.

[Operations overview](../operate/README.md) · [Filesystem & Block Volumes](../operate/storage-volumes.md) · [Archives & Snapshots](../operate/storage-archive.md) · [Runtimes](../deploy/runtimes/README.md) · [Warm Pools](../operate/warm-pools.md) · [Registries & Upgrades](../operate/registries-and-upgrades.md) · [Observability](../operate/observability.md) · [Performance](../operate/performance.md) · [Doctor](../operate/doctor.md) · [Security](../operate/security/README.md)

</Step>

</Steps>

[Use Cases](../../use-cases/README.md) has its own tab, with walkthroughs such as
[Run GUI applications](../../use-cases/run-gui-apps.md). The other tabs hold
[Configuration](../../configuration/README.md), [Reference](../../reference/README.md),
and [Developer](../../developer/README.md) material.
