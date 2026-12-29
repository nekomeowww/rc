# Isolation

Security comparison of container runtimes supported by rc, plus a complete inventory of components that run with elevated privileges.

A <KubernetesRuntimeClass /> selects the low-level runtime for a <KubernetesPod />. rc matches each <RcWorkspace />'s RuntimeClass prefix to a built-in capability preset, then applies at most one [RuntimeDefinition](../../../configuration/runtime-definitions.md) on top to govern <TechDocker>Docker-in-Docker</TechDocker>, GPU mode, and SPIFFE delivery. For installation and <KubernetesNode>node</KubernetesNode> sizing, see [Choose a Runtime](../../deploy/runtimes/README.md); for platform coverage, see the [Support Matrix](../../deploy/support-matrix.md).

## What every Linux Workspace gets {#what-every-linux-workspace-gets}

Regardless of runtime, every <TechLinux /> <RcWorkspace /> runtime container runs with:

- UID and GID `1000` (`runAsNonRoot: true`)
- `allowPrivilegeEscalation: false`
- All Linux capabilities dropped
- `RuntimeDefault` seccomp profile

Source: [`internal/k8s/podspec/security_context.go`](../../../../../../internal/k8s/podspec/security_context.go).

These settings harden the container process itself, but do not alter what the container shares with the <KubernetesNode>node</KubernetesNode>—that boundary is set by the container runtime.

## Compare the runtimes {#compare-the-runtimes}

| | `runc` (default) | <TechGvisor /> (`gvisor*`, `runsc*`) | <TechKata>Kata</TechKata> (`kata*`) | <TechSysbox /> (`sysbox*`) |
| --- | --- | --- | --- | --- |
| Kernel | Host kernel shared with every <KubernetesPod /> on the <KubernetesNode>node</KubernetesNode> | Per-Pod user-space kernel (gVisor Sentry) in front of the host kernel | Guest kernel inside a hardware-virtualized microVM per Pod | Host kernel with a user namespace (`hostUsers: false`) |
| Fit for untrusted code | No | Yes | Yes | Not stated by rc; consult Sysbox documentation |
| <TechDocker>Docker-in-Docker</TechDocker> | Privileged sidecar (only with `docker.allowUnsafeDefaultRuntime: true`) | Not available | Privileged sidecar inside the microVM | Unprivileged sidecar |
| GPU mode | Host device | NVIDIA `nvproxy` | VFIO passthrough | Host device |
| SPIFFE delivery for <RcDatad /> | <KubernetesCSI /> socket or Pod certificate | CSI socket or Pod certificate | Pod certificate only | CSI socket or Pod certificate |
| <TechLXCFS /> | Supported | Not supported | Not supported | Not supported |

Capability columns reflect built-in presets in [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go), selected by <KubernetesRuntimeClass /> prefix (any other or empty name selects `runc`). A <RcRuntimeDefinition /> can override these capabilities cluster-wide. Multi-tenant suitability follows the [Support Matrix](../../deploy/support-matrix.md).

> [!NOTE]
> rc does not install container runtimes—it only sets `runtimeClassName` on the Pod. Actual isolation depends on the handler configured on your nodes; verify that every RuntimeClass points to the expected runtime handler.

### runc {#runc}

Kubernetes default runtime. Isolates processes with <TechLinux /> namespaces, cgroups, and the container security context above, while sharing the host kernel—meaning a kernel vulnerability or a privileged sibling container can break isolation. Suitable for local development, single-tenant trusted clusters, or GPU nodes without nested virtualization.

### gVisor {#gvisor}

Runs a per-Pod user-space kernel (Sentry) that intercepts most syscalls before they reach the host kernel. The built-in preset disables Docker-in-Docker; enabling Docker on gVisor fails runtime resolution with `IncompatibleRuntimeCapabilities`.

### Kata {#kata}

Launches each Pod inside a lightweight microVM with an isolated guest kernel, requiring <TechKVM>`/dev/kvm`</TechKVM> on worker nodes. A container breakout remains contained inside the VM.

Because host Unix sockets do not cross the VM boundary, Kata Workspaces cannot mount the `csi.spiffe.io` Workload API socket. Use Pod certificates (`dataPlane.podCertificateSigner`) for datad on Kata ([Choose a SPIFFE delivery mode](sandbox-gateway.md#choose-a-spiffe-delivery-mode)).

## Docker-in-Docker {#docker-in-docker}

Setting `Workspace.spec.docker.enabled: true` attaches a `dockerd` sidecar to the <RcWorkspacePod />. The sidecar always runs as root; whether it is privileged depends on the runtime's Docker mode ([`internal/k8s/podspec/features/docker/docker.go`](../../../../../../internal/k8s/podspec/features/docker/docker.go)):

| Docker mode | Runtimes | Sidecar privilege | Security impact |
| --- | --- | --- | --- |
| `unprivileged` | <TechSysbox /> | Root, unprivileged | User namespace runs `dockerd` without `privileged: true`. Block-mode Docker storage is unavailable. |
| `privileged` | <TechKata>Kata</TechKata> | `privileged: true` inside guest VM | Privileged only inside the guest kernel; the microVM boundary still holds. |
| `unsafePrivileged` | `runc` | `privileged: true` on host | Full <KubernetesNode>node</KubernetesNode> access, reachable by code inside the <RcWorkspace /> over the Docker socket. |
| `disabled` | <TechGvisor /> | None | Enabling Docker fails resolution. |

`unsafePrivileged` is gated: Docker on `runc` fails runtime resolution with `FeatureGateRefused` unless `docker.allowUnsafeDefaultRuntime: true` is explicitly set in [rc-manager-config](../../../reference/manager-config.md#docker).

> [!WARNING]
> Never enable `docker.allowUnsafeDefaultRuntime: true` on clusters running untrusted code. A privileged container on `runc` can compromise the host node and every <KubernetesPod /> scheduled on it.

To route Docker-enabled <TechLinux /> Workspaces onto a safe runtime automatically when `runtimeClassName` is omitted, set `docker.runtimeClass` (for example to a Kata <KubernetesRuntimeClass />).

## Hot-mount node plugin {#hot-mount-node-plugin}

On <TechLinux />, rc can hot-mount a <RcWorktree /> into a running <RcWorkspace /> without replacing its <KubernetesPod /> ([ADR 0018](../../../../../adr/0018-hot-mount-worktrees-through-a-node-plugin.md), [Workspace runtime design](../../../../../design/workspace-runtime.md)). The privileged part runs outside the Workspace <KubernetesNamespace>namespace</KubernetesNamespace>:

| Part | Where it runs | Privilege |
| --- | --- | --- |
| Hot-mount bus | Two inline CSI volumes of the `hotmounts.workspaces.rc.ayaka.io` driver on the Workspace Pod, at `/workspace` and `/mnt/rc/worktrees` with `HostToContainer` propagation | None; no `hostPath` |
| Carrier Pod | Workspace namespace, on the Workspace Pod's <KubernetesNode>node</KubernetesNode> | Pod Security `restricted` |
| `rc-node` | DaemonSet in the rc system namespace | Privileged; it mounts and unmounts Worktrees in the bus |

Carrier Pod properties ([`internal/models/carrierpods/carrierpods.go`](../../../../../../internal/models/carrierpods/carrierpods.go)):

- References the hot-mounted Worktree <KubernetesPVC>PVCs</KubernetesPVC> so kubelet stages them on the node. It does not mount them in its own container.
- Runs as a non-root user with `allowPrivilegeEscalation: false`, every capability dropped, a read-only root filesystem, and the `RuntimeDefault` seccomp profile.
- Mounts no <KubernetesServiceAccount /> token.
- Uses the rc-kube image.

The Workspace namespace no longer needs privileged Pods or `hostPath` volumes for hot mounts, so it can enforce the `restricted` Pod Security level when no other feature needs more. Other features can still need it, for example [LXCFS](../../deploy/features/lxcfs.md) or Docker on some runtimes. A RuntimeDefinition can turn hot mounts off with `storage.hotMount.supported: false`; Worktree mounts then become static Pod volumes, and a mount change replaces the runtime Pod.

## Block volume sidecar {#block-volume-sidecar}

When a <TechLinux /> <RcWorkspace /> uses a raw `Block` volume (for example a `Block` home on <TechKata>Kata</TechKata>), rc adds a native `rc-kube` sidecar running as root with `privileged: true` to format, mount, and hold the device ([`internal/k8s/podspec/container_mount_block.go`](../../../../../../internal/k8s/podspec/container_mount_block.go)). Under Kata this privilege remains confined inside the guest VM. See [How a `Block` volume is mounted](../storage-volumes.md#how-a-block-volume-is-mounted).

## Choose a runtime {#choose-a-runtime}

| Workload profile | Recommended runtime |
| --- | --- |
| Local development, single trusted user | `runc` |
| Untrusted agents without <TechDocker />, on <KubernetesNode>nodes</KubernetesNode> lacking `/dev/kvm` | <TechGvisor /> |
| Untrusted agents requiring Docker builds or a full <TechLinux /> kernel | <TechKata>Kata</TechKata> |
| Docker-in-Docker without VMs, on Sysbox-enabled nodes | <TechSysbox /> |

Multiple runtimes can coexist in one cluster: route workloads via `defaults.rules` and `rollouts` in [rc-manager-config](../../../configuration/manager-config.md) and place them on matching <KubernetesNode>nodes</KubernetesNode> with <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition> ([Run several runtimes in one cluster](../../deploy/runtimes/README.md#run-several-runtimes-in-one-cluster)).

## See also {#see-also}

- [Security Model](README.md)
- [Custom Resources: RuntimeDefinition](../../../reference/crds/configs/runtime-definition.md)
- [Runtime profiles and DRA GPU design](../../../../../design/runtime-profiles-and-dra-gpu.md)
