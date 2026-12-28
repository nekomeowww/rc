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

This page helps you run <RcWorkspace>Workspaces</RcWorkspace> on `runc`, the default container runtime of <Kubernetes />.

<RuntimeHero logo="runc" kind="Container runtime, shared host kernel" :badges="['Default', 'GA (development)']" runtime="runc" runtime-class-label="RuntimeClass" runtime-class="none, or a name without a known prefix" :items="items" :labels="markLabels" />

`runc` is the reference runtime of the Open Container Initiative. Workspace processes are separated from the <KubernetesNode>node</KubernetesNode> by <TechLinux /> namespaces, cgroups, and seccomp, but they share the host kernel with every other <KubernetesPod /> on the node.

## When to choose it

- Local development, for example a Kind cluster.
- One trusted team on a single-tenant cluster.
- GPU <KubernetesNode>nodes</KubernetesNode> that cannot run nested virtualization, when the code is trusted.

Do not use `runc` for code you do not trust. A kernel bug or a privileged container on the same node can break the separation. For untrusted code, see [gVisor](gvisor.md) or [Kata Containers](kata.md).

## Prerequisites

- A cluster that meets the [Support Matrix](../support-matrix.md). `runc` is the default runtime of `containerd` and CRI-O, so there is nothing else to install.
- Optional: <TechLXCFS /> on the <KubernetesNode>nodes</KubernetesNode>, so tools inside a <RcWorkspace /> show its own limits. See [LXCFS](../features/lxcfs.md).

## What rc applies

A <RcWorkspace /> with no <KubernetesRuntimeClass /> gets the `runc` preset. So does a RuntimeClass whose name starts with none of `kata`, `gvisor`, `runsc`, or `sysbox`, even if it runs a VM. Write a [RuntimeDefinition](../../../configuration/runtime-definitions.md) for such a runtime.

| Capability | Preset value | What it means |
| --- | --- | --- |
| <TechDocker /> | `unsafePrivileged` | A privileged `dockerd` sidecar on the host. Refused unless `docker.allowUnsafeDefaultRuntime: true`. |
| GPU | `hostDevice` | Host GPU device nodes, from the device plugin or a <KubernetesDRA /> `HostDevice` driver. |
| datad identity | `CSI`, `PodCertificate` | Either SPIFFE delivery mode works. |
| CPU and memory resize | `inPlace` | rc resizes a running <KubernetesPod /> in place. Every other preset replaces the Pod. |
| Home volume modes | `Filesystem`, `Block` | `Block` adds a privileged `mount-block` sidecar on the host. Use it on trusted clusters only. |
| <TechLXCFS /> | supported | rc mounts LXCFS when `runtime.lxcfsDir` is set. |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go). Every field is explained in the [RuntimeDefinition reference](../../../configuration/runtime-definitions.md#capabilities).

## Select it for a Workspace

Leave the <KubernetesRuntimeClass /> empty. With no manager default, a <RcWorkspace /> without `spec.runtimeClassName` runs on `runc`:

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

With `rcctl`, do not pass `--runtime-class`:

```sh
rcctl -n team-a workspace create dev
```

Two manager settings can move a Workspace off `runc`. `defaults.workspace.runtimeClassName` (and matching `defaults.rules`) gives every Workspace another RuntimeClass. `docker.runtimeClass` gives one to every Workspace that enables <TechDocker /> and sets no `spec.runtimeClassName`. Leave both empty for a `runc`-only cluster. A <RcWorkspaceWarmPool /> uses the same rules, with its own `spec.runtimeClassName`.

## Docker on runc

The `runc` preset allows <TechDocker /> only behind a gate. Without it, a <RcWorkspace /> that enables Docker fails with reason `FeatureGateRefused`:

```yaml
managerConfig:
  config:
    docker:
      # Privileged dockerd on the host kernel. Trusted, single-tenant clusters only.
      allowUnsafeDefaultRuntime: true
```

> [!WARNING]
> Do not set `docker.allowUnsafeDefaultRuntime: true` in a cluster where Workspaces run code you do not trust. A privileged container on `runc` can take over the <KubernetesNode>node</KubernetesNode> and every <KubernetesPod /> on it. To run Docker safely, set `docker.runtimeClass` to a [Kata](kata.md) <KubernetesRuntimeClass />.

The Kind e2e suite tests this mode: [`workspace_docker_test.go`](../../../../../../test/e2e/workspace_docker_test.go) checks the `docker=UnsafePrivileged` Feature, runs a container through the Docker socket, and applies a memory limit. For the sidecar and its settings, see [Docker (DinD)](../features/docker.md).

To refuse Docker on `runc` even if someone turns the gate on, write a <RcRuntimeDefinition /> that sets `docker: {disabled: {}}` for `runtimeClasses: [""]`. See the [example](../../../configuration/runtime-definitions.md#runc-keep-docker-off-the-host-kernel).

## Verify

```sh
# The Pod has no RuntimeClass
kubectl -n team-a get pod "$(kubectl -n team-a get workspace dev -o jsonpath='{.status.podName}')" \
  -o jsonpath='{.spec.runtimeClassName}'

# rc resolved the runc preset, and which Features are on
rcctl -n team-a workspace get dev

# The host kernel version, shared with the node
rcctl -n team-a exec dev -- uname -r
```

In `rcctl workspace get`, `Runtime resolved` is `True`, and `Runtime features` lists each Feature with its mode, for example `docker=UnsafePrivileged`. With <TechLXCFS /> on, `nproc` and `free` inside the <RcWorkspace /> show the Workspace limits, not the <KubernetesNode>node</KubernetesNode>'s.

## Limitations

- Not a security boundary for untrusted code. See [Isolation](../../operate/security/isolation.md#runc).
- Docker and `Block` volumes each add a privileged sidecar on the host.
- No reference performance baseline. The baselines on [Performance](../../operate/performance.md) cover <TechGvisor /> and <TechKata>Kata</TechKata> only.

## See also

- [Choose a Runtime](README.md)
- [LXCFS](../features/lxcfs.md)
- [Docker (DinD)](../features/docker.md)
- [Isolation](../../operate/security/isolation.md)
