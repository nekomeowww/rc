<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: 'Not a boundary for untrusted code: Pods share the host kernel' },
  { id: 'docker', text: 'Docker only behind `docker.allowUnsafeDefaultRuntime`, privileged on the host' },
  { id: 'gpu', text: 'GPUs as host devices' },
  { id: 'block', text: '`Block` volumes, each with a privileged `mount-block` sidecar' },
  { id: 'lxcfs', text: 'LXCFS resource view' },
  { id: 'dataPlane', text: 'datad mTLS with `CSI` or `PodCertificate`' },
  { id: 'resize', text: 'In-place CPU and memory resize' },
  { id: 'noKvm', text: 'No `/dev/kvm` needed' },
  { id: 'warmPool', text: 'Warm pools' },
]

const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }
</script>

# runc

The default OCI container runtime of <Kubernetes />, `runc` isolates <RcWorkspace /> processes with <TechLinux /> namespaces, cgroups, and seccomp while sharing the host kernel across all <KubernetesPod>Pods</KubernetesPod> on the <KubernetesNode>node</KubernetesNode>.

<RuntimeHero logo="runc" kind="Container runtime, shared host kernel" :badges="['Default', 'GA (development)']" runtime="runc" runtime-class-label="RuntimeClass" runtime-class="none, or a name without a known prefix" :items="items" :labels="markLabels" />

## When to choose it {#when-to-choose-it}

- Local development clusters such as Kind.
- Single-tenant clusters operated by one trusted team.
- Trusted GPU workloads on <KubernetesNode>nodes</KubernetesNode> without nested virtualization.

Do not use `runc` for untrusted code: a kernel vulnerability or privileged container on the same node can break container isolation. For untrusted workloads, use [gVisor](gvisor.md) or [Kata Containers](kata.md).

## Prerequisites {#prerequisites}

- A cluster meeting the [Support Matrix](../support-matrix.md). Because `runc` is the default runtime for <TechContainerd /> and CRI-O, no node runtime install is required.
- Optional: <TechLXCFS /> on <KubernetesNode>nodes</KubernetesNode> so tools inside a <RcWorkspace /> report the Workspace's resource limits ([LXCFS](../features/lxcfs.md)).

## What rc applies {#what-rc-applies}

Any <RcWorkspace /> without a <KubernetesRuntimeClass /> — or with a RuntimeClass whose lowercase prefix is not `kata`, `gvisor`, `runsc`, or `sysbox` (even if backed by a VM) — receives the `runc` preset. Declare a <RcRuntimeDefinition /> to override capabilities for custom RuntimeClass names.

| Capability | Preset value | Effect |
| --- | --- | --- |
| <TechDocker /> | `unsafePrivileged` | Privileged `dockerd` sidecar on the host; refused unless `docker.allowUnsafeDefaultRuntime: true` |
| GPU | `hostDevice` | Host GPU device nodes via device plugin or a <KubernetesDRA /> `HostDevice` driver |
| <RcDatad /> identity | `CSI`, `PodCertificate` | Both SPIFFE delivery modes supported |
| CPU and memory resize | `inPlace` | Resizes running <KubernetesPod>Pods</KubernetesPod> in place; all other presets replace the Pod |
| Home volume modes | `Filesystem`, `Block` | `Block` adds a privileged `mount-block` sidecar on the host; trusted clusters only |
| <TechLXCFS /> | supported | Mounted when `runtime.lxcfsDir` is set |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go); field descriptions: [RuntimeDefinition capabilities](../../../configuration/runtime-definitions.md#capabilities).

## Select it for a Workspace {#select-it-for-a-workspace}

Omit `spec.runtimeClassName` when no manager default overrides it:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: team-a
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  storage:
    size: 20Gi
```

Or with <Rcctl /> (omit `--runtime-class`):

```sh
rcctl -n team-a workspace create dev
```

Two manager settings override the default `runc` selection:

- **`defaults.workspace.runtimeClassName` (and matching `defaults.rules`):** Assigns a non-`runc` <KubernetesRuntimeClass /> to matching Workspaces.
- **`docker.runtimeClass`:** Routes Workspaces that enable <TechDocker /> without an explicit `spec.runtimeClassName`.

Leave both unset on a `runc`-only cluster. A <RcWorkspaceWarmPool /> follows the same rules using its own `spec.runtimeClassName`.

## Docker on runc {#docker-on-runc}

The `runc` preset gates <TechDocker /> behind an explicit opt-in; without it, enabling Docker fails with `FeatureGateRefused`:

```yaml
managerConfig:
  config:
    docker:
      # Privileged dockerd on the host kernel. Trusted, single-tenant clusters only.
      allowUnsafeDefaultRuntime: true
```

> [!WARNING]
> Never enable `docker.allowUnsafeDefaultRuntime: true` in a cluster running untrusted code. A privileged container on `runc` can compromise the <KubernetesNode>node</KubernetesNode> and every <KubernetesPod /> on it. For isolated Docker, route `docker.runtimeClass` to [Kata](kata.md).

The Kind e2e suite verifies this mode in [`workspace_docker_test.go`](../../../../../../test/e2e/workspace_docker_test.go) (`docker=UnsafePrivileged`, container execution over the Docker socket, and memory limits). Sidecar options: [Docker (DinD)](../features/docker.md).

To block Docker on `runc` regardless of the gate, create a <RcRuntimeDefinition /> setting `docker: {disabled: {}}` for `runtimeClasses: [""]` ([example](../../../configuration/runtime-definitions.md#runc-keep-docker-off-the-host-kernel)).

## Verify {#verify}

```sh
# The Pod has no RuntimeClass
kubectl -n team-a get pod "$(kubectl -n team-a get workspace dev -o jsonpath='{.status.podName}')" \
  -o jsonpath='{.spec.runtimeClassName}'

# rc resolved the runc preset, and which Features are on
rcctl -n team-a workspace get dev

# The host kernel version, shared with the node
rcctl -n team-a exec dev -- uname -r
```

In `rcctl workspace get`, confirm `Runtime resolved` is `True` and inspect `Runtime features` (e.g., `docker=UnsafePrivileged`). When <TechLXCFS /> is enabled, `nproc` and `free` inside the <RcWorkspace /> reflect Workspace limits rather than <KubernetesNode>node</KubernetesNode> totals.

## Limitations {#limitations}

- Not an isolation boundary for untrusted code ([Isolation](../../operate/security/isolation.md#runc)).
- Enabling <TechDocker /> or `Block` volumes adds a privileged sidecar on the host.
- No reference performance baseline ([Performance](../../operate/performance.md) covers <TechGvisor /> and <TechKata>Kata</TechKata> only).

## See also {#see-also}

- [Choose a Runtime](README.md)
- [LXCFS](../features/lxcfs.md)
- [Docker (DinD)](../features/docker.md)
- [Isolation](../../operate/security/isolation.md)
