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

This page explains how <TechDocker /> works inside a <RcWorkspace /> and how a cluster
operator turns it on. With Docker on, processes in a <TechLinux /> Workspace can run
`docker build`, `docker run`, `docker compose`, and `buildx` against their own,
isolated Docker daemon.

Docker is a cluster feature: the operator picks a safe runtime and storage in
the <RcManager>manager</RcManager> configuration, and then each Workspace opts in (or the cluster
turns it on by default). Docker is for Linux Workspaces only.

## Prerequisites {#prerequisites}

A cluster operator checks these once, from their machine.

<Prerequisites check="kubectl get runtimeclass
kubectl get storageclass
kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'
rcctl doctor">
<Prerequisite title="A RuntimeClass that can run dockerd" command="kubectl get runtimeclass">

A <TechKata>Kata</TechKata> CLH (`kata*`) or <TechSysbox /> (`sysbox*`) <KubernetesRuntimeClass />, such as `kata-clh-runtime-rs`. `runc` works only with `docker.allowUnsafeDefaultRuntime: true`; <TechGvisor /> does not work. See [Runtime compatibility](#runtime-compatibility).

</Prerequisite>
<Prerequisite title="A StorageClass for the Docker volume (optional)" command="kubectl get storageclass">

Only if you set `docker.storageClass`. For Kata, use one that provides `Block` volumes. Without it, `/var/lib/docker` is a memory-backed `emptyDir`.

</Prerequisite>
<Prerequisite title="The manager's Docker settings" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A10 'docker:'">

The `docker` section of `rc-manager-config`, see [Turn on Docker for the cluster](#turn-on-docker-for-the-cluster).

</Prerequisite>
<Prerequisite title="No removed Docker placement fields" command="rcctl doctor">

`rcctl doctor` reports a <RcManager>manager</RcManager> config that still sets `docker.nodeSelector` or `docker.tolerations`. See [Doctor](../../operate/doctor.md).

</Prerequisite>
<Prerequisite title="Linux Workspaces">

The API rejects `spec.docker` on a <RcWorkspace /> whose `spec.os` is not `linux`.

</Prerequisite>
</Prerequisites>

## How it works {#how-it-works}

`Workspace.spec.docker.enabled: true` adds a `docker` native sidecar to the <RcWorkspacePod />
([`internal/k8s/podspec/docker.go`](../../../../../../internal/k8s/podspec/docker.go)):

- The sidecar runs the Docker-in-Docker image (`docker.dindImage`) as root,
  under `rc-kube run`. The `docker` <RcModule /> of `rc-kube`
  ([`internal/rckube/dockerd`](../../../../../../internal/rckube/dockerd/))
  checks the Docker mode, sets up cgroup nesting with bounded retries, runs
  `dockerd`, and restarts it when it exits.
- `dockerd` listens on `/run/rc/docker/docker.sock`, on a small tmpfs shared
  with the runtime container. Every process gets
  `DOCKER_HOST=unix:///run/rc/docker/docker.sock`, so the `docker` CLI works
  with no setup.
- `/var/lib/docker` lives on its own volume, never on the home volume (see
  [Storage](#storage)).
- Without Pod-level resources, the sidecar takes a share of the <RcWorkspace />'s
  CPU and memory: a quarter of each, at least `100m` CPU and `256Mi` memory,
  at most `2` CPU and `4Gi`, and never more than half. With
  `runtime.podLevelResources: true`, the runtime container and `dockerd` share
  one Pod-level budget instead.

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

With `docker.lazy: true`, the `docker` Module binds the Docker socket at once
and starts `dockerd` only on the first client connection. The sidecar has no
startup probe in this mode, so the runtime container starts without waiting
for `dockerd`, and an idle Workspace uses almost no `dockerd` memory. Once
started, `dockerd` runs until the container stops, so background containers
such as `docker compose up -d` databases keep running.

## Runtime compatibility {#runtime-compatibility}

Whether the sidecar is privileged depends on the Docker mode of
the <RcWorkspace />'s runtime. The built-in presets
([`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go))
match the <KubernetesRuntimeClass /> name by prefix; a
[RuntimeDefinition](../../../configuration/runtime-definitions.md) can change
them.

<PlatformGrid :platforms="runtimes" min="14rem" />

See [Isolation](../../operate/security/isolation.md#docker-in-docker) for the
security model and the [Support Matrix](../support-matrix.md) for the rest of
each runtime's features.

::: warning Untrusted code
Do not set `docker.allowUnsafeDefaultRuntime: true` in a cluster where
Workspaces run code you do not trust. A privileged container on `runc` can
take over the <KubernetesNode>node</KubernetesNode> and every <KubernetesPod /> on it.
:::

## Turn on Docker for the cluster {#turn-on-docker-for-the-cluster}

Set the `docker` section of
[`rc-manager-config`](../../../configuration/manager-config.md). The safe
setup routes Docker <RcWorkspace>Workspaces</RcWorkspace> to <TechKata>Kata</TechKata> CLH with raw `Block` Docker volumes and
lazy start, as in `charts/rc/examples/values-baremetal-kata.yaml`:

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
| `docker.runtimeClass` | `""` | <KubernetesRuntimeClass /> given to a <TechLinux /> Workspace that enables Docker and sets no `spec.runtimeClassName`. It wins over `defaults.workspace.runtimeClassName`. |
| `docker.allowUnsafeDefaultRuntime` | `false` | Gate for `UnsafePrivileged` Docker on the host kernel (`runc`). Without it, such Workspaces fail with `FeatureGateRefused`. |
| `docker.dindImage` | see below | The Docker-in-Docker sidecar image. |
| `docker.storageClass` | `""` | <KubernetesStorageClass /> of ephemeral `/var/lib/docker` <KubernetesPVC>PVCs</KubernetesPVC>. Empty uses a memory-backed `emptyDir`. |
| `docker.storageVolumeMode` | `filesystem` | `filesystem` or `block`. `block` suits Kata `virtio-blk`. |
| `docker.defaultStorage` | `20Gi` | Size of the Docker volume when a Workspace sets none. |
| `docker.registryMirror` | `""` | Pull-through registry mirror passed to `dockerd` as `--registry-mirror`. |
| `docker.lazy` | `false` | Start `dockerd` on the first socket connection. |
| `defaults.workspace.docker.enabled` | unset | Turns Docker on for Linux Workspaces that do not set `spec.docker`. Requires `docker.runtimeClass` or `docker.allowUnsafeDefaultRuntime`. |

The full field list is in the
[manager config reference](../../../reference/manager-config.md#docker).
`docker.nodeSelector` and `docker.tolerations` were removed: express Docker
placement as a <RcRuntimeDefinition /> that matches the Docker RuntimeClass.

### The default `dindImage` differs by layer {#dind-image}

| Layer | Value | Source |
| --- | --- | --- |
| Built-in <RcManager>manager</RcManager> default | `docker:28-dind` | `DefaultDockerDinDImage` in [`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go) |
| <TechHelm>Helm chart</TechHelm> | `docker:29-dind` | `managerConfig.config.docker.dindImage` in [`charts/rc/values.yaml`](../../../../../../charts/rc/values.yaml) |
| `values-kind.yaml` preset | `docker:28-dind` | `charts/rc/examples/values-kind.yaml` |

A Helm install without overrides runs `docker:29-dind`. A manager started
without a `dindImage` (for example from the Kustomize manifests with no
`docker` section) runs `docker:28-dind`. Set `docker.dindImage` explicitly,
and mirror the image if you pull through a private registry (see
[Registries and upgrades](../../operate/registries-and-upgrades.md)). A
change rolls out per cohort with `rollouts.dockerDinDImage`.

## Storage {#storage}

The controller picks the `/var/lib/docker` volume in this order
([`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go)):

| Case | Volume | Lifetime |
| --- | --- | --- |
| The <RcWorkspace /> sets `spec.docker.volume` | A Workspace-owned <KubernetesPVC /> `<workspace>-docker`, from `spec.docker.volume` (<KubernetesStorageClass /> defaults to `docker.storageClass`, size to `docker.defaultStorage`) | Kept across suspension and restarts; recorded in `status.dockerVolumeClaimName` |
| `docker.storageClass` is set | A pre-created ephemeral PVC `<workspace>-docker-ephemeral`, in `docker.storageVolumeMode` | Deleted when the Workspace suspends, or after archiving when <RcStorageArchive>storage archives</RcStorageArchive> are on |
| Neither | A memory-backed `emptyDir` (guest tmpfs), limited to `docker.defaultStorage` | Lost when the <KubernetesPod /> stops |

::: tip Why not a plain emptyDir on Kata
Under <TechKata>Kata</TechKata>, a disk-backed `emptyDir` goes through `virtio-fs`, where
`overlay2` fails and `dockerd` falls back to `vfs`. A raw `Block` PVC
(`virtio-blk`, formatted ext4 in the guest by the `mount-docker-data`
sidecar) or guest tmpfs keeps native `overlay2`. A tmpfs volume uses memory,
so size Kata <KubernetesNode>nodes</KubernetesNode> for it.
:::

A persistent Docker volume on a Workspace:

```yaml
spec:
  docker:
    enabled: true
    volume:
      size: 50Gi
      storageClassName: <storage-class>
```

::: warning Block mode applies to ephemeral Docker volumes
The `mount-docker-data` sidecar formats and mounts a `Block` Docker volume
only when the controller marks it as one. In the current code it does so for
the ephemeral volume (`docker.storageVolumeMode: block`) and for a <RcWorkspaceWarmPool>warm pool</RcWorkspaceWarmPool>
volume, but not for a persistent `spec.docker.volume`
([`infra.go`](../../../../../../internal/objects/workspaces/workspace/infra.go),
`syncPersistentDockerPVC`). Keep a persistent Docker volume in `Filesystem`
mode.
:::

## Use Docker in a Workspace {#use-docker-in-a-workspace}

With `rcctl`, pass `--docker` on `workspace create`. Pass `--docker=false` to
opt out when the cluster turns Docker on by default:

```sh
rcctl -n development workspace create builder \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --docker
rcctl -n development exec builder -- docker run --rm hello-world
```

Or in the <RcWorkspace /> spec:

```yaml
spec:
  docker:
    enabled: true
```

If the runtime cannot provide Docker, the Workspace does not start and its
conditions name the reason: `IncompatibleRuntimeCapabilities`
(for example <TechGvisor />), `FeatureGateRefused` (`runc` without the gate), or
`DockerUnavailable` (not a <TechLinux /> Workspace).

## Verify {#verify}

On <TechKata>Kata</TechKata> CLH, check the guest kernel, the block device, and lazy start:

```sh
rcctl -n smoke-test workspace create smoke-kata --runtime-class kata-clh-runtime-rs --docker
rcctl -n smoke-test exec smoke-kata -- sh -c 'uname -r && lsblk && docker info --format "{{.ServerVersion}}"'
```

See [Kata Containers](../runtimes/kata.md#deploy-kata-clh-with-lazy-docker-in-docker)
for the full Kata setup and <KubernetesNode>node</KubernetesNode> sizing.

## Next steps {#next-steps}

- [GPUs](gpu.md): GPUs inside Docker-in-Docker containers.
- [Deployment Guide](../README.md): combine Docker with storage, archives, and <RcDatad />.
