# KVM

Only workloads that boot hardware-accelerated microVMs or VMs require <TechLinux /> <TechKVM /> (`/dev/kvm`) on their <KubernetesNode>node</KubernetesNode>. Standard <TechRunc /> and <TechGvisor /> <RcWorkspace>Workspaces</RcWorkspace> run without KVM.

## What needs KVM {#what-needs-kvm}

| Part | Why it needs `/dev/kvm` | How rc places it | Evidence |
| --- | --- | --- | --- |
| <TechKata>Kata</TechKata> CLH <RcWorkspace>Workspaces</RcWorkspace> (`kata-clh-runtime-rs`) | Each <KubernetesPod /> is a Cloud Hypervisor microVM | The Kata runtime is installed only on KVM <KubernetesNode>nodes</KubernetesNode>; a <RcRuntimeDefinition /> can add a node selector | GA (multi-tenant) in the [Support Matrix](../support-matrix.md) |
| <RcActor>needy Actor</RcActor> runner Pods | Each actor runs in a <TechFirecracker /> microVM (the `linux-firecracker` actor driver) | `needy.kvmResource`, `needy.kvmNodeSelector`, `needy.kvmTolerations`, `needy.kvmGroup` | Fake-client and schema tests only |
| The needy daemon, optionally | It builds image layers that are not built yet | `needy.daemonKvm: true` | As above |
| <TechAndroid /> and QEMU <RcDevice>Devices</RcDevice> | Their drivers set `requireKvm`, which defaults to `true` | <RcDeviceDefinition /> driver settings | **Proposed**; see [Concepts](../../get-started/concepts.md#devices) |

What does **not** use node `/dev/kvm`:

- **<TechDocker /> in a Kata Workspace:** `dockerd` runs inside the microVM guest kernel and does not open `/dev/kvm`.
- **Self-managed VMs inside a Workspace:** rc exposes no Workspace setting to mount `/dev/kvm` into a Workspace container. `rc-kube modules --probe` detects whether `/dev/kvm` is usable (see [Verify](#verify)), but no RuntimeDefinition <RcCapability>capability</RcCapability> claims it ([`internal/rckube/module/catalogue.go`](../../../../../../internal/rckube/module/catalogue.go)).

## Prerequisites {#prerequisites}

Run the first three checks on every <KubernetesNode>node</KubernetesNode> that will host KVM workloads; run the remaining checks from your workstation. See [Prepare the nodes](#prepare-the-nodes) for nested VM details.

<Prerequisites>
<Prerequisite title="Hardware virtualization on the node" command="grep -c -E 'vmx|svm' /proc/cpuinfo">

Run on the node. A count above `0` confirms Intel VT-x (`vmx`) or AMD-V (`svm`) is enabled in firmware. Cloud VMs require nested virtualization or bare-metal instances; otherwise use [gVisor](../runtimes/gvisor.md).

</Prerequisite>
<Prerequisite title="The KVM kernel modules are loaded" command="lsmod | grep kvm">

Run on the node. Confirm `kvm` plus `kvm_intel` or `kvm_amd` are loaded.

</Prerequisite>
<Prerequisite title="/dev/kvm exists" command="ls -l /dev/kvm">

Run on the node. Verify `/dev/kvm` is a character device and note its owning group for <RcActor>needy Actors</RcActor>.

</Prerequisite>
<Prerequisite title="The KVM nodes are labeled" command="kubectl get nodes -l feature.node.kubernetes.io/kvm=true">

Applied automatically by Node Feature Discovery or manually; see [Label the KVM nodes](#label-the-kvm-nodes).

</Prerequisite>
<Prerequisite title="needy Actors: a device plugin advertises /dev/kvm" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,KVM:.status.allocatable.devices\.kubevirt\.io/kvm'">

Replace `devices.kubevirt.io/kvm` with your KVM device plugin's resource name. Not required for <TechKata>Kata</TechKata> CLH <RcWorkspace>Workspaces</RcWorkspace>.

</Prerequisite>
</Prerequisites>

## Prepare the nodes {#prepare-the-nodes}

On <KubernetesNode>nodes</KubernetesNode> that are themselves virtual machines, confirm nested virtualization is active (`Y` or `1`):

```sh
# Inside a VM: nested virtualization is on (Y or 1)
cat /sys/module/kvm_intel/parameters/nested 2>/dev/null || cat /sys/module/kvm_amd/parameters/nested
```

Record the numeric GID of the group that owns `/dev/kvm` (typically `kvm`, via `getent group kvm`); needy runner <KubernetesPod>Pods</KubernetesPod> need that GID in `supplementalGroups` to open the device.

## Label the KVM nodes {#label-the-kvm-nodes}

rc schedules KVM workloads using the `feature.node.kubernetes.io/kvm: "true"` label from [Node Feature Discovery](https://github.com/kubernetes-sigs/node-feature-discovery). Enable the bundled subchart to apply it automatically:

```yaml
node-feature-discovery:
  enabled: true
```

Or label KVM <KubernetesNode>nodes</KubernetesNode> manually:

```sh
kubectl label node <node> feature.node.kubernetes.io/kvm=true
```

## Kata CLH Workspaces {#kata-clh-workspaces}

The <TechHelm /> chart's `kata-deploy` defaults ([`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml)) install <TechKata /> only on labeled KVM <KubernetesNode>nodes</KubernetesNode>:

```yaml
kata-deploy:
  enabled: true
  defaultShim:
    amd64: clh-runtime-rs
  nodeSelector:
    feature.node.kubernetes.io/kvm: "true"
```

Pin Kata <RcWorkspacePod>Workspace Pods</RcWorkspacePod> to the same nodes with a <RcRuntimeDefinition /> (from [RuntimeDefinitions](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods)):

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-clh
spec:
  updatePolicy: Pin
  match:
    runtimeClasses: ["kata-*"]
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
```

Full Kata setup (Helm values, Cloud Hypervisor drop-in, and memory sizing): [Kata Containers](../runtimes/kata.md).

## needy Actors {#needy-actors}

Without `needy.kvmResource`, every <RcActor /> blocks with `the manager has no KVM resource (--needy-kvm-resource)`. Configure the `needy` section in `rc-manager-config` (replace the placeholder `kvmGroup: 36` with your nodes' `/dev/kvm` GID):

```yaml
managerConfig:
  config:
    needy:
      image: registry.example.com/needy:<version>
      # The extended resource your KVM device plugin advertises
      kvmResource: devices.kubevirt.io/kvm
      kvmNodeSelector:
        feature.node.kubernetes.io/kvm: "true"
      kvmTolerations:
        - key: example.com/kvm
          operator: Exists
          effect: NoSchedule
      # The GID that owns /dev/kvm on the KVM nodes; 0 adds no group
      kvmGroup: 36
      # Optional: run the daemon on a KVM node too, so it can build image steps
      daemonKvm: false
```

| Field | Flag | What rc does with it |
| --- | --- | --- |
| `needy.kvmResource` | `--needy-kvm-resource` | Adds a limit of `1` of this resource to the first container of the <KubernetesPod />. Required for Actors, and required when `daemonKvm` is `true`. |
| `needy.kvmNodeSelector` | `--needy-kvm-node-selector` | Becomes the Pod's `nodeSelector`. |
| `needy.kvmTolerations` | `--needy-kvm-tolerations` | Becomes the Pod's `tolerations`. |
| `needy.kvmGroup` | `--needy-kvm-group` | When not `0`, becomes the Pod's `securityContext.supplementalGroups`. Must not be negative. |
| `needy.daemonKvm` | `--needy-daemon-kvm` | Applies the same placement and device to the needy daemon. |

Source: `applyKVM` in [`internal/objects/workspaces/needy/specs.go`](../../../../../../internal/objects/workspaces/needy/specs.go), and [Manager configuration](../../../reference/manager-config.md).

- **Helm flag precedence:** The <TechHelm /> value `needyKvmGroup` passes `--needy-kvm-group` to the <RcManager>manager</RcManager>, which overrides `rc-manager-config`. Set the GID in one place only.

> [!IMPORTANT]
> The `needy` section applies at manager startup only. To change it, drain active Actors, edit the configuration, and restart the manager. See [Change `needy` settings](../../../configuration/manager-config.md#change-needy-settings).

## Verify {#verify}

After all [Prerequisites](#prerequisites) pass:

```sh
# A Kata Workspace boots its own guest kernel
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs
rcctl -n smoke-test exec smoke-kata -- uname -r

# A needy runner Pod got the device and the group
kubectl -n <namespace> get pod <actor-runner-pod> \
  -o jsonpath='{.spec.containers[0].resources.limits}{"\n"}{.spec.securityContext.supplementalGroups}'
```

Inside any <KubernetesPod /> running `rc-kube`, `rc-kube modules --probe` runs the `kvm` probe, which succeeds when `/dev/kvm` is a character device that opens read-write and returns `12` from `KVM_GET_API_VERSION` ([`internal/rckube/module/kvm.go`](../../../../../../internal/rckube/module/kvm.go)):

```sh
rcctl -n development exec <workspace> -- /opt/rc/bin/rc-kube modules --probe
```

## Troubleshooting {#troubleshooting}

| Symptom | Cause | Fix |
| --- | --- | --- |
| <RcActor>Actors</RcActor> report `the manager has no KVM resource (--needy-kvm-resource)` | `needy.kvmResource` is empty | Set it and restart the <RcManager>manager</RcManager>. |
| The configuration is rejected with `required when daemonKvm is true` | `daemonKvm: true` without a KVM resource | Set `needy.kvmResource`, or turn `daemonKvm` off. |
| A runner <KubernetesPod /> stays `Pending` | No <KubernetesNode>node</KubernetesNode> advertises the KVM resource, or none matches the selector and tolerations | Check the device plugin, the node labels, and the taints. |
| The `kvm` probe says `cannot use /dev/kvm` | The process may not open the device | Set `needy.kvmGroup` (or the Pod's supplemental groups) to the GID that owns `/dev/kvm`. |
| <TechKata>Kata</TechKata> Pods fail to start on some nodes | The node has no `/dev/kvm`, or Kata is not installed there | Keep `kata-deploy.nodeSelector` and the <RcRuntimeDefinition /> node selector on the same KVM label. |

## Next steps {#next-steps}

- [Isolation](../../operate/security/isolation.md): security boundaries of microVM runtimes.
