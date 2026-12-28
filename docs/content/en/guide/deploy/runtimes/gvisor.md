<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: 'Untrusted code: a user-space kernel per Pod' },
  { id: 'docker', text: 'No Docker inside the Workspace' },
  { id: 'gpu', text: 'GPUs through `nvproxy`' },
  { id: 'block', text: 'No `Block` volumes' },
  { id: 'lxcfs', text: 'No LXCFS: gVisor shows its own `/proc`' },
  { id: 'dataPlane', text: 'datad mTLS with `CSI` or `PodCertificate`' },
  { id: 'resize', text: 'No in-place resize: a change replaces the Pod', mark: 'partial' },
  { id: 'noKvm', text: 'No `/dev/kvm` needed' },
  { id: 'warmPool', text: 'Warm pools' },
]

const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }
</script>

# gVisor

This page helps you run <RcWorkspace>Workspaces</RcWorkspace> on gVisor, a runtime that puts a user-space kernel in front of the host kernel.

<RuntimeHero logo="gvisor" kind="User-space kernel" :badges="['GA (multi-tenant)']" runtime="gvisor" runtime-class-label="RuntimeClass" runtime-class="`gvisor*` or `runsc*`" :items="items" :labels="markLabels" />

gVisor runs a user-space kernel, the Sentry, for each <KubernetesPod />. The Sentry handles most system calls itself, so a Workspace process reaches the host kernel only through gVisor. Its OCI runtime is called `runsc`.

## When to choose it

- Untrusted agents that do not need <TechDocker />.
- Nodes without `/dev/kvm`, such as regular cloud VMs without nested virtualization, where [Kata](kata.md) cannot run.
- Light sandboxes next to <TechKata>Kata</TechKata> Docker <RcWorkspace>Workspaces</RcWorkspace> in one cluster. See [Run several runtimes](README.md#run-several-runtimes-in-one-cluster).

Choose [Kata](kata.md) instead when Workspaces need Docker, `buildx`, or full <TechLinux /> kernel compatibility.

## Prerequisites

- A cluster that meets the [Support Matrix](../support-matrix.md).
- gVisor (`runsc`) installed on the <KubernetesNode>nodes</KubernetesNode> that run gVisor <RcWorkspace>Workspaces</RcWorkspace>, with the `containerd` shim configured. rc and its <TechHelm>Helm chart</TechHelm> do not install gVisor. Follow the gVisor [containerd quick start](https://github.com/google/gvisor/blob/release-20250407.0/g3doc/user_guide/containerd/quick_start.md).
- A <KubernetesRuntimeClass /> whose name starts with `gvisor` or `runsc`, so rc picks the gVisor preset:

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
```

Check it before you deploy:

```sh
kubectl get runtimeclass gvisor
```

## What rc applies

| Capability | Preset value | What it means |
| --- | --- | --- |
| <TechDocker /> | `disabled` | A <RcWorkspace /> that enables Docker fails with reason `IncompatibleRuntimeCapabilities`. |
| GPU | `nvproxy` | gVisor's `nvproxy` passes CUDA calls through. With <KubernetesDRA />, use `driverType: HostDevice`. |
| datad identity | `CSI`, `PodCertificate` | Either SPIFFE delivery mode works. |
| CPU and memory resize | `rebuild` | A resource change replaces the <KubernetesPod />. |
| Home volume modes | `Filesystem` | A `Block` mode from the Workspace spec, a rollout rule, or an existing <KubernetesPVC /> fails. An inherited default falls back to `Filesystem`. |
| <TechLXCFS /> | not supported | gVisor already shows a sandbox-scoped `/proc` and `/sys`. Do not set `runtime.lxcfsDir` for these <KubernetesNode>nodes</KubernetesNode>. |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go). Every field is explained in the [RuntimeDefinition reference](../../../configuration/runtime-definitions.md#capabilities).

## Storage and archives

Use `Filesystem` <KubernetesPVC>PVCs</KubernetesPVC>. If you archive idle homes to <TechS3 /> with `kopia`, restore them in a separate `runc` <KubernetesJob /> instead of inside the gVisor <KubernetesPod />. A Kopia restore inside the Pod runs through the Sentry and was more than 2x slower in the [reference baselines](../../operate/performance.md#reference-baselines):

```yaml
managerConfig:
  config:
    storageArchive:
      restoreParallel: 16
    rollouts:
      archiveRestoreMode:
        default: pod
        rules:
          # Run restore-home in a standalone runc Job for gVisor Pods,
          # before the Workspace Pod starts.
          - name: gvisor-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
```

This fragment comes from `charts/rc/examples/values-eks-production.yaml`. See [Storage archives](../../operate/storage-archive.md) for the rest of the archive settings.

## Select it for a Workspace

Set the <KubernetesRuntimeClass /> on the <RcWorkspace />:

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: agent-1
  namespace: agents
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  runtimeClassName: gvisor
  storage:
    size: 20Gi
```

Or with `rcctl`:

```sh
rcctl -n agents workspace create agent-1 --runtime-class gvisor
```

To make gVisor the default for every Workspace, set it in the manager config. Use `defaults.rules` to apply it only to some <KubernetesNamespace>namespaces</KubernetesNamespace>:

```yaml
managerConfig:
  config:
    defaults:
      workspace:
        runtimeClassName: gvisor
```

A <RcWorkspaceWarmPool /> takes `spec.runtimeClassName` the same way. Do not point `docker.runtimeClass` at gVisor: the preset refuses <TechDocker />.

## Place it on gVisor nodes

If only some <KubernetesNode>nodes</KubernetesNode> have `runsc`, add a <RcRuntimeDefinition /> that sends gVisor <RcWorkspace>Workspaces</RcWorkspace> to them. The preset already disables <TechDocker /> and uses `nvproxy`, so the definition needs only placement. See the [gVisor example](../../../configuration/runtime-definitions.md#gvisor-route-to-gvisor-nodes) and [Place each runtime on its nodes](README.md#place-each-runtime-on-its-nodes).

## Verify

```sh
rcctl -n agents workspace create smoke-gvisor --runtime-class gvisor

# gVisor reports its own kernel, and rc-kube comes from the ImageVolume
rcctl -n agents exec smoke-gvisor -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

# Runtime resolved is True; no docker Feature is listed
rcctl -n agents workspace get smoke-gvisor

rcctl -n agents workspace delete smoke-gvisor
```

## Limitations

- No <TechDocker />. The kwok e2e test [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) checks that a gVisor <RcWorkspace /> with Docker fails with `IncompatibleRuntimeCapabilities` and gets no <KubernetesPod />.
- No `Block` volumes, so no `ext4-block` archives.
- System calls are slower than on `runc`. Restores of many small files are the clearest case (see above).
- Evidence: the [Support Matrix](../support-matrix.md) marks gVisor GA (multi-tenant), and [Performance](../../operate/performance.md) has reference baselines for it. The repository has no automated test on a real gVisor <KubernetesNode>node</KubernetesNode>, and no test of `nvproxy` GPUs.

## See also

- [Choose a Runtime](README.md)
- [Isolation](../../operate/security/isolation.md#gvisor)
- [GPUs](../features/gpu.md#match-the-runtime)
- [Storage archives](../../operate/storage-archive.md)
