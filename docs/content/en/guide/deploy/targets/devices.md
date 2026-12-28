<script setup>
import Feature from '../../../../../.vitepress/components/features/Feature.vue'
import FeatureGrid from '../../../../../.vitepress/components/features/FeatureGrid.vue'

// Maturity labels come from the Support Matrix; Sysbox and the Hyper-V provider are not in it
// yet. Runtime marks follow `.vitepress/components/runtimes/capabilities.ts`.
const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }

const items = {
  runc: [
    { mark: 'no', text: 'Not a boundary for untrusted code' },
    { mark: 'partial', text: 'Docker only behind `docker.allowUnsafeDefaultRuntime`' },
    { mark: 'yes', text: 'LXCFS resource view' },
    { mark: 'yes', text: 'No `/dev/kvm` needed' },
  ],
  gvisor: [
    { mark: 'yes', text: 'Untrusted code' },
    { mark: 'no', text: 'No Docker inside the Workspace' },
    { mark: 'partial', text: 'No LXCFS: gVisor shows its own `/proc`' },
    { mark: 'yes', text: 'No `/dev/kvm` needed' },
  ],
  kata: [
    { mark: 'yes', text: 'Untrusted code' },
    { mark: 'yes', text: 'Docker inside the guest (privileged)' },
    { mark: 'partial', text: 'No LXCFS: the guest shows its own `/proc`' },
    { mark: 'partial', text: 'Needs `/dev/kvm` on the node' },
  ],
  sysbox: [
    { mark: 'unknown', text: 'Not rated by rc for untrusted code' },
    { mark: 'yes', text: 'Docker without `privileged: true`' },
    { mark: 'no', text: 'No `Block` volumes' },
    { mark: 'yes', text: 'No `/dev/kvm` needed' },
  ],
  ios: [
    { mark: 'yes', text: 'The `x86Sim` driver, rootless and without KVM' },
    { mark: 'yes', text: 'Attaches to a Workspace in the same namespace' },
    { mark: 'partial', text: 'Experimental `v1alpha1` API' },
  ],
  macos: [
    { mark: 'yes', text: 'Xcode, the iOS Simulator, and other macOS-only tools' },
    { mark: 'no', text: 'Environments' },
    { mark: 'no', text: 'Repository and Worktree mounts' },
    { mark: 'no', text: 'Port forwarding' },
  ],
  hyperv: [
    { mark: 'yes', text: 'Desktop capture and GUI automation' },
    { mark: 'yes', text: 'Hyper-V GPU Partitioning (GPU-P)' },
    { mark: 'no', text: 'No home PVC, Repository, or Worktree mounts' },
    { mark: 'partial', text: 'Pod rendering has unit tests; no e2e suite' },
  ],
  windows11: [
    { mark: 'yes', text: 'Repository and Worktree mounts' },
    { mark: 'yes', text: 'Environments' },
    { mark: 'no', text: 'No interactive desktop' },
  ],
}
</script>

# Devices & Runtimes

This page shows where rc can run <RcWorkspace>Workspaces</RcWorkspace>, and introduces <RcDevice>Devices</RcDevice>:
simulators, emulators, and other device instances that rc runs next to
Workspaces.

The `rc` manager always runs on <TechLinux />. A Workspace picks its platform with
`spec.os` (`linux`, `windows`, or `darwin`) and, on Linux, its isolation
runtime with `spec.runtimeClassName`. Each card links to its setup page.

## Runtimes and platforms {#runtimes-and-platforms}

The sections below group the runtimes and <RcDevice>Devices</RcDevice> by the operating system of
the <KubernetesNode>node</KubernetesNode> they run on. The maturity labels are those of the
[Support Matrix](../support-matrix.md), which also lists each platform's
features. <TechSysbox /> and the Hyper-V provider are not in the Support Matrix yet.
Per-OS <RcWorkspace /> features (terminal, GUI, <RcWorktree /> mounts) are in the
[platform support table](../../../../../../README.md#platform-support) of
the repository README.

### Linux {#linux}

Linux runtimes come from the <KubernetesRuntimeClass /> name: rc matches it to a built-in
capability preset by prefix (`kata`, `gvisor` or `runsc`, `sysbox`; anything
else is treated like `runc`), and a
[RuntimeDefinition](../../../configuration/runtime-definitions.md) can
override the preset. See [Choose a Runtime](../runtimes/README.md) and
[Isolation](../../operate/security/isolation.md). The iOS simulator Device
also runs in a <TechLinux /> <KubernetesPod />.

<FeatureGrid min="15rem">

<Feature logo="runc" kind="Container, shared host kernel" title="runc" :badges="['GA (development)']" link="../runtimes/runc.md" :items="items.runc" :mark-labels="markLabels">

The default. For local Kind and trusted single-tenant clusters.

</Feature>

<Feature logo="gvisor" kind="User-space kernel" title="gVisor" :badges="['GA (multi-tenant)']" link="../runtimes/gvisor.md" :items="items.gvisor" :mark-labels="markLabels">

Untrusted agents that do not need Docker, on nodes without `/dev/kvm`.

</Feature>

<Feature logo="kata-containers" kind="MicroVM" title="Kata CLH" :badges="['GA (multi-tenant)']" link="../runtimes/kata.md" :items="items.kata" :mark-labels="markLabels">

Untrusted agents that need Docker, `buildx`, or a full Linux kernel.

</Feature>

<Feature logo="sysbox" kind="Container, user namespace" title="Sysbox" :badges="['GA']" link="../runtimes/sysbox.md" :items="items.sysbox" :mark-labels="markLabels">

Docker on the host kernel, with `hostUsers: false`.

</Feature>

<Feature icon="i-mingcute-cellphone-line" kind="Device" title="iOS simulator" :badges="['Experimental']" link="#devices" :items="items.ios" :mark-labels="markLabels">

Apple iOS simulators as managed Devices, each in its own Linux Pod.

</Feature>

</FeatureGrid>

### macOS {#macos}

A Virtual Kubelet provider registers a Mac host as a <Kubernetes /> node and runs
each Pod as a <TechMacOS /> virtual machine. rc treats such a Pod as a VM, not as a
container: there is no home <KubernetesPVC />, and <RcRepository /> and Worktree mounts are not
available.

<FeatureGrid min="15rem">

<Feature icon="i-mingcute-apple-fill" kind="Virtual machines" title="macOS (Virtual Kubelet)" :badges="['Beta']" link="for-macos-cluster.md" :items="items.macos" :mark-labels="markLabels">

macOS VMs on a Mac host, run by the `macOS-vz-kubelet` provider.

</Feature>

</FeatureGrid>

### Windows {#windows}

Windows Workspaces run either as Hyper-V virtual machines through a Virtual
Kubelet provider, with a desktop, or as <TechWindows /> containers on Windows nodes,
without one. To attach a Windows 11 machine as an experimental worker, see
[Windows 11 Node Setup](for-windows-11-worker.md).

<FeatureGrid min="15rem">

<Feature icon="i-mingcute-windows-fill" kind="Virtual machines" title="Windows (Virtual Kubelet)" :badges="['Desktop']" link="for-windows-hyperv-cluster.md" :items="items.hyperv" :mark-labels="markLabels">

Hyper-V Windows VMs with an interactive desktop session, run by `hyperv-vk`.

</Feature>

<Feature icon="i-mingcute-windows-line" kind="Windows containers" title="Windows 11" :badges="['Experimental', 'Headless']" link="for-windows-11-cluster.md" :items="items.windows11" :mark-labels="markLabels">

Building and testing Windows software in Windows containers.

</Feature>

</FeatureGrid>

## Devices {#devices}

::: warning Experimental
Devices are an experimental `v1alpha1` API. iOS simulators with the `x86Sim`
driver are released. The other drivers that the API accepts (`peachSim`,
`android`, `qemu`, and `external`), and with them <TechAndroid /> emulators, QEMU
Linux virtual machines, and <TechRaspberryPi /> targets, are still **proposed**: rc
does not run them. See the [terms and concepts](../../../../../TERMS_AND_CONCEPTS.md#devices)
and the [Device runtime design](../../../../../design/device-runtime.md).
What is tested is listed under [Evidence](#device-evidence).
:::

A <RcDevice /> is a persistent virtual or physical device, such as an iOS
simulator, that runs in its own <KubernetesPod />. rc schedules it, keeps its state, and
exposes its native endpoints. rc does not wrap UI automation (`tap`, `swipe`,
WebDriver); that belongs in the device image or in an agent above rc.

Three resources in the group `devices.rc.ayaka.io/v1alpha1` describe Devices:

<Cards min="14rem">
  <Card icon="i-mingcute-book-2-line" title="DeviceDefinition" link="../../../reference/crds/devices/device-definition.md" :badges="['Cluster']">
    A catalog entry: platform (<code>AppleiOS</code>, <code>Android</code>, <code>LinuxVM</code>, <code>RaspberryPi</code>, <code>Custom</code>), driver, runtime image, form factor, assets, and endpoints.
  </Card>
  <Card icon="i-mingcute-cellphone-line" title="Device" link="../../../reference/crds/devices/device.md" :badges="['Namespaced']">
    One instance from a definition. <code>spec.desiredState</code> is <code>Running</code>, <code>Paused</code>, or <code>Suspended</code>. It owns a state PVC, a Pod, a Service, and access tokens.
  </Card>
  <Card icon="i-mingcute-flash-line" title="DeviceWarmPool" link="../../../reference/crds/devices/device-warm-pool.md" :badges="['Namespaced']">
    Pre-booted standby Pods (<code>spec.replicas</code>, optionally paused) that a new Device claims to skip a cold boot.
  </Card>
</Cards>

```mermaid
flowchart LR
  def["DeviceDefinition<br/>(cluster)"]
  pool["DeviceWarmPool<br/>standby Pods"]
  dev["Device"]
  pod["Device Pod<br/>rc-kube device Module"]
  pvc[("state PVC")]
  ws["Workspace<br/>/run/rc/devices/"]
  def --> pool
  def --> dev
  pool -. "claim" .-> dev
  dev --> pod
  dev --> pvc
  dev -- "attach: Service address and token" --> ws
  class def,pool,dev device
  class pod device
  class pvc storage
  class ws workspace
```

### How a Device runs {#how-a-device-runs}

The Device controller
([`internal/controllers/devices/device`](../../../../../../internal/controllers/devices/device/))
reads the <RcDeviceDefinition />, plans the runtime through the same
RuntimeDefinition resolver as <RcWorkspace>Workspaces</RcWorkspace>, writes access tokens, and claims a
warm pool Pod or creates a state <KubernetesPVC />. It then starts the Device Pod and drives
the guest through the lifecycle service of the `device` <RcModule /> in `rc-kube`.
Pause pauses the guest in the running Pod. Suspend stops the guest and deletes
the Pod, but keeps the state PVC.

`rcctl devices attach NAME WORKSPACE` attaches a Device to a Workspace in the
same namespace. The controller writes `/run/rc/devices/manifest.json` (the
attached Devices, their <KubernetesService /> addresses, and endpoints) and a scoped token
per Device into the Workspace, without restarting its Pod and without
Kubernetes credentials.

```sh
rcctl devices list-possible
rcctl -n development devices create ios-dev -d <definition> --workspace dev
rcctl -n development devices port-forward ios-dev stream
```

See [`rcctl devices`](../../cli/devices.md) for the other commands.

### Evidence {#device-evidence}

| Piece | State in this repository |
| --- | --- |
| <KubernetesCRD>CRDs</KubernetesCRD> and controllers | `DeviceDefinition`, `Device`, and `DeviceWarmPool` controllers are registered in `rc-manager` ([`cmd/rc-manager/main.go`](../../../../../../cmd/rc-manager/main.go)). |
| In-Pod driver | Only the `x86Sim` driver (rootless, KVM-free iOS simulation, [`pkg/x86sim`](../../../../../../pkg/x86sim/)) is implemented in `rc-kube` ([`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)). The schema also accepts `peachSim`, `android`, `qemu`, and `external`, but `rc-kube` has no driver for them. |
| Unit and integration tests | The controllers ([`internal/controllers/devices`](../../../../../../internal/controllers/devices/)), the `x86Sim` driver and lifecycle server ([`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)), the `x86sim` client ([`pkg/x86sim`](../../../../../../pkg/x86sim/)), and [`rcctl devices`](../../../../../../internal/rcctl/commands/devices/) have unit tests. An envtest suite checks the <RcDevice /> and <RcDeviceWarmPool /> watches ([`watches_integration_test.go`](../../../../../../internal/controllers/devices/watches_integration_test.go)). |
| End-to-end test | The Kind e2e suite creates an `x86Sim` Device on the <RcRunnerImage>runner image</RcRunnerImage> and checks that its Pod runs and the `device` Module reports `Running` ([`test/e2e/device_test.go`](../../../../../../test/e2e/device_test.go)). Kind has no simulator image, so the guest boot itself is not tested. |
| Samples | [`config/samples/devices_v1alpha1_*.yaml`](../../../../../../config/samples/) |

## Next steps {#next-steps}

- [Support Matrix](../support-matrix.md): features per platform and runtime.
- [Choose a Runtime](../runtimes/README.md): compare and install `runc`, gVisor, Kata CLH, and Sysbox.
- [Docker (DinD)](../features/docker.md) and [GPUs](../features/gpu.md): runtime-dependent features.
- [Device runtime design](../../../../../design/device-runtime.md): the Device model, including the drivers that are still planned.
