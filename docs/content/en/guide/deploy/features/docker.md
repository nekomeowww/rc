<script setup>
import PlatformGrid from '../../../../../.vitepress/components/platforms/PlatformGrid.vue'

// Docker modes of the built-in runtime presets, from `pkg/k8s/runtimedef/defaults.go`.
const runtimes = [
  {
    icon: 'i-mingcute-chip-line',
    title: 'Kata CLH',
    badges: ['Recommended'],
    tags: ['Privileged'],
    summary: '`dockerd` runs privileged inside the guest kernel of a microVM. The VM boundary still holds.',
    facts: [
      { label: 'Storage', value: 'Raw `Block` Docker volume (`virtio-blk`), or guest tmpfs' },
      { label: 'Evidence', value: 'Documented smoke test in Runtimes; not in the Kind e2e suite' },
    ],
  },
  {
    icon: 'i-mingcute-box-2-line',
    title: 'Sysbox',
    tags: ['Unprivileged'],
    summary: 'The runtime\'s user namespace lets `dockerd` run as root without `privileged: true`.',
    facts: [
      { label: 'Storage', value: '`Filesystem` only; Block Docker storage is refused' },
      { label: 'Evidence', value: 'Unit tests of the preset and Pod rendering; preset `values-sysbox-dra-gpu.yaml`' },
    ],
  },
  {
    icon: 'i-mingcute-box-3-line',
    title: 'runc',
    badges: ['Unsafe'],
    tags: ['UnsafePrivileged'],
    summary: 'A privileged sidecar on the host kernel. Refused unless `docker.allowUnsafeDefaultRuntime: true`. Only for trusted, single-tenant clusters.',
    facts: [
      { label: 'Storage', value: '`Filesystem` or `Block` Docker volume, or tmpfs' },
      { label: 'Evidence', value: 'Kind e2e suite runs a container through the Docker socket' },
    ],
  },
  {
    icon: 'i-mingcute-safe-shield-line',
    title: 'gVisor',
    badges: ['Not available'],
    tags: ['Disabled'],
    summary: 'The preset disables Docker. A Workspace that enables Docker on gVisor fails with `IncompatibleRuntimeCapabilities`.',
  },
]
</script>

# Docker (DinD)

On <TechLinux />, <RcWorkspace>Workspaces</RcWorkspace> with <TechDocker /> enabled run an isolated `dockerd` sidecar so processes can execute `docker build`, `docker run`, `docker compose`, and `buildx`. Operators configure the runtime and storage policy once in the <RcManager>manager</RcManager> configuration; individual Workspaces opt in (or inherit a cluster default). Docker is supported on Linux Workspaces only.

## Prerequisites {#prerequisites}

Run these cluster-level checks once from your workstation.

<Prerequisites check="kubectl get runtimeclass
kubectl get storageclass
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'
rcctl doctor">
<Prerequisite title="A RuntimeClass that can run dockerd" command="kubectl get runtimeclass">

Requires a <TechKata>Kata</TechKata> CLH (`kata*`) or <TechSysbox /> (`sysbox*`) <KubernetesRuntimeClass /> (e.g., `kata-clh-runtime-rs`). <TechRunc /> requires `docker.allowUnsafeDefaultRuntime: true`; <TechGvisor /> is unsupported. See [Runtime compatibility](#runtime-compatibility).

</Prerequisite>
<Prerequisite title="A StorageClass for the Docker volume (optional)" command="kubectl get storageclass">

Required only when `docker.storageClass` is set. For Kata, choose a <KubernetesStorageClass /> that provides `Block` volumes; otherwise `/var/lib/docker` uses a memory-backed `emptyDir`.

</Prerequisite>
<Prerequisite title="The manager's Docker settings" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'">

Inspect the `docker` section of `rc-manager-config`; see [Turn on Docker for the cluster](#turn-on-docker-for-the-cluster).

</Prerequisite>
<Prerequisite title="No removed Docker placement fields" command="rcctl doctor">

Verify `rc-manager-config` no longer sets the removed `docker.nodeSelector` or `docker.tolerations` fields. See [Doctor](../../operate/doctor.md).

</Prerequisite>
<Prerequisite title="Linux Workspaces">

The API rejects `spec.docker` on any <RcWorkspace /> whose `spec.os` is not `linux`.

</Prerequisite>
</Prerequisites>

## How it works {#how-it-works}

Setting `Workspace.spec.docker.enabled: true` injects a `docker` native sidecar into the <RcWorkspacePod /> ([`internal/k8s/podspec/docker.go`](../../../../../../internal/k8s/podspec/docker.go)):

- **Sidecar & Module:** Runs `docker.dindImage` as root under `rc-kube run`. The `docker` <RcModule /> ([`internal/rckube/dockerd`](../../../../../../internal/rckube/dockerd/)) validates the Docker mode, sets up cgroup nesting with bounded retries, runs `dockerd`, and restarts it on exit.
- **Socket & CLI:** `dockerd` listens on `/run/rc/docker/docker.sock` inside a small tmpfs shared with the runtime container. Every process inherits `DOCKER_HOST=unix:///run/rc/docker/docker.sock`, so the `docker` CLI works without extra configuration.
- **Isolated data volume:** `/var/lib/docker` is always mounted on its own volume, never inside the home volume (see [Storage](#storage)).
- **Resource budget:** Without Pod-level resources, the sidecar receives one quarter of the <RcWorkspace />'s CPU and memory (clamped to `100m`–`2` CPU and `256Mi`–`4Gi`, never exceeding half). With `runtime.podLevelResources: true`, the runtime container and `dockerd` share one Pod-level cgroup budget.

```mermaid
flowchart LR
  subgraph pod["Workspace Pod"]
    rt["Runtime container<br/>rc-kube + your processes<br/>DOCKER_HOST=unix:///run/rc/docker/docker.sock"]
    sock["/run/rc/docker<br/>(tmpfs)"]
    dk["docker sidecar<br/>rc-kube run → dockerd"]
  end
  data[("/var/lib/docker volume")]
  rt -- "docker CLI" --> sock
  sock --> dk
  dk --> data
  class rt workspace
  class dk,sock env
  class data storage
```

### Lazy start {#lazy-start}

With `docker.lazy: true`, the `docker` <RcModule /> binds `/run/rc/docker/docker.sock` immediately and defers starting `dockerd` until the first client connects:

- **Faster Pod startup:** The sidecar omits its startup probe, so the runtime container becomes ready without waiting for `dockerd`.
- **Lower idle memory:** Workspaces that never call Docker pay almost no `dockerd` memory overhead.
- **Persistent daemon once triggered:** After the first connection, `dockerd` stays running until the container stops, keeping background containers (such as `docker compose up -d` services) alive.

## Runtime compatibility {#runtime-compatibility}

Sidecar privilege depends on the runtime's Docker mode. Built-in presets ([`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)) match the <KubernetesRuntimeClass /> name by prefix and can be overridden with a [RuntimeDefinition](../../../configuration/runtime-definitions.md).

<PlatformGrid :platforms="runtimes" min="14rem" />

See [Isolation](../../operate/security/isolation.md#docker-in-docker) for the security model and the [Support Matrix](../support-matrix.md) for other runtime features.

::: warning Untrusted code
Do not set `docker.allowUnsafeDefaultRuntime: true` in clusters where Workspaces run untrusted code. A privileged container on `runc` can take over the <KubernetesNode>node</KubernetesNode> and every <KubernetesPod /> on it.
:::

## Turn on Docker for the cluster {#turn-on-docker-for-the-cluster}

Configure the `docker` section of [`rc-manager-config`](../../../configuration/manager-config.md). The recommended multi-tenant configuration routes Docker <RcWorkspace>Workspaces</RcWorkspace> to <TechKata>Kata</TechKata> CLH with raw `Block` Docker volumes and lazy start (matching `charts/rc/examples/values-baremetal-kata.yaml`):

```yaml
managerConfig:
  config:
    runtime:
      # Runtime container and dockerd share one Pod cgroup budget.
      podLevelResources: true
    docker:
      runtimeClass: kata-clh-runtime-rs
      storageClass: <block-storage-class>
      storageVolumeMode: block
      defaultStorage: 20Gi
      lazy: true
    defaults:
      workspace:
        docker:
          enabled: true   # Optional: Docker on by default
```

| Field | Default | Meaning |
| --- | --- | --- |
| `docker.runtimeClass` | `""` | <KubernetesRuntimeClass /> assigned to a <TechLinux /> Workspace that enables Docker without setting `spec.runtimeClassName`. Wins over `defaults.workspace.runtimeClassName`. |
| `docker.allowUnsafeDefaultRuntime` | `false` | Gate for `UnsafePrivileged` Docker on the host kernel (`runc`). Without it, such Workspaces fail with `FeatureGateRefused`. |
| `docker.dindImage` | see below | Docker-in-Docker sidecar image. |
| `docker.storageClass` | `""` | <KubernetesStorageClass /> for ephemeral `/var/lib/docker` <KubernetesPVC>PVCs</KubernetesPVC>. Empty falls back to memory-backed `emptyDir`. |
| `docker.storageVolumeMode` | `filesystem` | `filesystem` or `block`. `block` pairs with Kata `virtio-blk`. |
| `docker.defaultStorage` | `20Gi` | Default Docker volume size when a Workspace omits it. |
| `docker.registryMirror` | `""` | Pull-through registry mirror passed to `dockerd` via `--registry-mirror`. |
| `docker.lazy` | `false` | Defer starting `dockerd` until the first socket connection. |
| `defaults.workspace.docker.enabled` | unset | Enables Docker by default for Linux Workspaces without `spec.docker`. Requires `docker.runtimeClass` or `docker.allowUnsafeDefaultRuntime`. |

Full field reference: [`docker` in `rc-manager-config`](../../../reference/manager-config.md#docker). `docker.nodeSelector` and `docker.tolerations` have been removed—express placement in a <RcRuntimeDefinition /> matching the Docker RuntimeClass.

### The default `dindImage` differs by layer {#dind-image}

| Layer | Value | Source |
| --- | --- | --- |
| Built-in <RcManager>manager</RcManager> default | `docker:28-dind` | `DefaultDockerDinDImage` in [`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go) |
| <TechHelm>Helm chart</TechHelm> | `docker:29-dind` | `managerConfig.config.docker.dindImage` in [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) |
| `values-kind.yaml` preset | `docker:28-dind` | `charts/rc/examples/values-kind.yaml` |

- **Helm vs. raw manager:** An uncustomized Helm install runs `docker:29-dind`, while a manager started without `docker.dindImage` (such as Kustomize with no `docker` section) falls back to `docker:28-dind`.
- **Pinning and rollouts:** Set `docker.dindImage` explicitly, mirror it into private registries when required ([Registries and upgrades](../../operate/registries-and-upgrades.md)), and roll out version changes progressively via `rollouts.dockerDinDImage`.

## Storage {#storage}

The controller resolves the `/var/lib/docker` volume in this order ([`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go)):

| Case | Volume | Lifetime |
| --- | --- | --- |
| The <RcWorkspace /> sets `spec.docker.volume` | Workspace-owned <KubernetesPVC /> `<workspace>-docker` (<KubernetesStorageClass /> defaults to `docker.storageClass`, size to `docker.defaultStorage`) | Preserved across suspend and restart; recorded in `status.dockerVolumeClaimName` |
| `docker.storageClass` is set | Pre-created ephemeral PVC `<workspace>-docker-ephemeral` using `docker.storageVolumeMode` | Deleted on Workspace suspend, or after archiving when <RcStorageArchive>storage archives</RcStorageArchive> are enabled |
| Neither | Memory-backed `emptyDir` (guest tmpfs), capped at `docker.defaultStorage` | Lost when the <KubernetesPod /> stops |

::: tip Why not a plain emptyDir on Kata
Under <TechKata>Kata</TechKata>, a disk-backed `emptyDir` traverses `virtio-fs`, where `overlay2` fails and `dockerd` falls back to `vfs`. A raw `Block` PVC (`virtio-blk`, formatted ext4 inside the guest by the `mount-docker-data` sidecar) or guest tmpfs preserves native `overlay2`. Size Kata <KubernetesNode>nodes</KubernetesNode> accordingly when using tmpfs.
:::

Persistent Docker volume example:

```yaml
spec:
  docker:
    enabled: true
    volume:
      size: 50Gi
      storageClassName: <storage-class>
```

::: warning Block mode applies to ephemeral Docker volumes
The `mount-docker-data` sidecar formats and mounts a `Block` Docker volume only when the controller marks it as `Block`. Currently this applies to ephemeral volumes (`docker.storageVolumeMode: block`) and <RcWorkspaceWarmPool>warm pool</RcWorkspaceWarmPool> volumes, not to persistent `spec.docker.volume` ([`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go), `syncPersistentDockerPVC`). Keep persistent Docker volumes in `Filesystem` mode.
:::

## Use Docker in a Workspace {#use-docker-in-a-workspace}

Pass `--docker` to `rcctl workspace create` (or `--docker=false` to opt out when the cluster enables Docker by default):

```sh
rcctl -n development workspace create builder \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --docker
rcctl -n development exec builder -- docker run --rm hello-world
```

Manifest equivalent:

```yaml
spec:
  docker:
    enabled: true
```

When the target runtime cannot serve Docker, the Workspace blocks and reports one of:

- **`IncompatibleRuntimeCapabilities`:** Runtime disables Docker (e.g., <TechGvisor />).
- **`FeatureGateRefused`:** <TechRunc /> selected without `docker.allowUnsafeDefaultRuntime: true`.
- **`DockerUnavailable`:** Non-<TechLinux /> Workspace (`spec.os` is not `linux`).

## Verify {#verify}

On <TechKata>Kata</TechKata> CLH, verify the guest kernel, block device, and lazy `dockerd` start:

```sh
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker
rcctl -n smoke-test exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'
```

Full Kata configuration and <KubernetesNode>node</KubernetesNode> sizing: [Kata Containers](../runtimes/kata.md#deploy-kata-clh-with-lazy-docker-in-docker).

## Next steps {#next-steps}

- [GPUs](gpu.md): expose GPUs inside Docker-in-Docker containers.
- [Deployment Guide](../README.md): combine Docker with storage, archives, and <RcDatad />.
