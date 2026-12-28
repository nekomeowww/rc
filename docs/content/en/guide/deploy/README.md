<script setup>
import CombinationGrid from '../../../../.vitepress/components/deploy/CombinationGrid.vue'
import DeployWizard from '../../../../.vitepress/components/deploy/DeployWizard.vue'

// One list for the grid and the wizard, so they cannot disagree. Runtimes and presets come
// from `.vitepress/components/deploy/plan.ts`.
const combinations = [
  {
    id: 'trusted',
    icon: 'i-mingcute-laptop-line',
    goal: 'Trusted development or local Kind',
    settings: [
      { label: 'Home storage', value: '`Filesystem` PVC' },
      { label: 'S3 archive', value: ['none', '`kopia`'] },
      { label: 'datad mTLS', value: ['`csi`', '`podCertificate`'] },
    ],
  },
  {
    id: 'untrusted',
    icon: 'i-mingcute-safe-shield-line',
    goal: 'Untrusted agents, no Docker',
    settings: [
      { label: 'Home storage', value: '`Filesystem` PVC' },
      { label: 'S3 archive', value: '`kopia` with `archiveRestoreMode: job`' },
      { label: 'datad mTLS', value: ['`csi`', '`podCertificate`'] },
    ],
  },
  {
    id: 'untrustedDocker',
    icon: 'i-mingcute-layers-line',
    goal: 'Untrusted agents with Docker or buildx',
    settings: [
      { label: 'Home storage', value: '`Block` PVC (`virtio-blk`)' },
      { label: 'S3 archive', value: '`ext4-block`' },
      { label: 'datad mTLS', value: '`podCertificate` only (Kubernetes 1.37 or later)' },
    ],
  },
  {
    id: 'mixed',
    icon: 'i-mingcute-transfer-horizontal-line',
    goal: 'Both kinds of sandbox in one cluster',
    settings: [
      { label: 'Home storage', value: 'routed per runtime' },
      { label: 'S3 archive', value: 'routed per runtime' },
      { label: 'datad mTLS', value: '`podCertificate`' },
    ],
  },
]

const wizard = {
  labels: {
    steps: ['Who are you?', 'What do you need?', 'Your plan'],
    progress: 'Wizard progress',
    roleHint: 'Pick the one that fits best.',
    needsHint: 'Pick any number, or none. The plan updates as you choose.',
    next: 'Next',
    back: 'Back',
    reset: 'Start over',
    summary: 'So far:',
    runtime: 'Runtime',
    preset: 'Helm preset',
    install: 'Install the preset',
    values: 'Add to my-overrides.yaml',
    valuesHint: 'Values from the chart and the guides below. Replace the placeholders.',
    reading: 'Read next',
  },
  roles: [
    { id: 'local', icon: 'i-mingcute-laptop-line', title: 'Trying rc', description: 'On a laptop or a local Kind cluster' },
    { id: 'team', icon: 'i-mingcute-group-line', title: 'Developer or team', description: 'Shared development Workspaces for trusted repositories' },
    { id: 'agents', icon: 'i-mingcute-terminal-box-ai-line', title: 'Agent platform builder', description: 'Sandboxes for untrusted agent code' },
    { id: 'operator', icon: 'i-mingcute-server-line', title: 'Cluster operator', description: 'rc in production for many users' },
  ],
  needs: [
    { id: 'isolation', icon: 'i-mingcute-safe-shield-line', title: 'Isolation for untrusted code' },
    { id: 'docker', icon: 'i-mingcute-layers-line', title: 'Docker or buildx in Workspaces' },
    { id: 'gpu', icon: 'i-mingcute-gpu-line', title: 'GPUs' },
    { id: 'dataPlane', icon: 'i-mingcute-terminal-line', title: 'SSH or SDK access (datad)' },
    { id: 'archive', icon: 'i-mingcute-cloud-line', title: 'Archive idle homes to S3' },
    { id: 'platforms', icon: 'i-mingcute-windows-line', title: 'Windows or macOS Workspaces' },
    { id: 'warmPool', icon: 'i-mingcute-flash-line', title: 'Fast starts (warm pools)' },
    { id: 'devices', icon: 'i-mingcute-cellphone-line', title: 'Devices (simulators, emulators)' },
  ],
  notes: {
    unsafeDocker: 'Docker on `runc` runs a privileged sidecar on the host kernel. It needs `docker.allowUnsafeDefaultRuntime: true` and is only for trusted, single-tenant clusters such as local Kind.',
    kataPodCertificate: 'Kata CLH supports only the `podCertificate` SPIFFE mode, which needs Kubernetes 1.37 or later, or the `PodCertificateRequest` and `ClusterTrustBundle` feature gates.',
  },
  reading: {
    installation: { title: 'Installation', link: 'installation.md', description: 'install the chart and run the smoke test' },
    supportMatrix: { title: 'Support Matrix', link: 'support-matrix.md', description: 'check Kubernetes, containerd, and CSI requirements' },
    runtimes: { title: 'Choose a Runtime', link: 'runtimes/README.md', description: 'compare, install, and size the runtime' },
    isolation: { title: 'Isolation', link: '../operate/security/isolation.md', description: 'what each runtime isolates' },
    storageVolumes: { title: 'Storage volumes', link: '../operate/storage-volumes.md', description: 'StorageClass and volume mode for homes' },
    docker: { title: 'Docker (DinD)', link: 'features/docker.md', description: 'turn on Docker in Workspaces' },
    gpu: { title: 'GPUs', link: 'features/gpu.md', description: 'device plugin or DRA GPUs' },
    lxcfs: { title: 'LXCFS', link: 'features/lxcfs.md', description: 'per-Workspace /proc on runc nodes' },
    storageArchive: { title: 'Storage archives', link: '../operate/storage-archive.md', description: 'archive suspended homes to S3 or snapshots' },
    dataPlane: { title: 'datad prerequisites', link: '../connect/data-plane.md', description: 'gateway values and datad on a Workspace' },
    sandboxGateway: { title: 'Sandbox Gateway and mTLS', link: '../operate/security/sandbox-gateway.md', description: 'SPIRE and the gateway' },
    warmPools: { title: 'Warm pools', link: '../operate/warm-pools.md', description: 'pre-started Pods for fresh Workspaces' },
    devices: { title: 'Devices & Runtimes', link: 'targets/devices.md', description: 'platforms, runtimes, and Devices' },
    macos: { title: 'macOS (Virtual Kubelet)', link: 'targets/for-macos-cluster.md', description: 'macOS VMs' },
    windows: { title: 'Windows 11', link: 'targets/for-windows-11-cluster.md', description: 'Windows containers, headless' },
    hyperv: { title: 'Windows (Virtual Kubelet)', link: 'targets/for-windows-hyperv-cluster.md', description: 'Windows VMs with a desktop' },
    registries: { title: 'Registries and upgrades', link: '../operate/registries-and-upgrades.md', description: 'mirror images and upgrade safely' },
  },
}
</script>

# Deployment Guide

This page helps you choose the `rc` features that your cluster needs and combine them into one <TechHelm /> values file.

`rc` has no single cluster template. You build a deployment from independent parts: an isolation runtime, a storage layout, an optional <TechS3 /> archive, a connection path, and optional <RcWorkspaceWarmPool>warm pools</RcWorkspaceWarmPool>. Use this page before you [install](installation.md), or when you add a feature to a running cluster.

## Plan your deployment {#plan-your-deployment}

Answer two questions to get a runtime, a <TechHelm /> preset, and a reading list. The
plan uses the same data as [Common combinations](#common-combinations) and the
five questions below.

<DeployWizard
  :labels="wizard.labels"
  :roles="wizard.roles"
  :needs="wizard.needs"
  :combinations="combinations"
  :reading="wizard.reading"
  :notes="wizard.notes"
/>

## Before you start

- Check that your cluster meets the [Support Matrix](support-matrix.md). It lists the <Kubernetes />, `containerd`, and <KubernetesCSI /> requirements and which features work together.
- Know which <KubernetesRuntimeClass>RuntimeClasses</KubernetesRuntimeClass> your <KubernetesNode>nodes</KubernetesNode> offer (`kubectl get runtimeclass`) and which <KubernetesStorageClass>StorageClasses</KubernetesStorageClass> support `volumeMode: Block`.

::: tip Where the capability guides live
This page only helps you choose. Runtimes and cluster features have their own
pages under Deploy: [Choose a Runtime](runtimes/README.md),
[GPUs](features/gpu.md), [Docker (DinD)](features/docker.md), and
[LXCFS](features/lxcfs.md). Platforms are in
[Devices & Runtimes](targets/devices.md). Day-two guides are in
[Operate](../operate/README.md): [Storage volumes](../operate/storage-volumes.md),
[Storage archives](../operate/storage-archive.md),
[Warm pools](../operate/warm-pools.md), and
[Registries and upgrades](../operate/registries-and-upgrades.md).
:::

## Common combinations {#common-combinations}

Find the card closest to your goal, then read the matching questions below.

<CombinationGrid runtime-label="Runtime" preset-label="Start from" :combinations="combinations" />

Connect through `rcctl` only, and you can skip the datad mTLS row. All presets are in `charts/rc/examples/`.

## Answer five questions

### 1. Will Workspaces run untrusted code or Docker-in-Docker?

| Your case | Choose | Read |
| --- | --- | --- |
| Trusted repositories, local Kind, or a single-user cluster | Default `runc` and `charts/rc/examples/values-kind.yaml` | [runc](runtimes/runc.md) |
| Untrusted AI agents that do not need Docker | `gVisor` with `Filesystem` <KubernetesPVC>PVCs</KubernetesPVC>. It gives syscall isolation and a warm resume of about 2-3 s in the [reference baselines](../operate/performance.md). | [runc](runtimes/runc.md) |
| Untrusted AI agents that need <TechDocker /> or `buildx` | `Kata CLH` (`kata-clh-runtime-rs`) with raw `Block` PVCs (`virtio-blk`) and `docker.lazy: true` | [Kata Containers](runtimes/kata.md), [Docker (DinD)](features/docker.md), `charts/rc/examples/values-baremetal-kata.yaml` |
| Both light sandboxes and Docker sandboxes | `gVisor` and `Kata CLH` side by side, with storage and archive settings routed per runtime | [Progressive Rollouts](../../configuration/rollouts.md), `charts/rc/examples/values-eks-production.yaml` |

For what each runtime isolates, see [Isolation](../operate/security/isolation.md).

> [!TIP]
> Do not set `runtime.lxcfsDir` unless you run `runc` nodes with <TechLXCFS /> installed on the host. See [LXCFS](features/lxcfs.md).

### 2. Should idle Workspaces release their storage into S3?

A suspended <RcWorkspace /> always stops its <KubernetesPod />. Archival goes one step further: it copies the home PVC to <TechS3 /> or a <KubernetesCSI /> <KubernetesVolumeSnapshot /> and deletes the PVC. Each Workspace opts in with `spec.storage.archive.enabled: true`.

| Your case | Choose | Read |
| --- | --- | --- |
| No, keep PVCs on cluster storage | Leave `storageArchive` unset. Idle Workspaces still stop their Pods and keep their PVCs bound. | |
| Yes, with `Filesystem` PVCs (`runc` or `gVisor`) | `kopia` archival. On `gVisor`, also set `archiveRestoreMode: job`. | [Storage archives](../operate/storage-archive.md) |
| Yes, with raw `Block` PVCs (`Kata CLH`) | `ext4-block` (`partclone.ext4` and `zstd`) for fast block-level snapshots and restores | [Storage archives](../operate/storage-archive.md) |
| Yes, on a cloud with network block storage and CSI snapshots | `volume-snapshot` (no S3 transfer <KubernetesJob>Jobs</KubernetesJob>) | [Storage archives](../operate/storage-archive.md) |

### 3. How will people and agents connect to Workspaces?

| Your case | Choose | Read |
| --- | --- | --- |
| Only through `rcctl` (the <Kubernetes /> API) | No gateway | [Command Line Interface](../cli/README.md) |
| Through <TechSSH />, or the <TechE2B /> or <TechOpenSandbox /> SDKs | `rc-data-plane-gateway` (`dataPlaneGateway.enabled: true`) with SPIFFE mTLS. For SSH, also `dataPlaneGateway.sshListen` or `unifiedTlsListen`. | [Sandbox Gateway](../operate/security/sandbox-gateway.md), [Protocols & SDKs](../connect/README.md), [Data plane prerequisites](../connect/data-plane.md), [SSH](../connect/ssh.md) |

SPIFFE mTLS has two identity transports. `runc` and `gVisor` <KubernetesNode>nodes</KubernetesNode> support both `spiffe.mode: csi` and `spiffe.mode: podCertificate`. `Kata CLH` supports only `podCertificate` (`PodCertificateRequest`), because `virtio-fs` cannot pass a host Unix socket into the VM. See the [Support Matrix](support-matrix.md#kubernetes-and-cluster-requirements) for the Kubernetes version.

### 4. Do you need fresh Workspaces in under one second?

| Your case | Choose | Read |
| --- | --- | --- |
| Starts of 2-12 s are fast enough | No warm pool | [Performance](../operate/performance.md) for reference baselines |
| Yes, many fresh sandboxes in a shared <KubernetesNamespace>namespace</KubernetesNamespace> | A `WorkspaceWarmPool`. It works with `Filesystem` and `Block` PVCs and speeds up fresh creates only. Workspaces with datad enabled fall back to a cold create. | [Warm pools](../operate/warm-pools.md) |

### 5. Do you use a private registry, or macOS or Windows nodes?

For every platform and runtime at a glance, see [Devices & Runtimes](targets/devices.md).

| Your case | Choose | Read |
| --- | --- | --- |
| Private or air-gapped registry (for example ECR or Harbor) | Mirror all release and helper images, including `rc-kube` and `block-archive`. Optionally set `docker.registryMirror` for Docker-in-Docker pulls. | [Registries and upgrades](../operate/registries-and-upgrades.md) |
| <TechMacOS /> Workspaces (`spec.os: darwin`) | A macOS-vz-kubelet node | [macOS (Virtual Kubelet)](targets/for-macos-cluster.md) |
| <TechWindows /> Workspaces (`spec.os: windows`) | A Windows container node, or a Hyper-V host for a full desktop | [Windows 11](targets/for-windows-11-cluster.md), [Windows (Virtual Kubelet)](targets/for-windows-hyperv-cluster.md), [Windows 11 Node Setup](targets/for-windows-11-worker.md) |

## Start from a Helm preset

Helm merges `-f` files from left to right. Start from the closest preset and put your cluster overrides in a second file.

| Preset | Use it for |
| --- | --- |
| `charts/rc/examples/values-kind.yaml` | Local Kind or a single-node dev cluster: `csi-hostpath-sc`, small controller resources, no <TechS3 /> archive |
| `charts/rc/examples/values-baremetal-kata.yaml` | Bare metal or homelab (`kubeadm`, iSCSI or TopoLVM, <TechKata>Kata</TechKata> CLH managed outside the chart): raw `Block` home and <TechDocker /> <KubernetesPVC>PVCs</KubernetesPVC>, `docker.lazy: true`, `runtime.podLevelResources: true`, no `lxcfsDir` |
| `charts/rc/examples/values-baremetal-full-stack.yaml` | Bare metal in one <TechHelm /> release: installs NFD, `kata-deploy` (`kata-clh-runtime-rs`), `spire` with `ClusterSPIFFEID`s and the SPIRE PodCertificateRequest signer, and an optional <KubernetesCSI>CSI driver</KubernetesCSI> next to `rc` |
| `charts/rc/examples/values-eks-production.yaml` | Managed cloud or AWS EKS with Karpenter: Kata CLH and <TechGvisor />, `ext4-block` and `kopia` S3 archives, `PodCertificateRequest` SPIFFE mTLS |
| `charts/rc/examples/values-sysbox-dra-gpu.yaml` | `sysbox-runc` unprivileged Docker-in-Docker, <Kubernetes /> <KubernetesDRA /> (`resource.k8s.io/v1`) GPUs, and a `RuntimeDefinition` overlay |

Install a preset with your overrides:

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-baremetal-kata.yaml \
  -f my-overrides.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

Clone the repository or download the preset file first. If you deploy with Kustomize, see [Installation](installation.md#install-with-kustomize) and the [`rc-manager-config` reference](../../configuration/manager-config.md).

## Next steps

- [Installation](installation.md): install the chart and run the smoke test.
- [Operate](../operate/README.md): how each capability works day to day, including storage volumes, <RcStorageArchive>storage archives</RcStorageArchive>, and <RcWorkspaceWarmPool>warm pools</RcWorkspaceWarmPool>.
- [Helm values reference](../../configuration/helm.md): every chart value.
