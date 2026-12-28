# rc-manager-config Fields

This page lists every field of the `rc-manager-config` document (`apiVersion: config.rc.ayaka.io/v1alpha1`). For how to set the document, how it reloads, and common tasks, see [rc-manager-config](../configuration/manager-config.md).

Read the tables this way:

- **Field** is the YAML path inside the document.
- **Default** is the built-in value of the manager. The Helm chart sets some fields to its own values; see [Helm Chart](../configuration/helm.md#manager-configuration).
- **Flag / env** names the manager command line flag or `RC_ARCHIVE_*` environment variable that can set the same field. A flag or variable that is set wins over the document. "None" means only the document sets the field.

Value syntax:

- An empty string means "not set", so the lower layer stays in place.
- Fields typed `*bool` or `*int` keep an explicit `false` or `0`.
- Durations use Go syntax, such as `15m`, `1h`, or `24h`.
- Quantities use Kubernetes syntax, such as `20Gi` or `500m`.
- Decoding is strict. An unknown key fails the whole document.

Go types: [`internal/managerconfig/types.go`](../../../../internal/managerconfig/types.go), [`defaults.go`](../../../../internal/managerconfig/defaults.go), and [`rollout.go`](../../../../internal/managerconfig/rollout.go). Flag mapping: [`cmd/rc-manager/options_config.go`](../../../../cmd/rc-manager/options_config.go). Full example: [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml).

## Top level

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `apiVersion` | string | `config.rc.ayaka.io/v1alpha1` | Schema version. Any other value is rejected. The Helm chart adds it for you. |
| `runtime` | object | | [Runtime images and host directories](#runtime). |
| `lifecycle` | object | | [Retention deadlines](#lifecycle). |
| `docker` | object | | [Docker-in-Docker sidecar](#docker). |
| `needy` | object | | [needy Actors](#needy). Startup only. |
| `storageArchive` | object | | [Home volume archiving](#storagearchive). |
| `gpu` | object | | [GPU allocation](#gpu). |
| `dataPlane` | object | | [Data Plane identity](#dataplane). |
| `defaults` | object | | [Per-object defaults and conditional rules](#defaults). |
| `rollouts` | object | | [Progressive rollout flags](#rollouts). |

## `runtime`

Default images and host directories for Workspace Pods.

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `runtime.runnerImage` | string | `ghcr.io/nekomeowww/rc/runner:latest` | `--runner-image` | Linux runner image for a Workspace that sets no `spec.image` and no Home environment. Must not be empty. Repository and Worktree Jobs read it once at manager startup. |
| `runtime.windowsRunnerImage` | string | `""` | `--windows-runner-image` | Runner image for Windows Workspaces. |
| `runtime.darwinRunnerImage` | string | `""` | `--darwin-runner-image` | Runner image for macOS (`darwin`) Workspaces. |
| `runtime.darwinWorkspaceRoot` | string | `""` | `--darwin-workspace-root` | Absolute host path on macOS worker nodes under which Workspace homes live. Darwin Workspaces are blocked with `DarwinWorkspaceRootRequired` until it is set. |
| `runtime.lxcfsDir` | string | `""` | `--lxcfs-dir` | Absolute host directory served by LXCFS, such as `/var/lib/lxcfs`. Empty disables LXCFS mounts. |
| `runtime.rcKubeImage` | string | `ghcr.io/nekomeowww/rc/rc-kube:<release>` (`latest` for development builds) | `--rc-kube-image` | Image mounted as an `ImageVolume` to inject `rc-kube` and `tini` into Linux Pods. |
| `runtime.envToolsImage` | string | `ghcr.io/nekomeowww/rc/env-tools:<release>` (`latest` for development builds) | `--env-tools-image` | Image mounted into WorkspaceEnvironment build Pods. |
| `runtime.podLevelResources` | bool | `false` | `--enable-pod-level-resources` | Sets Pod-level `spec.resources` on Workspace Pods, so the runtime and its sidecars share one Pod budget. Needs a Kubernetes version with Pod-level resources. |

If `lxcfsDir` is set on a node that does not run LXCFS, the kubelet fails the Pod with `FailedMount`. Turn it off per runtime with [`rollouts.lxcfsDir`](#rollouts).

## `lifecycle`

Automatic retention deadlines. No flags.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `lifecycle.workspaceStartTimeout` | duration | `1h` | Minimum idle grace period before a starting Workspace becomes Ready. Must be positive. |
| `lifecycle.temporaryWorkspaceStartTimeout` | duration | `15m` | How long a temporary Workspace (for example from `rcctl run`) may exist without executions before cleanup. Must be positive. |
| `lifecycle.temporaryWorkspaceCleanupDelay` | duration | `5m` | Grace period after a temporary Workspace's processes exit before it is deleted. Must be positive. |

## `docker`

The per-Workspace Docker-in-Docker sidecar (`Workspace.spec.docker`).

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `docker.runtimeClass` | string | `""` | `--docker-runtime-class` | RuntimeClass given to a Linux Workspace that enables Docker and sets no `spec.runtimeClassName`, such as `kata-clh-runtime-rs`. It wins over `defaults.workspace.runtimeClassName`. |
| `docker.allowUnsafeDefaultRuntime` | bool | `false` | `--docker-allow-unsafe-default-runtime` | The Feature Gate for privileged Docker on the host kernel (Docker mode `UnsafePrivileged`, the built-in mode of `runc`). Without it, Docker on such a runtime fails resolution with `FeatureGateRefused`. Not for multi-tenant clusters. |
| `docker.dindImage` | string | `docker:28-dind` | `--docker-dind-image` | Docker-in-Docker sidecar image. The Helm chart sets `docker:29-dind`. |
| `docker.storageClass` | string | `""` | `--docker-storage-class` | StorageClass of the `/var/lib/docker` volume. Empty gives an ephemeral Workspace an `emptyDir` instead of a PVC, and gives a persistent Docker volume that sets no StorageClass the cluster default StorageClass. Source: [`internal/k8s/podspec/docker.go`](../../../../internal/k8s/podspec/docker.go), [`infra.go`](../../../../internal/objects/workspaces/workspace/infra.go). |
| `docker.storageVolumeMode` | string | `filesystem` | `--docker-storage-volume-mode` | `filesystem` or `block`. `block` suits Kata `virtio-blk`. |
| `docker.defaultStorage` | quantity | `20Gi` | `--docker-default-storage` | Size of the Docker PVC. Must be positive. |
| `docker.registryMirror` | string | `""` | `--docker-registry-mirror` | Pull-through registry mirror URL passed to `dockerd`. |
| `docker.lazy` | bool | `false` | `--docker-lazy` | Starts `dockerd` on the first Docker socket connection instead of at Pod start. |

`docker.nodeSelector` and `docker.tolerations` were removed. Strict decoding rejects them, and `rcctl doctor` reports a manager config that still sets them. Express Docker placement as a [RuntimeDefinition](../configuration/runtime-definitions.md) that matches the Docker RuntimeClass.

## `needy`

Settings for [needy Actors](../configuration/components.md#needy-actors) and executor Workspaces. needy is off while `image` is empty. **The manager reads this section at startup only.** A hot reload that changes any `needy` field is rejected as a whole.

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `needy.image` | string | `""` | `--needy-image` | Image that provides `needy`. The daemon and the actor runner run in it, and executor Workspaces copy `needy` from it. |
| `needy.kvmGroup` | int64 | `0` | `--needy-kvm-group` | Group that owns `/dev/kvm` on KVM nodes. `0` adds no supplemental group. Must not be negative. The Helm value `needyKvmGroup` sets this flag. |
| `needy.controllerNamespace` | string | `POD_NAMESPACE` | `--needy-controller-namespace` | Manager namespace admitted to each daemon by needy NetworkPolicies. Empty admits no manager Pod. |
| `needy.kvmResource` | string | `""` | `--needy-kvm-resource` | Extended resource that exposes `/dev/kvm`. Required when `daemonKvm` is `true`. |
| `needy.kvmNodeSelector` | map[string]string | `{}` | `--needy-kvm-node-selector` | Node selector for Pods that need KVM. |
| `needy.kvmTolerations` | []Toleration | `[]` | `--needy-kvm-tolerations` | Tolerations for Pods that need KVM. |
| `needy.daemonKvm` | bool | `false` | `--needy-daemon-kvm` | Places the daemon on a KVM node so it can build image steps itself. |
| `needy.daemonStorageClass` | string | `""` | `--needy-daemon-storage-class` | Keeps daemon state on a PVC of this class. Empty uses an `emptyDir`, which loses run history on every restart. |
| `needy.gatewayBlockCIDRs` | []string | `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]` | `--needy-gateway-block-cidrs` | Ranges the actor gateway refuses, such as the cluster's Pod, Service, and node ranges. Each entry must be a valid CIDR. |
| `needy.networkPolicies` | bool | `false` | `--needy-network-policies` | Makes the manager keep NetworkPolicies for the daemon and actor runners. Needs a CNI that enforces them. |

## `storageArchive`

Archiving of suspended Workspace home volumes to S3-compatible object storage or to CSI VolumeSnapshots. For setup, see [Storage & S3 Archival](../guide/operate/storage-archive.md).

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `storageArchive.clusterName` | string | `""` | `RC_ARCHIVE_CLUSTER_NAME` | Cluster identifier used in S3 object key prefixes. |
| `storageArchive.bucket` | string | `""` | `RC_ARCHIVE_S3_BUCKET` | S3 bucket for home volume archives. |
| `storageArchive.region` | string | `""` | `RC_ARCHIVE_AWS_REGION` | Region of the bucket. |
| `storageArchive.endpoint` | string | `""` | `RC_ARCHIVE_S3_ENDPOINT` | Custom S3-compatible endpoint URL. Leave empty for AWS S3. |
| `storageArchive.disableTLS` | bool | `false` | `RC_ARCHIVE_S3_DISABLE_TLS` | Disables TLS to the endpoint. Only for local or development endpoints. |
| `storageArchive.accessRoleARN` | string | `""` | `RC_ARCHIVE_ACCESS_ROLE_ARN` | IAM role ARN assumed through STS to mint per-Workspace, prefix-scoped credentials. |
| `storageArchive.afterSuspended` | duration | `1h` | `RC_ARCHIVE_AFTER_SUSPENDED` | Delay after a Workspace suspends before its home is archived. Must not be negative. |
| `storageArchive.sessionDuration` | duration | `1h` | `RC_ARCHIVE_SESSION_DURATION` | STS `AssumeRole` session lifetime. Between `15m` and `12h`. |
| `storageArchive.format` | string | `kopia` | `RC_ARCHIVE_FORMAT` | `kopia` (file-level incremental), `ext4-block` (allocated ext4 blocks of a raw `Block` PVC, compressed with zstd), or `volume-snapshot` (CSI VolumeSnapshots, no S3 transfer). |
| `storageArchive.restoreMode` | string | `pod` | `RC_ARCHIVE_RESTORE_MODE` | Where an S3 restore runs on wake: `pod` (init container in the waking runtime Pod) or `job` (a separate `runc` Job before the Pod is created). |
| `storageArchive.restoreParallel` | int | `8` | `RC_ARCHIVE_RESTORE_PARALLEL` | Parallelism of Kopia restores. Must be positive. |
| `storageArchive.blockArchiveImage` | string | `ghcr.io/nekomeowww/rc/block-archive:<release>` | `RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE` | Image of `ext4-block` archive and restore Jobs. |
| `storageArchive.holdImage` | string | `registry.k8s.io/pause:3.10` | `RC_ARCHIVE_HOLD_IMAGE` | Small image used to hold a node-local PVC while archive Jobs run. |
| `storageArchive.kopia` | object | | | See [`storageArchive.kopia`](#storagearchive-kopia). |
| `storageArchive.volumeSnapshot` | object | | | See [`storageArchive.volumeSnapshot`](#storagearchive-volumesnapshot). |
| `storageArchive.kopiaImage` | string | `""` | | Deprecated. Use `kopia.image`. |
| `storageArchive.kopiaResources` | object | none | | Deprecated. Use `kopia.resources`. Fields: `cpuRequest`, `memoryRequest`, `cpuLimit`, `memoryLimit`. |

Default values come from [`internal/objects/workspaces/archive/config.go`](../../../../internal/objects/workspaces/archive/config.go). The environment overlay is in `archiveEnvironment` in [`options_config.go`](../../../../cmd/rc-manager/options_config.go).

### `storageArchive.kopia`

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `storageArchive.kopia.image` | string | `kopia/kopia:0.22.3` | `RC_ARCHIVE_KOPIA_IMAGE` | Kopia image for archive and restore. |
| `storageArchive.kopia.resources` | ResourceRequirements | requests `100m` CPU and `256Mi` memory; limits `2` CPU and `2Gi` memory | `RC_ARCHIVE_KOPIA_CPU_REQUEST`, `RC_ARCHIVE_KOPIA_MEMORY_REQUEST`, `RC_ARCHIVE_KOPIA_CPU_LIMIT`, `RC_ARCHIVE_KOPIA_MEMORY_LIMIT` | Resources of Kopia containers. Each quantity must be positive. |
| `storageArchive.kopia.contentCacheMB` | int | `512` | `RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB` | Kopia content cache limit in MiB. Must be positive. |
| `storageArchive.kopia.metadataCacheMB` | int | `256` | `RC_ARCHIVE_KOPIA_METADATA_CACHE_MB` | Kopia metadata cache limit in MiB. Must be positive. |
| `storageArchive.kopia.tmpfsSize` | quantity | `2Gi` | `RC_ARCHIVE_KOPIA_TMPFS_SIZE` | Size limit of the memory-backed `emptyDir` for the Kopia cache and temporary files. Must be positive. |
| `storageArchive.kopia.extraArgs` | []string | `[]` | | Extra arguments for Kopia commands. Entries must not be empty. |
| `storageArchive.kopia.extraEnvs` | []EnvVar | `[]` | | Extra environment variables for Kopia containers. Each needs a name. |

### `storageArchive.volumeSnapshot`

Used when `format` is `volume-snapshot`, or when a Workspace sets `spec.storage.archive.volumeSnapshot`. A Workspace can override each field there.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `storageArchive.volumeSnapshot.snapshotClassName` | string | `""` | VolumeSnapshotClass for home snapshots. Empty uses the cluster default VolumeSnapshotClass. |
| `storageArchive.volumeSnapshot.keepLatest` | int | `2` | Ready snapshots kept per Workspace after each archive. Between `1` and `10`. |
| `storageArchive.volumeSnapshot.restoreStorageClassName` | string | `""` | StorageClass used only for a home PVC restored from a snapshot. New, empty homes keep their normal StorageClass. |
| `storageArchive.volumeSnapshot.fallbackStorageClassName` | string | `""` | StorageClass to retry with when provisioning a PVC from a snapshot fails (`ProvisioningFailed`). |

### Secret archive settings

These are read only from the environment and never enter the document: `RC_ARCHIVE_REPO_PASSWORD_SECRET`, `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, and `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`. Set them from a Kubernetes Secret.

## `gpu`

How `Workspace.spec.gpu` becomes Pod resources.

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `gpu.mode` | string | `Extended` | None | `Extended` (device-plugin extended resources in requests and limits) or `DRA` (a Workspace-owned `resource.k8s.io/v1` ResourceClaimTemplate). |
| `gpu.resource` | string | `nvidia.com/gpu` | `--gpu-resource` | Extended resource for `spec.gpu.count` in `Extended` mode. |
| `gpu.memoryResource` | string | `nvidia.com/gpumem` | `--gpu-memory-resource` | Extended resource for `spec.gpu.memory`, in whole MiB rounded up, in `Extended` mode. |
| `gpu.coresResource` | string | `nvidia.com/gpucores` | `--gpu-cores-resource` | Extended resource for `spec.gpu.cores` (percent) in `Extended` mode. |
| `gpu.dra.deviceClassName` | string | `""` | None | DRA DeviceClass used when a Workspace sets no `spec.gpu.deviceClassName`. Required when `mode` is `DRA`. |
| `gpu.dra.driverType` | string | `HostDevice` | None | `HostDevice` (host device nodes, for runtimes such as `runc`, Sysbox, or gVisor) or `VFIO` (PCIe passthrough for VM runtimes such as Kata). It decides which GPU capability mode of the RuntimeDefinition the workload needs. |
| `gpu.dra.memoryCapacityKey` | string | `memory` | None | DRA capacity key filled from `spec.gpu.memory`. |
| `gpu.dra.coresCapacityKey` | string | `cores` | None | DRA capacity key filled from `spec.gpu.cores`. |

## `dataPlane`

The SPIFFE identity of the Workspace Data Plane. For the full setup, see [Data Plane Gateway & mTLS](../guide/operate/security/sandbox-gateway.md).

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `dataPlane.gatewaySPIFFEID` | string | `""` | `--data-plane-gateway-spiffe-id` | SPIFFE ID of the Data Plane Gateway. A Workspace runtime accepts mTLS connections only from this ID. A Workspace with `spec.dataPlane.enabled: true` fails while it is empty. |
| `dataPlane.spiffeSocketDir` | string | `/spiffe-workload-api` when empty | `--data-plane-spiffe-socket-dir` | Mount path of the SPIFFE volume in the Workspace Pod: the Workload API socket directory in CSI mode, or the credential directory in PodCertificate mode. |
| `dataPlane.podCertificateSigner` | string | `""` | `--data-plane-pod-certificate-signer` | Kubernetes `PodCertificateRequest` signer, such as `spiffe.io/spire`. When set, Workspace Pods get a projected Pod certificate (SPIFFE mode `PodCertificate`) instead of the `csi.spiffe.io` socket (mode `CSI`). Kata supports only `PodCertificate`. |

## `defaults`

Values applied when a Workspace or WorkspaceEnvironment omits them, plus ordered conditional rules. Every matching rule applies, in list order. No flags.

### `defaults.workspace`

| Field | Type | Description |
| --- | --- | --- |
| `defaults.workspace.image` | string | Default Linux runner image. Wins over `runtime.runnerImage`. |
| `defaults.workspace.runtimeClassName` | string | Default RuntimeClass. |
| `defaults.workspace.automountServiceAccountToken` | bool | Default for mounting the ServiceAccount token. Applies to Linux and native Windows Workspaces; Darwin and Hyper-V VM runtimes stay `false` unless the Workspace sets it. |
| `defaults.workspace.storage.storageClassName` | string | Default home StorageClass. |
| `defaults.workspace.storage.volumeMode` | string | `Filesystem` or `Block`. |
| `defaults.workspace.docker.enabled` | bool | Enables Docker by default on Linux Workspaces. Requires `docker.runtimeClass` or `docker.allowUnsafeDefaultRuntime`. |
| `defaults.workspace.warmPoolRef.name` | string | Default WorkspaceWarmPool to claim from. |

### `defaults.env`

| Field | Type | Description |
| --- | --- | --- |
| `defaults.env.storage.storageClassName` | string | Default StorageClass of WorkspaceEnvironment volumes. |
| `defaults.env.storage.volumeMode` | string | `Filesystem` or `Block`. |

### `defaults.rules[]`

Each rule has the [rule matcher](#rule-matcher) fields, a `workspace` overlay with the fields of `defaults.workspace`, and an `env` overlay with the fields of `defaults.env`.

## `rollouts`

Progressive rollout flags. Each flag is `{default, rules[]}`. The first matching rule wins. When `default` is omitted, the flag falls back to the base field. Each rule has the [rule matcher](#rule-matcher) fields plus `value`. For how rollouts work, see [Progressive Rollouts](../configuration/rollouts.md).

| Field | Value type | Overrides | Allowed values |
| --- | --- | --- | --- |
| `rollouts.homeVolumeMode` | string | Home volume mode when the Workspace sets none | `Filesystem`, `Block` |
| `rollouts.runnerImage` | string | `runtime.runnerImage` (after defaults) | Not blank |
| `rollouts.rcKubeImage` | string | `runtime.rcKubeImage` | Not blank |
| `rollouts.lxcfsDir` | string | `runtime.lxcfsDir` | Empty (disables LXCFS) or an absolute path |
| `rollouts.dockerDinDImage` | string | `docker.dindImage` | Not blank |
| `rollouts.dockerStorageVolumeMode` | string | `docker.storageVolumeMode` | `filesystem`, `block` |
| `rollouts.archiveKopiaImage` | string | `storageArchive.kopia.image` | Not blank |
| `rollouts.archiveRestoreParallel` | int | `storageArchive.restoreParallel` | Positive |
| `rollouts.archiveRestoreMode` | string | `storageArchive.restoreMode` | `pod`, `job` |
| `rollouts.archiveFormat` | string | `storageArchive.format` | `kopia`, `ext4-block`, `volume-snapshot` |
| `rollouts.archiveAfterSuspended` | duration | `storageArchive.afterSuspended` | Not negative |
| `rollouts.features.<name>` | bool | A named feature flag | `true`, `false`. Only `features.dockerLazy` (overrides `docker.lazy`) is read today. |

## Rule matcher

`defaults.rules[]` and every rollout rule share these fields. All set fields must match (logical AND). An empty field matches everything.

| Field | Type | Description |
| --- | --- | --- |
| `name` | string | Required. Unique within its list. Shown in metrics, attributions, and the rollouts Pod annotation. |
| `matchNamespaces` | []string | Glob patterns (Go `path.Match`) for the namespace. |
| `matchRuntimeClasses` | []string | Glob patterns for the RuntimeClass name. |
| `matchLabels` | map[string]string | Labels that must be present with these values. |
| `matchAnnotations` | map[string]string | Annotations that must be present with these values. |
| `when` | string | CEL boolean expression, cost limit `1000`. Variables: `name`, `uid`, `runtimeClass`, `labels`, `annotations`, `hasGPU`, `hasResourceClaims`, and the maps `workspace` and `env`, which also hold `namespace`. A compile error fails the document. |
| `percentage` | int | `0` to `100`. Omitted means every matching object. |
| `bucketBy` | string | Stable hash key for `percentage`: `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`. A missing label or annotation falls back to the UID. |

Source: [`defaults.go`](../../../../internal/managerconfig/defaults.go), [`rollout.go`](../../../../internal/managerconfig/rollout.go), and [`cel.go`](../../../../internal/managerconfig/cel.go).

## ConfigMap flags

| Flag | Default | Description |
| --- | --- | --- |
| `--configmap-name` | `rc-manager-config` | ConfigMap in the manager namespace (`POD_NAMESPACE`). An empty value disables ConfigMap loading. |
| `--configmap-key` | `config.yaml` | Data key that holds the document. |
| `--configmap-required` | `false` | Fail at startup when the ConfigMap does not exist. |
