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

The `rc` <RcManager>manager</RcManager> always runs on <TechLinux />. Each <RcWorkspace /> selects a target platform via `spec.os` (`linux`, `windows`, or `darwin`) and, on Linux, an isolation runtime via `spec.runtimeClassName`. Alongside Workspaces, rc can schedule <RcDevice>Devices</RcDevice>—persistent simulators, emulators, and device instances running in their own <KubernetesPod>Pods</KubernetesPod>.

## Runtimes and platforms {#runtimes-and-platforms}

Runtimes and <RcDevice>Devices</RcDevice> are grouped below by <KubernetesNode>node</KubernetesNode> operating system; each card links to its setup guide.

- **Maturity labels:** Taken from the [Support Matrix](../support-matrix.md), which details per-platform features (<TechSysbox /> and the Hyper-V provider are not yet listed there).
- **Per-OS Workspace features:** Terminal, GUI, and <RcWorktree /> mount coverage are summarized in the repository README's [platform support table](../../../../../../README.md#platform-support).

### Linux {#linux}

Linux runtimes are resolved from the <KubernetesRuntimeClass /> name prefix (`kata`, `gvisor` / `runsc`, `sysbox`; all other names map to <TechRunc />) and can be overridden with a [RuntimeDefinition](../../../configuration/runtime-definitions.md). See [Choose a Runtime](../runtimes/README.md) and [Isolation](../../operate/security/isolation.md). The iOS simulator Device also runs in a <TechLinux /> <KubernetesPod />.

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

A Virtual Kubelet provider registers a Mac host as a <Kubernetes /> <KubernetesNode>node</KubernetesNode> and runs each <KubernetesPod /> as a <TechMacOS /> virtual machine. Because rc treats these Pods as VMs rather than containers, there is no home <KubernetesPVC />, and <RcRepository /> and <RcWorktree /> mounts are unavailable.

<FeatureGrid min="15rem">

<Feature icon="i-mingcute-apple-fill" kind="Virtual machines" title="macOS (Virtual Kubelet)" :badges="['Beta']" link="for-macos-cluster.md" :items="items.macos" :mark-labels="markLabels">

macOS VMs on a Mac host, run by the `macOS-vz-kubelet` provider.

</Feature>

</FeatureGrid>

### Windows {#windows}

Windows <RcWorkspace>Workspaces</RcWorkspace> run either as Hyper-V virtual machines with an interactive desktop (via Virtual Kubelet) or as headless <TechWindows /> containers on Windows <KubernetesNode>nodes</KubernetesNode>. To join a Windows 11 host as an experimental worker, see [Windows 11 Node Setup](for-windows-11-worker.md).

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
Devices are an experimental `v1alpha1` API. Only iOS simulators using the `x86Sim` driver are released. Other drivers accepted by the schema (`peachSim`, `android`, `qemu`, and `external`—covering <TechAndroid /> emulators, QEMU Linux VMs, and <TechRaspberryPi /> targets) are **proposed** and not executed by rc. See [terms and concepts](../../../../../TERMS_AND_CONCEPTS.md#devices), [Device runtime design](../../../../../design/device-runtime.md), and [Evidence](#device-evidence).
:::

A <RcDevice /> is a persistent virtual or physical device (such as an iOS simulator) running in its own <KubernetesPod />. rc handles scheduling, state persistence, and native endpoint exposure without wrapping UI automation (`tap`, `swipe`, WebDriver), which stays in the device image or calling agent.

Three resources under `devices.rc.ayaka.io/v1alpha1` model Devices:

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

- **Reconcile & lifecycle:** The Device controller ([`internal/controllers/devices/device`](../../../../../../internal/controllers/devices/device/)) reads the <RcDeviceDefinition />, resolves runtime placement with the same <RcRuntimeDefinition /> resolver used for <RcWorkspace>Workspaces</RcWorkspace>, provisions access tokens, and either claims a <RcDeviceWarmPool /> Pod or creates a state <KubernetesPVC />. Inside the Pod, `rc-kube`'s `device` <RcModule /> drives the guest lifecycle: `Paused` pauses the guest in place, while `Suspended` stops the guest and deletes the Pod while keeping the state PVC.
- **Workspace attachment:** Running `rcctl devices attach NAME WORKSPACE` in the same namespace writes `/run/rc/devices/manifest.json` (attached Devices, <KubernetesService /> addresses, and endpoints) plus a scoped per-Device token into the Workspace—without restarting the Workspace Pod or granting Kubernetes credentials.

```sh
rcctl devices list-possible
rcctl -n development devices create ios-dev -d <definition> --workspace dev
rcctl -n development devices port-forward ios-dev stream
```

Full CLI reference: [`rcctl devices`](../../cli/devices.md).

### Evidence {#device-evidence}

| Piece | State in this repository |
| --- | --- |
| <KubernetesCRD>CRDs</KubernetesCRD> and controllers | `DeviceDefinition`, `Device`, and `DeviceWarmPool` controllers are registered in `rc-manager` ([`cmd/rc-manager/main.go`](../../../../../../cmd/rc-manager/main.go)). |
| In-Pod driver | Only the `x86Sim` driver (rootless, KVM-free iOS simulation via <TechX86sim />, [`pkg/x86sim`](../../../../../../pkg/x86sim/)) is implemented in `rc-kube` ([`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)). The schema also accepts `peachSim`, `android`, `qemu`, and `external`, but `rc-kube` has no driver for them. |
| Unit and integration tests | The controllers ([`internal/controllers/devices`](../../../../../../internal/controllers/devices/)), the `x86Sim` driver and lifecycle server ([`internal/datad/deviceserver`](../../../../../../internal/datad/deviceserver/)), the `x86sim` client ([`pkg/x86sim`](../../../../../../pkg/x86sim/)), and [`rcctl devices`](../../../../../../internal/rcctl/commands/devices/) have unit tests. An envtest suite checks the <RcDevice /> and <RcDeviceWarmPool /> watches ([`watches_integration_test.go`](../../../../../../internal/controllers/devices/watches_integration_test.go)). |
| End-to-end test | The Kind e2e suite creates an `x86Sim` Device on the <RcRunnerImage>runner image</RcRunnerImage> and checks that its Pod runs and the `device` Module reports `Running` ([`test/e2e/device_test.go`](../../../../../../test/e2e/device_test.go)). Kind has no simulator image, so the guest boot itself is not tested. |
| Samples | [`config/samples/devices_v1alpha1_*.yaml`](../../../../../../config/samples/) |

## Next steps {#next-steps}

- [Support Matrix](../support-matrix.md): features per platform and runtime.
- [Choose a Runtime](../runtimes/README.md): compare and install `runc`, gVisor, Kata CLH, and Sysbox.
- [Docker (DinD)](../features/docker.md) and [GPUs](../features/gpu.md): runtime-dependent features.
- [Device runtime design](../../../../../design/device-runtime.md): the Device model, including planned drivers.
