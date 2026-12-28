<script setup>
import Feature from '../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../.vitepress/components/features/FeatureGrid.vue'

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
    { mark: 'no', text: 'Environments' },
    { mark: 'no', text: 'Repository and Worktree mounts' },
  ],
  hyperv: [
    { mark: 'yes', text: 'A full interactive desktop' },
    { mark: 'yes', text: 'Hyper-V GPU Partitioning' },
    { mark: 'no', text: 'Repository and Worktree mounts' },
  ],
  win11: [
    { mark: 'yes', text: 'Repository and Worktree mounts' },
    { mark: 'yes', text: 'Environments' },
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

`rc` brings cloud development environments to <Kubernetes />. You can spin up a dedicated <RcWorkspace /> in your cluster for each project or task—working in it feels like a remote dev machine that is always ready when you need it, and the same Workspace can just as easily serve as an isolated sandbox for coding agents.

> [!NOTE]
> `rc` is under active development. Its <KubernetesCRD>CRDs</KubernetesCRD> are `v1alpha1` and may change between releases.

## Working in a Workspace {#working-in-a-workspace}

Developing on `rc` fits into the tools you already use, with several ways to connect:

- **Your editor and terminal**: supports standard <TechSSH />, so you can connect from remote-capable editors like <TechVSCode>VS Code</TechVSCode> or JetBrains, or work straight from a terminal.
- **Command-line workflow**: `rc` includes a companion CLI (<Rcctl />) for creating Workspaces, attaching to sessions, and checking logs from your laptop.
- **Coding agents and platforms**: speaks the <TechE2B /> and <TechOpenSandbox /> protocols, letting agent frameworks drive a Workspace directly as an isolated sandbox.

When you step away, close your laptop, or let a Workspace suspend to free up cluster compute, coming back puts you right where you left off—your environment, working tree, and settings stay intact, and long-running builds or dev servers keep running even if your network drops.

## How it fits together {#how-the-pieces-fit}

Using cluster compute with ordinary containers or temporary VMs usually runs into the same friction: every new branch means waiting on another full clone and reinstalling dependencies, a restarted container or dropped connection wipes your session, and running several branches or agents in parallel risks stepping on the same checkout.

`rc` avoids this by keeping repositories, working copies, toolchains, and compute as separate pieces, which makes day-to-day work flow naturally:

1. **Sync a repository into the cluster once**: a <RcRepository /> keeps a <TechGit /> mirror in your cluster so you do not have to keep re-cloning from the remote.
2. **Fork an isolated copy in seconds**: create a <RcWorktree /> from that mirror whenever you start a branch or an agent task—each copy is completely independent, so parallel work never collides.
3. **Mount it into a Workspace and get to work**: attach code to your Workspace (on <TechLinux />, you can add new Worktrees without even restarting it). Because storage lives independently of compute, suspending or recreating the underlying <KubernetesPod /> still brings you back to the exact same workspace state.
4. **Share repeatable setups** *(optional)*: save common toolchains and dotfiles as a <RcWorkspaceEnvironment /> (defined in an <RcEnvSpec /> or captured from an interactive session), so new Workspaces start ready to code and can switch toolchains per shell with <RcEnva />.

Because every piece is a standard Kubernetes resource, <KubernetesKubectl /> and GitOps tools work alongside the CLI out of the box. To see how the underlying cluster components interact, see [Components](components/README.md).

## Platforms and runtimes {#platforms-and-runtimes}

The `rc` control plane runs on <TechLinux />. Workspaces can run on four platforms; click any card for its setup guide.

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

On Linux, each Workspace Pod's <KubernetesRuntimeClass /> selects its isolation runtime. A cluster can run a single runtime or mix several across node pools.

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

See the [Support Matrix](../deploy/support-matrix.md) for feature compatibility and maturity levels across platforms and runtimes (<TechSysbox /> uses a built-in <RcRuntimeDefinition /> preset and is outside the Support Matrix).

## Where to go next {#where-to-go-next}

<Cards min="19rem">

<Card icon="i-lucide-square-terminal" title="Developers" link="quick-start.md">

Try creating your first Workspace and opening a shell. Start with **Quick Start**.

</Card>

<Card icon="i-lucide-bot" title="Agents & platforms" link="../connect/README.md">

Connect coding agents over SSH or the E2B and OpenSandbox SDKs. Start with **Protocols & SDKs**.

</Card>

<Card icon="i-lucide-layers" title="Platform teams" link="../environments/README.md">

Define and share repeatable toolchains across Workspaces. Start with **Environments**.

</Card>

<Card icon="i-lucide-server-cog" title="Cluster operators" link="../deploy/installation.md">

Install, scale, and harden `rc` on Kubernetes. Start with **Installation**.

</Card>

</Cards>

Read [Concepts](concepts.md) for the resource model, [Features](features.md) for the full capability list, or [Installation](../deploy/installation.md) to set up a cluster.
