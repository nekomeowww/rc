<script setup>
import RuntimeHero from '../../../../../.vitepress/components/runtimes/RuntimeHero.vue'

// Each line names a row of the matrix on "Choose a Runtime"; its mark comes from
// `.vitepress/components/runtimes/capabilities.ts`, so this page and the matrix agree.
const items = [
  { id: 'untrusted', text: 'Not rated by rc for untrusted code' },
  { id: 'docker', text: 'Docker without `privileged: true`' },
  { id: 'gpu', text: 'GPUs as host devices' },
  { id: 'block', text: 'No `Block` volumes' },
  { id: 'lxcfs', text: 'No LXCFS' },
  { id: 'dataPlane', text: 'datad mTLS with `CSI` or `PodCertificate`' },
  { id: 'resize', text: 'No in-place resize: a change replaces the Pod', mark: 'partial' },
  { id: 'noKvm', text: 'No `/dev/kvm` needed' },
  { id: 'warmPool', text: 'Warm pools' },
]

const markLabels = { yes: 'Supported:', no: 'Not supported:', partial: 'With a condition:', unknown: 'Not stated by rc:' }
</script>

# Sysbox

Sysbox (`sysbox-runc`) is an OCI runtime from Nestybox that runs each <KubernetesPod /> in a <TechLinux /> user namespace (`hostUsers: false`), allowing <TechDocker /> (`dockerd`) to run inside a <RcWorkspace /> without `privileged: true` while still sharing the host kernel.

<RuntimeHero logo="sysbox" kind="Container runtime, user namespace" :badges="['GA']" runtime="sysbox" runtime-class-label="RuntimeClass" runtime-class="`sysbox*`, for example `sysbox-runc`" :items="items" :labels="markLabels" />

## When to choose it {#when-to-choose-it}

- Any <RcWorkspace>Workspaces</RcWorkspace> needing <TechDocker /> on <KubernetesNode>nodes</KubernetesNode> without `/dev/kvm`, where [Kata](kata.md) cannot run.
- Docker Workspaces where privileged host containers (as required on [runc](runc.md)) are disallowed.
- Docker with GPUs: pairing <KubernetesDRA /> `HostDevice` GPUs with `docker.lazy: true` causes `rc` to write a CDI spec into the Docker sidecar so `docker run --device nvidia.com/gpu=all` works out of the box ([GPUs](../features/gpu.md)).

`rc` does not rate Sysbox for untrusted code. For untrusted agents, choose [Kata](kata.md) or [gVisor](gvisor.md), and consult the Sysbox documentation for its threat model.

## Prerequisites {#prerequisites}

- A cluster meeting the [Support Matrix](../support-matrix.md) with <Kubernetes /> user namespace support (`hostUsers: false` on <KubernetesPod>Pods</KubernetesPod>).
- Sysbox installed on target <KubernetesNode>nodes</KubernetesNode>. Neither `rc` nor its <TechHelm>Helm chart</TechHelm> installs Sysbox; follow the Sysbox [Kubernetes guide](https://github.com/nestybox/sysbox/blob/v0.6.7/docs/user-guide/k8s.md) cited by the preset.
- A <KubernetesRuntimeClass /> prefixed with `sysbox` so `rc` selects the Sysbox preset:

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: sysbox-runc
handler: sysbox-runc
```

## What rc applies {#what-rc-applies}

| Setting | Preset value | Effect |
| --- | --- | --- |
| <KubernetesPod /> `hostUsers` | `false` | Every Sysbox <RcWorkspacePod /> runs in a user namespace |
| <TechDocker /> | `unprivileged` | `dockerd` sidecar runs as container root without `privileged: true`; Docker storage cannot use `Block` |
| GPU | `hostDevice` | Host GPU device nodes; with <KubernetesDRA />, set `driverType: HostDevice` |
| <RcDatad /> identity | `CSI`, `PodCertificate` | Both SPIFFE delivery modes supported |
| CPU and memory resize | `rebuild` | Resource changes replace the Pod |
| Home volume modes | `Filesystem` | Explicit `Block` mode (from the <RcWorkspace /> spec, rollout rule, or existing <KubernetesPVC />) fails |
| <TechLXCFS /> | not supported | `rc` skips mounting LXCFS even when `runtime.lxcfsDir` is set |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go); field descriptions: [RuntimeDefinition capabilities](../../../configuration/runtime-definitions.md#capabilities).

## Deploy Sysbox with Docker and DRA GPUs {#deploy-sysbox-with-docker-and-dra-gpus}

The `charts/rc/examples/values-sysbox-dra-gpu.yaml` preset enables Sysbox, <TechDocker />, and <KubernetesDRA /> GPUs by default:

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
    docker:
      runtimeClass: sysbox-runc
      dindImage: docker:28-dind
      storageVolumeMode: filesystem
      defaultStorage: 20Gi
      # lazy: true is required for automatic CDI spec generation in the Docker sidecar.
      lazy: true
    gpu:
      mode: DRA
      dra:
        deviceClassName: gpu.example.com
        driverType: HostDevice
    defaults:
      workspace:
        runtimeClassName: sysbox-runc
        docker:
          enabled: true
        storage:
          storageClassName: standard
          volumeMode: Filesystem
```

Omit the `gpu` block on clusters without GPUs. The preset also includes a <RcRuntimeDefinition /> that routes GPU Workspaces to GPU <KubernetesNode>nodes</KubernetesNode> ([GPU workloads on Sysbox](../../../configuration/runtime-definitions.md#gpu-workloads-on-sysbox)).

## Select it for a Workspace {#select-it-for-a-workspace}

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: dev
  namespace: team-a
spec:
  image: ghcr.io/nekomeowww/rc/runner:latest
  runtimeClassName: sysbox-runc
  docker:
    enabled: true
  storage:
    size: 20Gi
```

Or with <Rcctl />:

```sh
rcctl -n team-a workspace create dev --runtime-class sysbox-runc --docker
```

Setting `docker.runtimeClass: sysbox-runc` routes every <RcWorkspace /> with <TechDocker /> enabled and no explicit <KubernetesRuntimeClass /> to Sysbox. A <RcWorkspaceWarmPool /> uses `spec.runtimeClassName` the same way.

## Verify {#verify}

```sh
POD="$(kubectl -n team-a get workspace dev -o jsonpath='{.status.podName}')"

# The Pod runs on Sysbox in a user namespace
kubectl -n team-a get pod "$POD" -o jsonpath='{.spec.runtimeClassName} {.spec.hostUsers}{"\n"}'

# The docker sidecar is not privileged (prints nothing or false)
kubectl -n team-a get pod "$POD" \
  -o jsonpath='{.spec.initContainers[?(@.name=="docker")].securityContext.privileged}'

# Runtime features lists docker=Unprivileged
rcctl -n team-a workspace get dev

# Docker works inside the Workspace
rcctl -n team-a exec dev -- docker info --format '{{.ServerVersion}}'
```

## Evidence and limitations {#evidence-and-limitations}

Sysbox is GA and tested by the maintainers. Automated repository coverage includes:

- **Unit tests ([`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go)):** Verify the Sysbox preset (`unprivileged` <TechDocker />, `hostUsers: false`, and `hostDevice` GPUs).
- **kwok e2e test ([`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go)):** Renders Sysbox <RcWorkspace>Workspaces</RcWorkspace> on simulated <KubernetesNode>nodes</KubernetesNode>, verifying `runtimeClassName`, `hostUsers: false`, an unprivileged `docker` sidecar, CEL `when` matching on a <RcRuntimeDefinition />, and <KubernetesDRA /> claims attached to both the runtime container and the Docker sidecar.

Limitations:

- **Shared host kernel:** `rc` does not rate Sysbox for untrusted code.
- **No `Block` volumes:** `ext4-block` archives and `Block` Docker storage are unavailable.
- **Matrix & baselines:** Not yet listed in the [Support Matrix](../support-matrix.md) or [Performance](../../operate/performance.md) baselines.

## See also {#see-also}

- [Choose a Runtime](README.md)
- [Docker (DinD)](../features/docker.md)
- [GPUs](../features/gpu.md)
- [RuntimeDefinitions](../../../configuration/runtime-definitions.md)
