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

The gVisor OCI runtime (`runsc`) runs a per-<KubernetesPod /> user-space kernel (the Sentry) that intercepts most system calls before they reach the host kernel, isolating untrusted <RcWorkspace>Workspaces</RcWorkspace> without requiring `/dev/kvm`.

<RuntimeHero logo="gvisor" kind="User-space kernel" :badges="['GA (multi-tenant)']" runtime="gvisor" runtime-class-label="RuntimeClass" runtime-class="`gvisor*` or `runsc*`" :items="items" :labels="markLabels" />

## When to choose it {#when-to-choose-it}

- Untrusted agents that do not require <TechDocker />.
- Cluster <KubernetesNode>nodes</KubernetesNode> without `/dev/kvm` (such as standard cloud VMs without nested virtualization) where [Kata](kata.md) cannot run.
- Light sandboxes running alongside <TechKata>Kata</TechKata> Docker <RcWorkspace>Workspaces</RcWorkspace> in one cluster ([Run several runtimes](README.md#run-several-runtimes-in-one-cluster)).

Use [Kata](kata.md) instead when Workspaces need Docker, `buildx`, or full <TechLinux /> kernel compatibility.

## Prerequisites {#prerequisites}

- A cluster meeting the [Support Matrix](../support-matrix.md).
- `runsc` and its <TechContainerd /> shim installed on target <KubernetesNode>nodes</KubernetesNode>. Neither `rc` nor its <TechHelm>Helm chart</TechHelm> installs gVisor; follow the gVisor [containerd quick start](https://github.com/google/gvisor/blob/release-20250407.0/g3doc/user_guide/containerd/quick_start.md).
- A <KubernetesRuntimeClass /> prefixed with `gvisor` or `runsc` so `rc` selects the gVisor preset:

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
```

Verify before deploying:

```sh
kubectl get runtimeclass gvisor
```

## What rc applies {#what-rc-applies}

| Capability | Preset value | Effect |
| --- | --- | --- |
| <TechDocker /> | `disabled` | Enabling Docker on a <RcWorkspace /> fails with `IncompatibleRuntimeCapabilities` |
| GPU | `nvproxy` | Forwards CUDA calls via gVisor `nvproxy`; with <KubernetesDRA />, set `driverType: HostDevice` |
| <RcDatad /> identity | `CSI`, `PodCertificate` | Both SPIFFE delivery modes supported |
| CPU and memory resize | `rebuild` | Resource changes replace the <KubernetesPod /> |
| Home volume modes | `Filesystem` | Explicit `Block` mode (spec, rollout rule, or existing <KubernetesPVC />) fails; inherited defaults fall back to `Filesystem` |
| <TechLXCFS /> | not supported | gVisor exposes a sandbox-scoped `/proc` and `/sys`; leave `runtime.lxcfsDir` unset for these <KubernetesNode>nodes</KubernetesNode> |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go); field descriptions: [RuntimeDefinition capabilities](../../../configuration/runtime-definitions.md#capabilities).

## Storage and archives {#storage-and-archives}

Use `Filesystem` <KubernetesPVC>PVCs</KubernetesPVC>. When archiving idle homes to <TechS3 /> with `kopia`, route restores to a standalone `runc` <KubernetesJob /> rather than restoring inside the gVisor <KubernetesPod />: in-Pod restores traverse the Sentry and were more than 2x slower in the [reference baselines](../../operate/performance.md#reference-baselines).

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

Excerpt from `charts/rc/examples/values-eks-production.yaml`. Full archival configuration: [Storage archives](../../operate/storage-archive.md).

## Select it for a Workspace {#select-it-for-a-workspace}

Set `spec.runtimeClassName` on the <RcWorkspace />:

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

Or with <Rcctl />:

```sh
rcctl -n agents workspace create agent-1 --runtime-class gvisor
```

To make gVisor the cluster default (or scope it to specific <KubernetesNamespace>namespaces</KubernetesNamespace> with `defaults.rules`):

```yaml
managerConfig:
  config:
    defaults:
      workspace:
        runtimeClassName: gvisor
```

A <RcWorkspaceWarmPool /> uses `spec.runtimeClassName` the same way. Do not set `docker.runtimeClass` to `gvisor`: the preset refuses <TechDocker />.

## Place it on gVisor nodes {#place-it-on-gvisor-nodes}

When only a subset of <KubernetesNode>nodes</KubernetesNode> run `runsc`, add a <RcRuntimeDefinition /> to schedule gVisor <RcWorkspace>Workspaces</RcWorkspace> onto them. Because the built-in preset already disables <TechDocker /> and selects `nvproxy`, the definition only needs `spec.pod` placement. See the [gVisor example](../../../configuration/runtime-definitions.md#gvisor-route-to-gvisor-nodes) and [Place each runtime on its nodes](README.md#place-each-runtime-on-its-nodes).

## Verify {#verify}

```sh
rcctl -n agents workspace create smoke-gvisor --runtime-class gvisor

# gVisor reports its own kernel, and rc-kube comes from the ImageVolume
rcctl -n agents exec smoke-gvisor -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

# Runtime resolved is True; no docker Feature is listed
rcctl -n agents workspace get smoke-gvisor

rcctl -n agents workspace delete smoke-gvisor
```

## Limitations {#limitations}

- **No <TechDocker />:** The kwok e2e test [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) verifies that a gVisor <RcWorkspace /> requesting Docker fails with `IncompatibleRuntimeCapabilities` without creating a <KubernetesPod />.
- **No `Block` volumes:** `ext4-block` archival is unavailable.
- **Syscall overhead:** Syscall-heavy workloads (most visibly restoring large trees of small files) are slower than on `runc`.
- **Verification scope:** Marked GA (multi-tenant) in the [Support Matrix](../support-matrix.md) with reference baselines in [Performance](../../operate/performance.md); the repository has no automated CI tests on live gVisor <KubernetesNode>nodes</KubernetesNode> or `nvproxy` GPUs.

## See also {#see-also}

- [Choose a Runtime](README.md)
- [Isolation](../../operate/security/isolation.md#gvisor)
- [GPUs](../features/gpu.md#match-the-runtime)
- [Storage archives](../../operate/storage-archive.md)
