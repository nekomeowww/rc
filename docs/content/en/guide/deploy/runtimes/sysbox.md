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

This page helps you run <RcWorkspace>Workspaces</RcWorkspace> on Sysbox, a container runtime that runs <TechDocker /> inside a container without `privileged: true`.

<RuntimeHero logo="sysbox" kind="Container runtime, user namespace" :badges="['GA']" runtime="sysbox" runtime-class-label="RuntimeClass" runtime-class="`sysbox*`, for example `sysbox-runc`" :items="items" :labels="markLabels" />

Sysbox is an OCI runtime from Nestybox (`sysbox-runc`). It runs each <KubernetesPod /> in a <TechLinux /> user namespace, so root in the container is not root on the <KubernetesNode>node</KubernetesNode>. That lets `dockerd` run in a Workspace without a privileged container. Processes still share the host kernel.

## When to choose it

- Workspaces that need <TechDocker />, on <KubernetesNode>nodes</KubernetesNode> without `/dev/kvm`, where [Kata](kata.md) cannot run.
- Docker <RcWorkspace>Workspaces</RcWorkspace> that must not use a privileged container on the host, which [runc](runc.md) needs.
- Docker with GPUs: with <KubernetesDRA /> `HostDevice` GPUs and `docker.lazy: true`, rc writes a CDI spec into the Docker sidecar, so `docker run --device nvidia.com/gpu=all` works. See [GPUs](../features/gpu.md).

rc does not rate Sysbox for untrusted code. For agents you do not trust, see [Kata](kata.md) or [gVisor](gvisor.md), and read the Sysbox documentation for its own threat model.

## Prerequisites

- A cluster that meets the [Support Matrix](../support-matrix.md), and that runs <KubernetesPod>Pods</KubernetesPod> with `hostUsers: false` (<Kubernetes /> user namespaces).
- Sysbox installed on the <KubernetesNode>nodes</KubernetesNode> that run Sysbox <RcWorkspace>Workspaces</RcWorkspace>. rc and its <TechHelm>Helm chart</TechHelm> do not install it. See the Sysbox [Kubernetes guide](https://github.com/nestybox/sysbox/blob/v0.6.7/docs/user-guide/k8s.md), which is the reference the preset cites.
- A <KubernetesRuntimeClass /> whose name starts with `sysbox`, so rc picks the Sysbox preset:

```yaml
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: sysbox-runc
handler: sysbox-runc
```

## What rc applies

| Setting | Preset value | What it means |
| --- | --- | --- |
| <KubernetesPod /> `hostUsers` | `false` | Every Sysbox <RcWorkspacePod /> runs in a user namespace. |
| <TechDocker /> | `unprivileged` | The `dockerd` sidecar runs as root, without `privileged: true`. Docker storage cannot use `Block`. |
| GPU | `hostDevice` | Host GPU device nodes. With <KubernetesDRA />, use `driverType: HostDevice`. |
| datad identity | `CSI`, `PodCertificate` | Either SPIFFE delivery mode works. |
| CPU and memory resize | `rebuild` | A resource change replaces the Pod. |
| Home volume modes | `Filesystem` | A `Block` mode from the <RcWorkspace /> spec, a rollout rule, or an existing <KubernetesPVC /> fails. |
| <TechLXCFS /> | not supported | rc does not mount LXCFS, even when `runtime.lxcfsDir` is set. |

Source: [`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go). Every field is explained in the [RuntimeDefinition reference](../../../configuration/runtime-definitions.md#capabilities).

## Deploy Sysbox with Docker and DRA GPUs

`charts/rc/examples/values-sysbox-dra-gpu.yaml` is a complete preset. It sends <TechDocker /> <RcWorkspace>Workspaces</RcWorkspace> to Sysbox, turns Docker on by default, and requests GPUs through <KubernetesDRA />:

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

Leave out the `gpu` block if you do not use GPUs. The preset also adds a <RcRuntimeDefinition /> that sends only GPU Workspaces to GPU <KubernetesNode>nodes</KubernetesNode>. See [GPU workloads on Sysbox](../../../configuration/runtime-definitions.md#gpu-workloads-on-sysbox).

## Select it for a Workspace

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

Or with `rcctl`:

```sh
rcctl -n team-a workspace create dev --runtime-class sysbox-runc --docker
```

`docker.runtimeClass: sysbox-runc` sends every <RcWorkspace /> that enables <TechDocker /> and sets no <KubernetesRuntimeClass /> to Sysbox. A <RcWorkspaceWarmPool /> takes `spec.runtimeClassName` the same way.

## Verify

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

## Evidence and limitations

Sysbox is GA and tested by the maintainers. In the repository:

- Unit tests in [`defaults_test.go`](../../../../../../pkg/k8s/runtimedef/defaults_test.go) check the preset: unprivileged <TechDocker />, `hostUsers: false`, and host-device GPUs.
- The kwok e2e test [`runtime_profiles_dra_test.go`](../../../../../../test/e2e/kwok/runtime_profiles_dra_test.go) creates Sysbox <RcWorkspace>Workspaces</RcWorkspace> on simulated <KubernetesNode>nodes</KubernetesNode>. It checks the rendered <KubernetesPod /> (`runtimeClassName`, `hostUsers: false`, a `docker` sidecar that is not privileged), a <RcRuntimeDefinition /> matched by CEL `when`, and <KubernetesDRA /> claims on both the runtime container and the Docker sidecar.

Limitations:

- Processes share the host kernel. rc does not rate Sysbox for untrusted code.
- No `Block` volumes, so no `ext4-block` archives and no `Block` Docker storage.
- No column in the [Support Matrix](../support-matrix.md) yet, and no reference baseline on [Performance](../../operate/performance.md).

## See also

- [Choose a Runtime](README.md)
- [Docker (DinD)](../features/docker.md)
- [GPUs](../features/gpu.md)
- [RuntimeDefinitions](../../../configuration/runtime-definitions.md)
