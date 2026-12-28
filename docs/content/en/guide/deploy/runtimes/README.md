<script setup>
import Feature from '../../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../../.vitepress/components/features/FeatureGrid.vue'
import IsolationLevels from '../../../../../.vitepress/components/runtimes/IsolationLevels.vue'
import RuntimeChooser from '../../../../../.vitepress/components/runtimes/RuntimeChooser.vue'
import RuntimeMatrix from '../../../../../.vitepress/components/runtimes/RuntimeMatrix.vue'

// Marks and capability modes come from `.vitepress/components/runtimes/capabilities.ts`, and
// the chooser's decision from `chooseRuntime` in `.vitepress/components/deploy/plan.ts`.
const levels = [
  {
    title: 'Shared host kernel',
    boundary: 'Linux namespaces, cgroups, and seccomp',
    runtimes: [
      { logo: 'runc', label: 'runc' },
      { logo: 'sysbox', label: 'Sysbox' },
    ],
    isolates: [
      { text: 'Files, processes, and network of each Pod', covered: true },
      { text: 'Root in the container (Sysbox, with `hostUsers: false`)', covered: true },
      { text: 'The host kernel', covered: false },
    ],
    costs: [
      'No overhead',
      'A kernel bug or a privileged container can reach the node',
    ],
  },
  {
    title: 'User-space kernel',
    boundary: 'gVisor Sentry, one per Pod',
    runtimes: [
      { logo: 'gvisor', label: 'gVisor' },
    ],
    isolates: [
      { text: 'Files, processes, and network of each Pod', covered: true },
      { text: 'Most system calls, handled by gVisor', covered: true },
      { text: 'Docker inside the Workspace', covered: false },
    ],
    costs: [
      'Slower system calls, such as many small file reads',
    ],
  },
  {
    title: 'MicroVM',
    boundary: 'A guest kernel in a KVM virtual machine',
    runtimes: [
      { logo: 'kata-containers', label: 'Kata Containers' },
    ],
    isolates: [
      { text: 'Files, processes, and network of each Pod', covered: true },
      { text: 'The host kernel: each Pod has a guest kernel', covered: true },
      { text: 'Docker, privileged inside the guest only', covered: true },
    ],
    costs: [
      'Needs `/dev/kvm` on the node',
      'A slower start',
      'Guest memory up to the Pod `limits.memory`',
    ],
  },
]

const levelLabels = {
  caption: 'Isolation levels',
  isolates: 'What it isolates',
  costs: 'What it costs',
  covered: 'Isolated:',
  notCovered: 'Not isolated:',
}

const matrixRuntimes = {
  runc: { title: 'runc', link: 'runc.md' },
  gvisor: { title: 'gVisor', link: 'gvisor.md' },
  kata: { title: 'Kata CLH', link: 'kata.md' },
  sysbox: { title: 'Sysbox', link: 'sysbox.md' },
}

const matrixLabels = {
  capability: 'Capability',
  close: 'Close',
  caption: 'Runtime capabilities',
  marks: { yes: 'Yes', no: 'No', partial: 'With a condition', unknown: 'Not stated by rc' },
}

const rows = [
  {
    id: 'untrusted',
    title: 'Untrusted code',
    link: '../support-matrix.md',
    cells: {
      runc: { note: 'Processes share the host kernel with every Pod on the node.' },
      sysbox: { note: 'rc does not rate Sysbox for untrusted code. It runs on the host kernel with a user namespace (`hostUsers: false`). See the Sysbox documentation for its threat model.' },
    },
  },
  {
    id: 'docker',
    title: 'Docker',
    link: '../features/docker.md#runtime-compatibility',
    cells: {
      runc: { note: 'A privileged `dockerd` sidecar on the host. Refused with `FeatureGateRefused` unless `docker.allowUnsafeDefaultRuntime: true`. Trusted clusters only.' },
      gvisor: { note: 'A Workspace that enables Docker fails with `IncompatibleRuntimeCapabilities`.' },
      kata: { note: 'The sidecar is privileged inside the guest VM, not on the host. Use `docker.lazy: true`.' },
      sysbox: { note: 'The sidecar runs as root without `privileged: true`. Docker storage cannot use `Block`.' },
    },
  },
  {
    id: 'gpu',
    title: 'GPUs',
    link: '../features/gpu.md#match-the-runtime',
    cells: {
      gvisor: { note: 'gVisor `nvproxy` passes CUDA calls through to the host driver.' },
      kata: { note: 'PCIe passthrough into the microVM. With DRA, use `driverType: VFIO`. Docker inside the Workspace gets no CDI spec.' },
    },
  },
  {
    id: 'block',
    title: '`Block` volumes',
    link: '../../operate/storage-volumes.md#choose-a-mode',
    cells: {
      runc: { note: 'Allowed by the preset, but each volume adds a privileged `mount-block` sidecar on the host. Use it on trusted clusters only.' },
      kata: { note: 'The PVC reaches the guest as a `virtio-blk` disk. This avoids `virtio-fs` and enables `ext4-block` archives.' },
    },
  },
  {
    id: 'lxcfs',
    title: 'LXCFS',
    link: '../features/lxcfs.md',
    cells: {
      gvisor: { note: 'gVisor already shows a sandbox-scoped `/proc` and `/sys`. Do not set `lxcfsDir` for these nodes.' },
      kata: { note: 'The guest kernel already shows its own `/proc` and `/sys`. Do not set `lxcfsDir` for these nodes.' },
      sysbox: { note: 'The preset sets `storage.lxcfs.supported: false`, so rc does not mount LXCFS.' },
    },
  },
  {
    id: 'dataPlane',
    title: 'datad mTLS',
    link: '../../connect/data-plane.md',
    cells: {
      runc: { note: 'Both SPIFFE modes: `CSI` and `PodCertificate`.' },
      gvisor: { note: 'Both SPIFFE modes: `CSI` and `PodCertificate`.' },
      sysbox: { note: 'Both SPIFFE modes: `CSI` and `PodCertificate`.' },
      kata: { note: 'Requires configuration: set `spiffe.mode: podCertificate`, which needs Kubernetes 1.37 or the `PodCertificateRequest` feature gates. The host SPIRE socket cannot cross `virtio-fs` into the VM, so the `CSI` mode does not work.' },
    },
  },
  {
    id: 'resize',
    title: 'Resize',
    link: '../../../configuration/runtime-definitions.md#capabilities',
    cells: {
      gvisor: { note: 'rc applies a new CPU or memory size by replacing the Pod, so the Workspace restarts.' },
      kata: { note: 'rc applies a new CPU or memory size by replacing the Pod, so the Workspace restarts.' },
      sysbox: { note: 'rc applies a new CPU or memory size by replacing the Pod, so the Workspace restarts.' },
    },
  },
  {
    id: 'noKvm',
    title: 'No `/dev/kvm`',
    link: '../features/kvm.md',
    cells: {
      kata: { note: 'Each Pod is a Cloud Hypervisor microVM, so the node needs KVM.' },
    },
  },
  {
    id: 'warmPool',
    title: 'Warm pools',
    link: '../../operate/warm-pools.md',
    cells: {
      kata: { note: 'Works when the Workspace `spec.resources` matches the pool template.' },
    },
  },
  {
    id: 'platforms',
    title: 'Windows, macOS',
    hint: 'Linux Workspaces only',
    link: '../targets/devices.md',
  },
  {
    id: 'warmResume',
    title: 'Warm resume',
    hint: 'Reference baseline',
    link: '../../operate/performance.md#reference-baselines',
    cells: {
      kata: { note: 'Measured with `Block` volumes, `docker.lazy: true`, and `overhead_vcpus = 0`.' },
    },
  },
  {
    id: 'maturity',
    title: 'Maturity',
    link: '../support-matrix.md',
    cells: {
      runc: { text: 'GA (development)', note: 'The Kind e2e suite runs every Workspace test on the default runtime, including Docker in `UnsafePrivileged` mode.' },
      gvisor: { text: 'GA (multi-tenant)', note: 'Support Matrix label and the reference baselines on Performance. The repository has no automated test on a real gVisor node.' },
      kata: { text: 'GA (multi-tenant)', note: 'Support Matrix label and the reference baselines on Performance. The repository has no automated test on a real Kata node.' },
      sysbox: { text: 'GA', note: 'GA, tested by the maintainers. In the repository, unit tests check the preset, and a kwok e2e test checks the rendered Pod. Sysbox has no column in the Support Matrix yet.' },
    },
  },
]

const chooserLabels = {
  title: 'What do your Workspaces need?',
  hint: 'Check every line that applies. The recommendation updates as you choose.',
  recommended: 'Recommended runtime',
  alternatives: 'Also consider',
  reset: 'Clear answers',
}

const questions = [
  { id: 'untrusted', icon: 'i-mingcute-safe-shield-line', title: 'Workspaces run code I do not trust', description: 'AI agents, or users from other teams' },
  { id: 'docker', icon: 'i-mingcute-layers-line', title: 'Workspaces need Docker or buildx' },
  { id: 'gpu', icon: 'i-mingcute-gpu-line', title: 'Workspaces need GPUs' },
  { id: 'noKvm', icon: 'i-mingcute-chip-line', title: 'My nodes have no /dev/kvm', description: 'For example regular cloud VMs without nested virtualization' },
  { id: 'dataPlane', icon: 'i-mingcute-terminal-line', title: 'SSH or SDK access through datad' },
  { id: 'platforms', icon: 'i-mingcute-windows-line', title: 'Windows or macOS Workspaces' },
]

const chooserRuntimes = {
  runc: { title: 'runc', link: 'runc.md', summary: 'The default. Shares the host kernel. For trusted clusters.' },
  gvisor: { title: 'gVisor', link: 'gvisor.md', summary: 'A user-space kernel per Pod. No Docker, and no KVM needed.' },
  kata: { title: 'Kata Containers', link: 'kata.md', summary: 'A KVM microVM per Pod. Runs Docker inside the guest.' },
  sysbox: { title: 'Sysbox', link: 'sysbox.md', summary: 'Docker without `privileged: true`, on the host kernel in a user namespace.' },
}

const notes = {
  unsafeDocker: 'Docker on `runc` runs a privileged sidecar on the host kernel. It needs `docker.allowUnsafeDefaultRuntime: true` and is only for trusted, single-tenant clusters such as local Kind.',
  kataPodCertificate: 'Kata supports only the `PodCertificate` SPIFFE mode, which needs Kubernetes 1.37 or later, or the `PodCertificateRequest` and `ClusterTrustBundle` feature gates.',
  noKvmDocker: 'Kata needs `/dev/kvm`. Without it, gVisor isolates untrusted code but cannot run Docker. Add KVM nodes for Docker Workspaces, or leave Docker off.',
  sysboxDocker: 'Sysbox runs `dockerd` without `privileged: true`, on the host kernel. rc does not rate it for untrusted code.',
  kataKernel: 'Choose Kata instead when agents need a full Linux kernel and your nodes have `/dev/kvm`.',
  gpuMode: 'Every runtime has a GPU mode: host devices on `runc` and Sysbox, `nvproxy` on gVisor, and VFIO passthrough on Kata. Check that your GPU driver serves that mode.',
  platforms: 'Runtimes apply to Linux Workspaces only. Windows and macOS Workspaces run on their own nodes. See Devices & Runtimes.',
}
</script>

# Choose a Runtime

This page helps you choose the container runtime that runs your <TechLinux /> <RcWorkspacePod>Workspace Pods</RcWorkspacePod>, and run several runtimes in one cluster.

The <Kubernetes /> <KubernetesRuntimeClass /> of a <KubernetesPod /> selects its low-level runtime. rc sets `runtimeClassName` on each Workspace Pod and reads the name to decide what the <RcWorkspace /> may use. It picks a built-in preset by the lowercase prefix of the name (`kata`, `gvisor` or `runsc`, `sysbox`; any other name gets the `runc` preset). A [RuntimeDefinition](../../../configuration/runtime-definitions.md) can change the preset. rc does not install runtimes. The isolation is as strong as the runtime installed on the <KubernetesNode>node</KubernetesNode>.

## Isolation levels

The runtimes differ in what sits between a <RcWorkspace /> process and the host kernel. More isolation costs more.

<IsolationLevels :levels="levels" :labels="levelLabels" />

Every <TechLinux /> runtime container also runs as UID `1000`, with all Linux capabilities dropped, no privilege escalation, and the `RuntimeDefault` seccomp profile. For the threat model and every privileged component, see [Isolation](../../operate/security/isolation.md).

## Compare the runtimes {#compare-the-runtimes}

Select a row title to open its guide, and a value with an info mark to read its note. On a narrow screen, scroll the table sideways.

<RuntimeMatrix :labels="matrixLabels" :runtimes="matrixRuntimes" :rows="rows" />

**Evidence.** The <TechDocker />, GPU, volume, <TechLXCFS />, SPIFFE, and resize rows come from the built-in presets in [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go), which [`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go) tests. They say what rc allows, not what the runtime on your <KubernetesNode>node</KubernetesNode> does. The kwok e2e test [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) checks the rendered <TechSysbox /> <KubernetesPod /> and the refusal of Docker on <TechGvisor />. The Maturity row says what backs each runtime on real nodes.

## Find your runtime {#find-your-runtime}

<RuntimeChooser :labels="chooserLabels" :questions="questions" :runtimes="chooserRuntimes" :notes="notes" />

The chooser uses the same planner as the wizard on the [Deployment Guide](../README.md#plan-your-deployment). In short:

| Your case | Runtime |
| --- | --- |
| Local Kind, or one trusted team | [runc](runc.md) |
| Untrusted agents without <TechDocker />, or <KubernetesNode>nodes</KubernetesNode> without `/dev/kvm` | [gVisor](gvisor.md) |
| Untrusted agents that need Docker, `buildx`, or a full <TechLinux /> kernel | [Kata Containers](kata.md) |
| Docker without a privileged container and without a VM | [Sysbox](sysbox.md) |

## Run several runtimes in one cluster {#run-several-runtimes-in-one-cluster}

One cluster can run several runtimes. A common setup has <TechKata>Kata</TechKata> on <TechKVM /> <KubernetesNode>nodes</KubernetesNode> for <TechDocker /> <RcWorkspace>Workspaces</RcWorkspace> and <TechGvisor /> on standard nodes for light sandboxes. Four settings route each Workspace:

| What | Where | Example |
| --- | --- | --- |
| Which <KubernetesRuntimeClass /> a Workspace gets | `spec.runtimeClassName`, `defaults.workspace.runtimeClassName` and `defaults.rules`, and `docker.runtimeClass` for Workspaces that enable Docker | Docker Workspaces go to `kata-clh-runtime-rs`, others to `gvisor` |
| Which nodes each runtime runs on | A <RcRuntimeDefinition /> with `spec.pod.nodeSelector` and `tolerations` | `kata-*` to `feature.node.kubernetes.io/kvm: "true"` |
| Storage and archive settings per runtime | `rollouts` rules with `matchRuntimeClasses` | `Block` homes on `kata-*`, `Filesystem` elsewhere |
| <TechLXCFS /> | `runtime.lxcfsDir`, cleared per runtime with `rollouts.lxcfsDir` | On for `runc`, off for `kata-*` and `gvisor` |

`docker.runtimeClass` wins over `defaults.workspace.runtimeClassName` for a Workspace that enables Docker and sets no `spec.runtimeClassName`. See [Configuration](../../../configuration/README.md) for the full order.

### Kata and gVisor in one cluster {#kata-and-gvisor-in-one-cluster}

Start from the [Kata values](kata.md#deploy-kata-clh-with-lazy-docker-in-docker). Set the base default to `Filesystem`, and route the Kata-specific values with `rollouts`:

```diff
     defaults:
       workspace:
-        runtimeClassName: kata-clh-runtime-rs
         storage:
           storageClassName: topolvm-thin
-          volumeMode: Block
-        docker:
-          enabled: true
+          volumeMode: Filesystem
+    rollouts:
+      homeVolumeMode:
+        default: Filesystem
+        rules:
+          - name: kata-virtio-blk
+            matchRuntimeClasses: ["kata-*"]
+            value: Block
+      dockerStorageVolumeMode:
+        default: filesystem
+        rules:
+          - name: kata-docker-block
+            matchRuntimeClasses: ["kata-*"]
+            value: block
+      features:
+        dockerLazy:
+          default: true
```

<details>
<summary>Full mixed-cluster Helm values</summary>

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
      # Do not set lxcfsDir on Kata and gVisor only clusters, or Pods fail with FailedMount.
    docker:
      runtimeClass: kata-clh-runtime-rs
      dindImage: docker:28-dind
      storageClass: topolvm-thin
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        storage:
          storageClassName: topolvm-thin
          volumeMode: Filesystem
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      dockerStorageVolumeMode:
        default: filesystem
        rules:
          - name: kata-docker-block
            matchRuntimeClasses: ["kata-*"]
            value: block
      features:
        dockerLazy:
          default: true
```

</details>

`charts/rc/examples/values-eks-production.yaml` is a complete preset for this setup, with <TechS3 /> archives routed per runtime (`ext4-block` on Kata, `kopia` with `job` restore on gVisor). For how rules match, see [Progressive Rollouts](../../../configuration/rollouts.md). To place each runtime on its nodes, see [Place each runtime on its nodes](#place-each-runtime-on-its-nodes).

### Place each runtime on its nodes {#place-each-runtime-on-its-nodes}

Give each runtime one [RuntimeDefinition](../../../configuration/runtime-definitions.md) with its node placement. When their `runtimeClasses` globs do not overlap, no workload has two candidates and no `priority` is needed:

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: gvisor-nodes
spec:
  match:
    runtimeClasses: ["gvisor*", "runsc*"]
  pod:
    nodeSelector:
      sandbox.example.com/runtime: gvisor
---
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-clh
spec:
  match:
    runtimeClasses: ["kata-*"]
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
```

A special case, such as Kata Workspaces with GPUs on KVM nodes that have GPUs, needs a second definition with a higher `priority`. Definitions do not stack, so it repeats the KVM selector:

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-gpu
spec:
  priority: 50
  match:
    runtimeClasses: ["kata-*"]
    when: "hasGPU || hasResourceClaims"
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
      accelerator: nvidia-gpu
```

With <TechHelm />, put each definition under `runtimeDefinitions`. See [Helm Chart](../../../configuration/helm.md#runtimedefinitions). To check which definition a Workspace got, see [Check the result](../../../configuration/runtime-definitions.md#check-the-result).

| Mistake | What you see | Fix |
| --- | --- | --- |
| Two definitions select the same workload at the same priority | `RuntimeResolved=False`, reason `RuntimeDefinitionTie` | Give one a higher `priority`, or narrow `spec.match` |
| Expecting two definitions to combine | Fields of the lower-priority one are missing. `rcctl doctor` reports `RuntimeDefinitionStacking` | Merge them into one definition per target |
| A VM runtime whose RuntimeClass name has no known prefix, such as `my-vm` | It gets the `runc` preset: unsafe Docker, LXCFS, in-place resize | Rename the RuntimeClass, or write a definition with the right capabilities |
| Docker placement still in `docker.nodeSelector` or `docker.tolerations` | Ignored. `rcctl doctor` reports `LegacyDockerPlacement` | Move the placement into a definition that matches the Docker RuntimeClass |

### Set LXCFS for each runtime {#set-lxcfs-for-each-runtime}

LXCFS gives a `runc` Workspace its own view of memory, CPUs, and uptime. Kata and gVisor already show a guest-scoped `/proc` and `/sys`.

| Cluster | `runtime.lxcfsDir` |
| --- | --- |
| Kata or gVisor only | Do not set it. On a node without LXCFS, kubelet fails <KubernetesPod /> startup with `FailedMount`. |
| `runc` only | Install LXCFS on the nodes and set `/var/lib/lxcfs`. |
| `runc` mixed with Kata or gVisor | Set `/var/lib/lxcfs` and clear it for `kata-*` and `gvisor` with `rollouts.lxcfsDir`. |

See [LXCFS](../features/lxcfs.md) for the values and node setup.

## Next steps

<FeatureGrid min="15rem">

<Feature logo="runc" kind="Container" title="runc" :badges="['Default']" link="runc.md">

The default runtime, and Docker behind the unsafe gate.

</Feature>

<Feature logo="gvisor" kind="User-space kernel" title="gVisor" :badges="['GA']" link="gvisor.md">

Agent sandboxes on nodes without KVM.

</Feature>

<Feature logo="kata-containers" kind="MicroVM" title="Kata Containers" :badges="['GA']" link="kata.md">

A KVM microVM per Pod, with Docker.

</Feature>

<Feature logo="sysbox" kind="Container" title="Sysbox" :badges="['GA']" link="sysbox.md">

Docker without a privileged container.

</Feature>

<Feature icon="i-lucide-sliders-horizontal" title="RuntimeDefinitions" link="../../../configuration/runtime-definitions.md">

Change a preset and place a runtime on its nodes.

</Feature>

</FeatureGrid>
