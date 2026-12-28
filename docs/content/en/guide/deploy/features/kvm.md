# KVM

This page shows which parts of rc need the <TechLinux /> <TechKVM /> device (`/dev/kvm`), how
to prepare <KubernetesNode>nodes</KubernetesNode> for them, and how rc places those <KubernetesPod>Pods</KubernetesPod> on KVM nodes.

KVM is the hypervisor in the Linux kernel. A Pod that starts a virtual machine
with hardware acceleration needs `/dev/kvm` on its node. Most rc <RcWorkspace>Workspaces</RcWorkspace> do
not: `runc` and <TechGvisor /> Workspaces run without it. You need KVM nodes only for
the parts in the next table.

## What needs KVM

| Part | Why it needs `/dev/kvm` | How rc places it | Evidence |
| --- | --- | --- | --- |
| <TechKata>Kata</TechKata> CLH <RcWorkspace>Workspaces</RcWorkspace> (`kata-clh-runtime-rs`) | Each <KubernetesPod /> is a Cloud Hypervisor microVM | The Kata runtime is installed only on KVM <KubernetesNode>nodes</KubernetesNode>; a <RcRuntimeDefinition /> can add a node selector | GA (multi-tenant) in the [Support Matrix](../support-matrix.md) |
| <RcActor>needy Actor</RcActor> runner Pods | Each actor runs in a <TechFirecracker /> microVM (the `linux-firecracker` actor driver) | `needy.kvmResource`, `needy.kvmNodeSelector`, `needy.kvmTolerations`, `needy.kvmGroup` | Fake-client and schema tests only |
| The needy daemon, optionally | It builds image layers that are not built yet | `needy.daemonKvm: true` | As above |
| <TechAndroid /> and QEMU <RcDevice>Devices</RcDevice> | Their drivers set `requireKvm`, which defaults to `true` | <RcDeviceDefinition /> driver settings | **Proposed**; see [Concepts](../../get-started/concepts.md#devices) |

Two things do not need KVM on the node:

- **<TechDocker /> in a Kata Workspace.** `dockerd` runs inside the microVM, so it does
  not use `/dev/kvm` itself.
- **A Workspace that runs its own VMs.** rc has no Workspace setting that adds
  `/dev/kvm` to a Workspace container today. `rc-kube modules --probe` reports
  whether a Pod has a usable KVM device (see [Verify](#verify)), but no
  RuntimeDefinition <RcCapability>capability</RcCapability> claims it
  ([`internal/rckube/module/catalogue.go`](../../../../../../internal/rckube/module/catalogue.go)).

## Prerequisites {#prerequisites}

The first three checks run on each <KubernetesNode>node</KubernetesNode> that should run KVM workloads. The
others run from your machine. [Prepare the nodes](#prepare-the-nodes) explains
the node checks.

<Prerequisites>
<Prerequisite title="Hardware virtualization on the node" command="grep -c -E 'vmx|svm' /proc/cpuinfo">

Run it on the node. A number above 0 means Intel VT-x (`vmx`) or AMD-V (`svm`), turned on in the firmware. On a cloud VM, you need an instance type with nested virtualization, or a bare-metal instance; otherwise use [gVisor](../runtimes/gvisor.md).

</Prerequisite>
<Prerequisite title="The KVM kernel modules are loaded" command="lsmod | grep kvm">

Run it on the node. Look for `kvm` and `kvm_intel` or `kvm_amd`.

</Prerequisite>
<Prerequisite title="/dev/kvm exists" command="ls -l /dev/kvm">

Run it on the node. A character device; note the group that owns it for <RcActor>needy Actors</RcActor>.

</Prerequisite>
<Prerequisite title="The KVM nodes are labeled" command="kubectl get nodes -l feature.node.kubernetes.io/kvm=true">

Node Feature Discovery sets the label, or you set it yourself. See [Label the KVM nodes](#label-the-kvm-nodes).

</Prerequisite>
<Prerequisite title="needy Actors: a device plugin advertises /dev/kvm" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,KVM:.status.allocatable.devices\.kubevirt\.io/kvm'">

For example `devices.kubevirt.io/kvm`; put your plugin's resource name in the command. <TechKata>Kata</TechKata> CLH <RcWorkspace>Workspaces</RcWorkspace> do not need it.

</Prerequisite>
</Prerequisites>

## Prepare the nodes

Besides the node checks in [Prerequisites](#prerequisites), check nested virtualization on a <KubernetesNode>node</KubernetesNode> that is itself a VM:

```sh
# Inside a VM: nested virtualization is on (Y or 1)
cat /sys/module/kvm_intel/parameters/nested 2>/dev/null || cat /sys/module/kvm_amd/parameters/nested
```

Note the group that owns `/dev/kvm` (often `kvm`) and its numeric GID
(`getent group kvm`). needy runner <KubernetesPod>Pods</KubernetesPod> need that GID as a supplemental group
to open the device.

## Label the KVM nodes

rc places KVM workloads with a <KubernetesNode>node</KubernetesNode> label. The chart uses
`feature.node.kubernetes.io/kvm: "true"`, the label that
[Node Feature Discovery](https://github.com/kubernetes-sigs/node-feature-discovery)
sets on nodes with KVM. Turn on the bundled subchart to install it:

```yaml
node-feature-discovery:
  enabled: true
```

Or label the nodes yourself:

```sh
kubectl label node <node> feature.node.kubernetes.io/kvm=true
```

## Kata CLH Workspaces

The chart can install <TechKata /> with `kata-deploy`. Its defaults in
[`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) put the
runtime only on labeled KVM <KubernetesNode>nodes</KubernetesNode>:

```yaml
kata-deploy:
  enabled: true
  defaultShim:
    amd64: clh-runtime-rs
  nodeSelector:
    feature.node.kubernetes.io/kvm: "true"
```

Then pin Kata <RcWorkspacePod>Workspace Pods</RcWorkspacePod> to the same nodes with a <RcRuntimeDefinition />. This
is the example from [RuntimeDefinitions](../../../configuration/runtime-definitions.md#kata-kvm-nodes-block-storage-pinned-pods):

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

For the full Kata setup (<TechHelm /> values, the Cloud Hypervisor drop-in, and memory
sizing), see [Kata Containers](../runtimes/kata.md).

## needy Actors

Actors cannot run until the <RcManager>manager</RcManager> knows the KVM resource. Without
`needy.kvmResource`, every <RcActor /> reports `the manager has no KVM resource
(--needy-kvm-resource)`. Set the `needy` section of `rc-manager-config`:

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

Source: `applyKVM` in
[`internal/objects/workspaces/needy/specs.go`](../../../../../../internal/objects/workspaces/needy/specs.go),
and the fields in [Manager configuration](../../../reference/manager-config.md).

The <TechHelm /> value `needyKvmGroup` passes `--needy-kvm-group` to the manager, and a
flag wins over the <KubernetesConfigMap />. Set the group in one place only.

> [!IMPORTANT]
> The `needy` section applies at manager startup only. To change it, drain
> active Actors, edit the configuration, and restart the manager. See
> [Change `needy` settings](../../../configuration/manager-config.md#change-needy-settings).

The `36` above is a placeholder. Use the GID from your nodes.

## Verify

After the [Prerequisites](#prerequisites) pass:

```sh
# A Kata Workspace boots its own guest kernel
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs
rcctl -n smoke-test exec smoke-kata -- uname -r

# A needy runner Pod got the device and the group
kubectl -n <namespace> get pod <actor-runner-pod> \
  -o jsonpath='{.spec.containers[0].resources.limits}{"\n"}{.spec.securityContext.supplementalGroups}'
```

Inside any <KubernetesPod /> with `rc-kube`, `rc-kube modules --probe` runs a `kvm` probe. It
passes when `/dev/kvm` is a character device that opens read-write and answers
`KVM_GET_API_VERSION` with `12`
([`internal/rckube/module/kvm.go`](../../../../../../internal/rckube/module/kvm.go)):

```sh
rcctl -n development exec <workspace> -- /opt/rc/bin/rc-kube modules --probe
```

## Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| <RcActor>Actors</RcActor> report `the manager has no KVM resource (--needy-kvm-resource)` | `needy.kvmResource` is empty | Set it and restart the <RcManager>manager</RcManager>. |
| The configuration is rejected with `required when daemonKvm is true` | `daemonKvm: true` without a KVM resource | Set `needy.kvmResource`, or turn `daemonKvm` off. |
| A runner <KubernetesPod /> stays `Pending` | No <KubernetesNode>node</KubernetesNode> advertises the KVM resource, or none matches the selector and tolerations | Check the device plugin, the node labels, and the taints. |
| The `kvm` probe says `cannot use /dev/kvm` | The process may not open the device | Set `needy.kvmGroup` (or the Pod's supplemental groups) to the GID that owns `/dev/kvm`. |
| <TechKata>Kata</TechKata> Pods fail to start on some nodes | The node has no `/dev/kvm`, or Kata is not installed there | Keep `kata-deploy.nodeSelector` and the <RcRuntimeDefinition /> node selector on the same KVM label. |

## Next steps

- [Isolation](../../operate/security/isolation.md): what a microVM isolates.
