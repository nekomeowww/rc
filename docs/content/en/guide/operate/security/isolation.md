# Isolation

This page compares the container runtimes rc supports from a security point of view, and lists every component that runs privileged.

A <KubernetesRuntimeClass /> is the <Kubernetes /> object that selects the low-level runtime of a <KubernetesPod />. rc reads the RuntimeClass name of each <RcWorkspace />, finds a built-in capability preset for it, and applies at most one [RuntimeDefinition](../../../configuration/runtime-definitions.md) on top. The preset decides which features the Workspace may use, such as <TechDocker>Docker-in-Docker</TechDocker>, the GPU mode, and the SPIFFE delivery mode. For installation and <KubernetesNode>node</KubernetesNode> sizing, see [Choose a Runtime](../../deploy/runtimes/README.md). For what is supported on each platform, see the [Support Matrix](../../deploy/support-matrix.md).

## What every Linux Workspace gets

Whatever the runtime, the <TechLinux /> runtime container of a <RcWorkspace /> runs with:

- UID and GID `1000` (`runAsNonRoot: true`);
- `allowPrivilegeEscalation: false`;
- all Linux capabilities dropped;
- the `RuntimeDefault` seccomp profile.

Source: [`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go).

These settings limit what a process can do inside the container. They do not change what the container shares with the <KubernetesNode>node</KubernetesNode>. That depends on the runtime.

## Compare the runtimes

| | `runc` (default) | <TechGvisor /> (`gvisor*`, `runsc*`) | <TechKata>Kata</TechKata> (`kata*`) | <TechSysbox /> (`sysbox*`) |
| --- | --- | --- | --- | --- |
| Kernel | Host kernel, shared with every <KubernetesPod /> on the <KubernetesNode>node</KubernetesNode> | User-space kernel per Pod (gVisor Sentry) in front of the host kernel | Guest kernel in a hardware-virtualized microVM per Pod | Host kernel, with a user namespace (`hostUsers: false`) |
| Fit for untrusted code | No | Yes | Yes | Not stated by rc; see Sysbox's own documentation |
| <TechDocker>Docker-in-Docker</TechDocker> | Privileged sidecar, only with `docker.allowUnsafeDefaultRuntime: true` | Not available | Privileged sidecar inside the microVM | Unprivileged sidecar |
| GPU mode | Host device | NVIDIA `nvproxy` | VFIO passthrough | Host device |
| SPIFFE delivery for <RcDatad /> | <KubernetesCSI /> socket or Pod certificate | CSI socket or Pod certificate | Pod certificate only | CSI socket or Pod certificate |
| <TechLXCFS /> | Supported | Not supported | Not supported | Not supported |

The capability columns come from the built-in presets in [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go). rc picks a preset by the prefix of the <KubernetesRuntimeClass /> name. Any other name, including an empty one, gets the `runc` preset. A <RcRuntimeDefinition /> can override these capabilities for a cluster. The "fit for untrusted code" row follows the [Support Matrix](../../deploy/support-matrix.md), which marks gVisor and Kata as multi-tenant.

> [!NOTE]
> rc does not install these runtimes. It only sets `runtimeClassName` on the Pod. The isolation is as strong as the runtime installed on the node. Check that each RuntimeClass name points at the handler you expect.

### runc

`runc` is the Kubernetes default. Processes are separated from the node by <TechLinux /> namespaces, cgroups, and the settings above, but they share the host kernel. A kernel bug or a privileged container on the same node can break that separation. Use `runc` for local development, single-tenant trusted clusters, or GPU nodes without nested virtualization.

### gVisor

gVisor runs a user-space kernel for each Pod and handles most system calls there, so a process talks to the host kernel only through gVisor. Docker-in-Docker is not available on gVisor, because the preset disables it. A Workspace that enables Docker on gVisor fails runtime resolution with reason `IncompatibleRuntimeCapabilities`.

### Kata

Kata starts each Pod in a lightweight virtual machine with its own guest kernel. A process that breaks out of its container is still inside the VM. Kata needs <TechKVM>`/dev/kvm`</TechKVM> on the node.

Because the VM boundary hides host Unix sockets, Kata Workspaces cannot reach the `csi.spiffe.io` Workload API socket. Use Pod certificates (`dataPlane.podCertificateSigner`) for datad on Kata. See [Choose a SPIFFE delivery mode](sandbox-gateway.md#choose-a-spiffe-delivery-mode).

## Docker-in-Docker

`Workspace.spec.docker.enabled: true` adds a `dockerd` sidecar to the <RcWorkspacePod />, so processes can build and run containers. The sidecar runs as root. Whether it is privileged depends on the runtime's Docker mode ([`internal/k8s/podspec/features/docker/docker.go`](../../../../../../internal/k8s/podspec/features/docker/docker.go)):

| Docker mode | Runtimes | Sidecar | What it means |
| --- | --- | --- | --- |
| `unprivileged` | <TechSysbox /> | Root, not privileged | The runtime's user namespace lets `dockerd` work without `privileged: true`. Block-mode Docker storage is not available. |
| `privileged` | <TechKata>Kata</TechKata> | `privileged: true` inside the guest VM | The sidecar is privileged in the guest kernel, not on the host. The VM boundary still holds. |
| `unsafePrivileged` | `runc` | `privileged: true` on the host | The sidecar has full access to the <KubernetesNode>node</KubernetesNode>. Code that runs in the <RcWorkspace /> can reach it through the Docker socket. |
| `disabled` | <TechGvisor /> | None | The Workspace cannot enable Docker. |

The `unsafePrivileged` mode is behind a gate: Docker on `runc` fails runtime resolution with reason `FeatureGateRefused` unless `docker.allowUnsafeDefaultRuntime: true` is set in [rc-manager-config](../../../reference/manager-config.md#docker).

> [!WARNING]
> Do not set `docker.allowUnsafeDefaultRuntime: true` in a cluster where Workspaces run code you do not trust. A privileged container on `runc` can take over the node and every <KubernetesPod /> on it.

To send Docker Workspaces to a safe runtime by default, set `docker.runtimeClass`, for example to a Kata <KubernetesRuntimeClass />. A <TechLinux /> Workspace that enables Docker and sets no RuntimeClass then uses it.

## Privileged hot-mount helper

On <TechLinux />, rc can add a <RcWorktree /> to a running <RcWorkspace /> without replacing its <KubernetesPod />. This is a hot mount. The runtime Pod has a host directory under `/workspace` with `HostToContainer` mount propagation. For each hot-mounted Worktree, the controller starts a helper Pod on the same <KubernetesNode>node</KubernetesNode>. The helper mounts the Worktree's <KubernetesPVC /> and bind-mounts it into that host directory, and the mount appears inside the runtime Pod ([Workspace runtime design](../../../../../design/workspace-runtime.md)).

The helper Pod ([`internal/objects/workspaces/hot_mount.go`](../../../../../../internal/objects/workspaces/hot_mount.go)):

- runs in the Workspace's <KubernetesNamespace>namespace</KubernetesNamespace>, as root, with `privileged: true` and `allowPrivilegeEscalation: true`;
- uses the `Unconfined` seccomp profile;
- mounts `hostPath` directories under `/var/lib/rc/hot-mounts/<namespace>/<workspace UID>` with `Bidirectional` mount propagation;
- has no <KubernetesServiceAccount /> token;
- runs the Workspace's <RcRunnerImage>runner image</RcRunnerImage>.

If a helper exits without unmounting, the controller starts a privileged cleanup Pod with the same host paths to remove stale mounts.

**The trade-off.** Hot mounts add and remove Worktrees without restarting the Workspace's processes. In return:

- The Workspace namespace must allow privileged Pods with `hostPath` volumes. A Pod Security admission level of `baseline` or `restricted` rejects them.
- Anyone who can create Pods in that namespace can then create privileged Pods too. The default `rc-workspace` Role can create Pods, so processes in a Workspace can as well.

Weigh this before you run untrusted agents in a namespace that allows privileged Pods. A Worktree that is mounted when the Workspace is created is part of the Pod spec and needs no helper.

## Block volume sidecar

When a <TechLinux /> <RcWorkspace /> mounts a raw `Block` volume (for example a `Block` home on <TechKata>Kata</TechKata>), rc adds a native `rc-kube` sidecar that formats, mounts, and holds the device. This sidecar runs as root with `privileged: true` ([`internal/k8s/podspec/container_mount_block.go`](../../../../../../internal/k8s/podspec/container_mount_block.go)). On Kata it is privileged inside the guest VM. [How a `Block` volume is mounted](../storage-volumes.md#how-a-block-volume-is-mounted) shows the sidecar's steps.

## Choose a runtime

| Situation | Suggested runtime |
| --- | --- |
| Local development, one trusted user | `runc` |
| Untrusted agents without <TechDocker />, on <KubernetesNode>nodes</KubernetesNode> without `/dev/kvm` | <TechGvisor /> |
| Untrusted agents that need Docker builds or a full <TechLinux /> kernel | <TechKata>Kata</TechKata> |
| Docker-in-Docker without a VM, on nodes with Sysbox | <TechSysbox /> |

You can mix runtimes in one cluster. Use `defaults.rules` and `rollouts` in [rc-manager-config](../../../configuration/manager-config.md) to route each kind of <RcWorkspace />, and <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> to place each runtime on the right <KubernetesNode>nodes</KubernetesNode>. See [Run several runtimes in one cluster](../../deploy/runtimes/README.md#run-several-runtimes-in-one-cluster) for setup steps.

## See also

- [Security Model](README.md)
- [Custom Resources: RuntimeDefinition](../../../reference/crds/configs/runtime-definition.md)
- [Runtime profiles and DRA GPU design](../../../../../design/runtime-profiles-and-dra-gpu.md)
