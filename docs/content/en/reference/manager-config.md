# rc-manager-config Fields

Complete schema reference for `rc-manager-config` (`apiVersion: config.rc.ayaka.io/v1alpha1`). For setup, hot-reload behavior, and examples, see [rc-manager-config](../configuration/manager-config.md).

Table conventions:

- **Field:** YAML path inside `config.yaml`.
- **Default:** Built-in <RcManager>manager</RcManager> default (the <TechHelm>Helm chart</TechHelm> overrides selected defaults; see [Helm Chart](../configuration/helm.md#manager-configuration)).
- **Flag / env:** CLI flag or `RC_ARCHIVE_*` environment variable that overrides the document when explicitly set. `None` indicates ConfigMap-only fields.

Value rules:

- Empty string means unset — lower layers remain intact.
- Pointer fields (`*bool`, `*int`) preserve explicit `false` or `0`.
- Durations use <TechGo /> syntax (`15m`, `1h`, `24h`); quantities use <Kubernetes /> syntax (`20Gi`, `500m`).
- Strict decoding rejects unknown keys across the entire document.

Sources: Go types in [`internal/managerconfig/types.go`](../../../../internal/managerconfig/types.go), [`defaults.go`](../../../../internal/managerconfig/defaults.go), and [`rollout.go`](../../../../internal/managerconfig/rollout.go); flag mapping in [`cmd/rc-manager/options_config.go`](../../../../cmd/rc-manager/options_config.go); full example in [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml).

## Top level {#top-level}

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `apiVersion` | string | `config.rc.ayaka.io/v1alpha1` | Schema version (any other value is rejected; injected automatically by the Helm chart). |
| `runtime` | object | | [Runtime images and host directories](#runtime). |
| `lifecycle` | object | | [Retention deadlines](#lifecycle). |
| `docker` | object | | [Docker-in-Docker sidecar](#docker). |
| `needy` | object | | [needy Actors](#needy). Startup only. |
| `storageArchive` | object | | [Home volume archiving](#storagearchive). |
| `gpu` | object | | [GPU allocation](#gpu). |
| `dataPlane` | object | | [Data Plane identity](#dataplane). |
| `defaults` | object | | [Per-object defaults and conditional rules](#defaults). |
| `rollouts` | object | | [Progressive rollout flags](#rollouts). |

## `runtime` {#runtime}

Default images and host directories for <RcWorkspacePod>Workspace Pods</RcWorkspacePod>.

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `runtime.runnerImage` | string | `ghcr.io/nekomeowww/rc/runner:latest` | `--runner-image` | <TechLinux /> <RcRunnerImage>runner image</RcRunnerImage> when a <RcWorkspace /> omits `spec.image` and has no Home environment. Must not be empty. <RcRepository /> and <RcWorktree /> Jobs read it once at manager startup. |
| `runtime.windowsRunnerImage` | string | `""` | `--windows-runner-image` | Runner image for <TechWindows /> Workspaces. |
| `runtime.darwinRunnerImage` | string | `""` | `--darwin-runner-image` | Runner image for <TechMacOS>macOS</TechMacOS> (`darwin`) Workspaces. |
| `runtime.darwinWorkspaceRoot` | string | `""` | `--darwin-workspace-root` | Absolute host path on macOS worker nodes holding Workspace homes. Darwin Workspaces block with `DarwinWorkspaceRootRequired` until set. |
| `runtime.lxcfsDir` | string | `""` | `--lxcfs-dir` | Absolute host directory served by <TechLXCFS /> (e.g., `/var/lib/lxcfs`). Empty disables LXCFS mounts. |
| `runtime.rcKubeImage` | string | `ghcr.io/nekomeowww/rc/rc-kube:<release>` (`latest` for development builds) | `--rc-kube-image` | Image mounted via <KubernetesImageVolume /> to inject `rc-kube` and `tini` into Linux Pods. |
| `runtime.envToolsImage` | string | `ghcr.io/nekomeowww/rc/env-tools:<release>` (`latest` for development builds) | `--env-tools-image` | Image mounted into <RcWorkspaceEnvironment /> build Pods. |
| `runtime.podLevelResources` | bool | `false` | `--enable-pod-level-resources` | Sets Pod-level `spec.resources` on Workspace Pods so runtime and sidecars share one Pod budget (requires Kubernetes Pod-level resources support). |
| `runtime.hotMounts` | bool | `false` (the Helm chart sets it from `rcNode.enabled`) | `--enable-hot-mounts` | Adds the hot-mount bus of `rc-node` to Linux Workspace Pods whose runtime supports Worktree hot mounts. Turn it on only when `rc-node` runs on every node that runs Linux Workspaces: kubelet cannot start a Pod with the bus on a node without `rc-node`. When off, Worktree mounts are static Pod volumes. |

Setting `lxcfsDir` on nodes without LXCFS causes `FailedMount`; disable per runtime with [`rollouts.lxcfsDir`](#rollouts).

## `lifecycle` {#lifecycle}

Automatic retention deadlines (no CLI flags).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `lifecycle.workspaceStartTimeout` | duration | `1h` | Minimum idle grace period before a starting Workspace becomes `Ready`. Must be positive. |
| `lifecycle.temporaryWorkspaceStartTimeout` | duration | `15m` | Maximum lifetime for a <RcTemporaryWorkspace>temporary Workspace</RcTemporaryWorkspace> (e.g., from `rcctl run`) with no executions before cleanup. Must be positive. |
| `lifecycle.temporaryWorkspaceCleanupDelay` | duration | `5m` | Grace period after a temporary Workspace's processes exit before deletion. Must be positive. |

## `docker` {#docker}

Per-Workspace <TechDocker>Docker-in-Docker</TechDocker> sidecar (`Workspace.spec.docker`).

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `docker.runtimeClass` | string | `""` | `--docker-runtime-class` | <KubernetesRuntimeClass /> assigned to Linux Workspaces enabling Docker without `spec.runtimeClassName` (e.g., `kata-clh-runtime-rs`). Overrides `defaults.workspace.runtimeClassName`. |
| `docker.allowUnsafeDefaultRuntime` | bool | `false` | `--docker-allow-unsafe-default-runtime` | Feature Gate permitting privileged Docker on the host kernel (`UnsafePrivileged`, the built-in <TechRunc /> mode). Without it, resolution fails with `FeatureGateRefused`. Not for multi-tenant clusters. |
| `docker.dindImage` | string | `docker:28-dind` | `--docker-dind-image` | Docker-in-Docker sidecar image (Helm chart sets `docker:29-dind`). |
| `docker.storageClass` | string | `""` | `--docker-storage-class` | <KubernetesStorageClass /> for `/var/lib/docker`. Empty uses `emptyDir` for ephemeral Workspaces and the cluster default StorageClass for persistent Docker volumes without an explicit class ([`internal/k8s/podspec/docker.go`](../../../../internal/k8s/podspec/docker.go), [`infra.go`](../../../../internal/objects/workspaces/workspace/infra.go)). |
| `docker.storageVolumeMode` | string | `filesystem` | `--docker-storage-volume-mode` | `filesystem` or `block` (`block` suits <TechKata>Kata</TechKata> `virtio-blk`). |
| `docker.defaultStorage` | quantity | `20Gi` | `--docker-default-storage` | Docker <KubernetesPVC /> size. Must be positive. |
| `docker.registryMirror` | string | `""` | `--docker-registry-mirror` | Pull-through registry mirror URL passed to `dockerd`. |
| `docker.lazy` | bool | `false` | `--docker-lazy` | Start `dockerd` on first Docker socket connection rather than at Pod startup. |

`docker.nodeSelector` and `docker.tolerations` have been removed: strict decoding rejects them and `rcctl doctor` flags them. Define Docker node placement in a [RuntimeDefinition](../configuration/runtime-definitions.md) matching the Docker RuntimeClass.

## `needy` {#needy}

Configuration for [needy Actors](../configuration/components.md#needy-actors) and executor Workspaces. Disabled while `image` is empty. **Read at manager startup only** — any hot reload modifying a `needy` field is rejected as a whole.

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `needy.image` | string | `""` | `--needy-image` | Image providing `needy` for daemons, <RcActor /> runners, and binary injection into executor Workspaces. |
| `needy.kvmGroup` | int64 | `0` | `--needy-kvm-group` | Group owning `/dev/kvm` on <TechKVM /> nodes (`0` adds no supplemental group; must be non-negative). Set via Helm value `needyKvmGroup`. |
| `needy.controllerNamespace` | string | `POD_NAMESPACE` | `--needy-controller-namespace` | Manager <KubernetesNamespace>namespace</KubernetesNamespace> permitted by needy NetworkPolicies to reach each daemon; empty admits no manager Pod. |
| `needy.kvmResource` | string | `""` | `--needy-kvm-resource` | Extended resource exposing `/dev/kvm`. Required when `daemonKvm` is `true`. |
| `needy.kvmNodeSelector` | map[string]string | `{}` | `--needy-kvm-node-selector` | Node selector for Pods requiring KVM. |
| `needy.kvmTolerations` | []Toleration | `[]` | `--needy-kvm-tolerations` | Tolerations for Pods requiring KVM. |
| `needy.daemonKvm` | bool | `false` | `--needy-daemon-kvm` | Schedule the daemon on a KVM node so it can execute image build steps locally. |
| `needy.daemonStorageClass` | string | `""` | `--needy-daemon-storage-class` | StorageClass for daemon state PVC; empty uses `emptyDir` (run history lost on restart). |
| `needy.gatewayBlockCIDRs` | []string | `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]` | `--needy-gateway-block-cidrs` | Valid CIDRs blocked by the actor egress gateway (e.g., cluster Pod, Service, and node ranges). |
| `needy.networkPolicies` | bool | `false` | `--needy-network-policies` | Reconcile NetworkPolicies for daemons and actor runners (requires enforcing CNI). |

## `storageArchive` {#storagearchive}

Archiving suspended Workspace home volumes to <TechS3 />-compatible storage or CSI <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot> ([Storage & S3 Archival](../guide/operate/storage-archive.md)). Defaults: [`internal/objects/workspaces/archive/config.go`](../../../../internal/objects/workspaces/archive/config.go); env overlay: `archiveEnvironment` in [`options_config.go`](../../../../cmd/rc-manager/options_config.go).

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `storageArchive.clusterName` | string | `""` | `RC_ARCHIVE_CLUSTER_NAME` | Cluster identifier used in S3 object key prefixes. |
| `storageArchive.bucket` | string | `""` | `RC_ARCHIVE_S3_BUCKET` | S3 bucket storing home volume archives. |
| `storageArchive.region` | string | `""` | `RC_ARCHIVE_AWS_REGION` | Bucket region. |
| `storageArchive.endpoint` | string | `""` | `RC_ARCHIVE_S3_ENDPOINT` | Custom S3-compatible endpoint URL (leave empty for AWS S3). |
| `storageArchive.disableTLS` | bool | `false` | `RC_ARCHIVE_S3_DISABLE_TLS` | Disable TLS to the endpoint (local/dev endpoints only). |
| `storageArchive.accessRoleARN` | string | `""` | `RC_ARCHIVE_ACCESS_ROLE_ARN` | IAM role ARN assumed via STS to mint per-Workspace, prefix-scoped credentials. |
| `storageArchive.afterSuspended` | duration | `1h` | `RC_ARCHIVE_AFTER_SUSPENDED` | Delay after Workspace suspension before archiving home. Must be non-negative. |
| `storageArchive.sessionDuration` | duration | `1h` | `RC_ARCHIVE_SESSION_DURATION` | STS `AssumeRole` session lifetime (`15m` to `12h`). |
| `storageArchive.format` | string | `kopia` | `RC_ARCHIVE_FORMAT` | `kopia` (file-level incremental), `ext4-block` (allocated ext4 blocks of a raw `Block` PVC, zstd-compressed), or `volume-snapshot` (CSI VolumeSnapshots, no S3 transfer). |
| `storageArchive.restoreMode` | string | `pod` | `RC_ARCHIVE_RESTORE_MODE` | S3 restore execution on wake: `pod` (init container in waking runtime Pod) or `job` (separate `runc` <KubernetesJob /> prior to Pod creation). |
| `storageArchive.restoreParallel` | int | `8` | `RC_ARCHIVE_RESTORE_PARALLEL` | Kopia restore parallelism. Must be positive. |
| `storageArchive.blockArchiveImage` | string | `ghcr.io/nekomeowww/rc/block-archive:<release>` | `RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE` | Image for `ext4-block` archive and restore Jobs. |
| `storageArchive.holdImage` | string | `registry.k8s.io/pause:3.10` | `RC_ARCHIVE_HOLD_IMAGE` | Minimal pause image holding a node-local PVC while archive Jobs execute. |
| `storageArchive.kopia` | object | | | See [`storageArchive.kopia`](#storagearchive-kopia). |
| `storageArchive.volumeSnapshot` | object | | | See [`storageArchive.volumeSnapshot`](#storagearchive-volumesnapshot). |
| `storageArchive.kopiaImage` | string | `""` | | Deprecated; use `kopia.image`. |
| `storageArchive.kopiaResources` | object | none | | Deprecated; use `kopia.resources`. Fields: `cpuRequest`, `memoryRequest`, `cpuLimit`, `memoryLimit`. |

### `storageArchive.kopia` {#storagearchive-kopia}

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `storageArchive.kopia.image` | string | `kopia/kopia:0.22.3` | `RC_ARCHIVE_KOPIA_IMAGE` | Kopia image for archive and restore. |
| `storageArchive.kopia.resources` | ResourceRequirements | requests `100m` CPU, `256Mi` memory; limits `2` CPU, `2Gi` memory | `RC_ARCHIVE_KOPIA_CPU_REQUEST`, `RC_ARCHIVE_KOPIA_MEMORY_REQUEST`, `RC_ARCHIVE_KOPIA_CPU_LIMIT`, `RC_ARCHIVE_KOPIA_MEMORY_LIMIT` | Kopia container resources; each quantity must be positive. |
| `storageArchive.kopia.contentCacheMB` | int | `512` | `RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB` | Kopia content cache limit (MiB). Must be positive. |
| `storageArchive.kopia.metadataCacheMB` | int | `256` | `RC_ARCHIVE_KOPIA_METADATA_CACHE_MB` | Kopia metadata cache limit (MiB). Must be positive. |
| `storageArchive.kopia.tmpfsSize` | quantity | `2Gi` | `RC_ARCHIVE_KOPIA_TMPFS_SIZE` | Memory-backed `emptyDir` limit for Kopia cache and scratch files. Must be positive. |
| `storageArchive.kopia.extraArgs` | []string | `[]` | | Additional Kopia arguments (entries must be non-empty). |
| `storageArchive.kopia.extraEnvs` | []EnvVar | `[]` | | Additional Kopia environment variables (each requires a `name`). |

### `storageArchive.volumeSnapshot` {#storagearchive-volumesnapshot}

Active when `format` is `volume-snapshot` or a Workspace specifies `spec.storage.archive.volumeSnapshot` (per-Workspace fields override these defaults).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `storageArchive.volumeSnapshot.snapshotClassName` | string | `""` | VolumeSnapshotClass for home snapshots (empty uses cluster default). |
| `storageArchive.volumeSnapshot.keepLatest` | int | `2` | Ready snapshots retained per Workspace after each archive (`1` to `10`). |
| `storageArchive.volumeSnapshot.restoreStorageClassName` | string | `""` | StorageClass applied only to home PVCs restored from snapshots; fresh homes keep their normal StorageClass. |
| `storageArchive.volumeSnapshot.fallbackStorageClassName` | string | `""` | StorageClass retried if snapshot-backed PVC provisioning fails (`ProvisioningFailed`). |

### Secret archive settings {#secret-archive-settings}

Environment-only (never placed in `rc-manager-config`): `RC_ARCHIVE_REPO_PASSWORD_SECRET`, `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, and `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`. Inject from a Kubernetes <KubernetesSecret />.

## `gpu` {#gpu}

Controls how `Workspace.spec.gpu` maps to Pod resources.

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `gpu.mode` | string | `Extended` | None | `Extended` (device-plugin extended resources in requests/limits) or `DRA` (Workspace-owned `resource.k8s.io/v1` `ResourceClaimTemplate`). |
| `gpu.resource` | string | `nvidia.com/gpu` | `--gpu-resource` | Extended resource for `spec.gpu.count` in `Extended` mode. |
| `gpu.memoryResource` | string | `nvidia.com/gpumem` | `--gpu-memory-resource` | Extended resource for `spec.gpu.memory` (whole MiB, rounded up) in `Extended` mode. |
| `gpu.coresResource` | string | `nvidia.com/gpucores` | `--gpu-cores-resource` | Extended resource for `spec.gpu.cores` (percent) in `Extended` mode. |
| `gpu.dra.deviceClassName` | string | `""` | None | Default <KubernetesDRA /> DeviceClass when `spec.gpu.deviceClassName` is omitted; required when `mode` is `DRA`. |
| `gpu.dra.driverType` | string | `HostDevice` | None | `HostDevice` (host device nodes: `runc`, <TechSysbox />, <TechGvisor />) or `VFIO` (PCIe passthrough: <TechKata>Kata</TechKata>). Determines the required GPU capability in <RcRuntimeDefinition />. |
| `gpu.dra.memoryCapacityKey` | string | `memory` | None | DRA capacity key populated from `spec.gpu.memory`. |
| `gpu.dra.coresCapacityKey` | string | `cores` | None | DRA capacity key populated from `spec.gpu.cores`. |

## `dataPlane` {#dataplane}

SPIFFE identity settings for Workspace <RcDatad /> servers ([Data Plane Gateway & mTLS](../guide/operate/security/sandbox-gateway.md)).

| Field | Type | Default | Flag / env | Description |
| --- | --- | --- | --- | --- |
| `dataPlane.gatewaySPIFFEID` | string | `""` | `--data-plane-gateway-spiffe-id` | SPIFFE ID of the <RcSandboxGateway />. Workspace datad servers accept mTLS only from this ID; Workspaces with `spec.dataPlane.enabled: true` fail while empty. |
| `dataPlane.spiffeSocketDir` | string | `/spiffe-workload-api` when empty | `--data-plane-spiffe-socket-dir` | Mount path in Workspace Pods for the SPIFFE volume (Workload API socket directory in `CSI` mode, credential directory in `PodCertificate` mode). |
| `dataPlane.podCertificateSigner` | string | `""` | `--data-plane-pod-certificate-signer` | Kubernetes `PodCertificateRequest` signer (e.g., `spiffe.io/spire`). When set, Pods use projected Pod certificates (`PodCertificate` mode) instead of the `csi.spiffe.io` socket (`CSI` mode). Kata supports only `PodCertificate`. |

## `defaults` {#defaults}

Fallback values applied when a Workspace or WorkspaceEnvironment omits fields, plus ordered conditional rules (all matching rules apply in list order; no CLI flags).

### `defaults.workspace` {#defaults-workspace}

| Field | Type | Description |
| --- | --- | --- |
| `defaults.workspace.image` | string | Default Linux runner image (overrides `runtime.runnerImage`). |
| `defaults.workspace.runtimeClassName` | string | Default Linux RuntimeClass. |
| `defaults.workspace.tolerations` | array | Kubernetes tolerations to add before the Workspace's own tolerations. A matching rule can replace the list or clear it with `[]`. |
| `defaults.workspace.automountServiceAccountToken` | bool | Default <KubernetesServiceAccount /> token automount. Applies to Linux and native Windows Workspaces; Darwin and Hyper-V VMs stay `false` unless explicitly set on the Workspace. |
| `defaults.workspace.storage.storageClassName` | string | Default home StorageClass. |
| `defaults.workspace.storage.volumeMode` | string | `Filesystem` or `Block`. |
| `defaults.workspace.docker.enabled` | bool | Enable Docker by default on Linux Workspaces (requires `docker.runtimeClass` or `docker.allowUnsafeDefaultRuntime`). |
| `defaults.workspace.warmPoolRef.name` | string | Default <RcWorkspaceWarmPool /> to claim from. |

### `defaults.env` {#defaults-env}

| Field | Type | Description |
| --- | --- | --- |
| `defaults.env.storage.storageClassName` | string | Default StorageClass for WorkspaceEnvironment volumes. |
| `defaults.env.storage.volumeMode` | string | `Filesystem` or `Block`. |

### `defaults.rules[]` {#defaults-rules}

The CEL string `os` is the target operating system (`linux`, `windows`, or `darwin`). It defaults to `linux`. The maps expose the same value as `workspace.os` and `env.os`.

Each entry combines the [Rule matcher](#rule-matcher) fields with a `workspace` overlay (`defaults.workspace` schema) and an `env` overlay (`defaults.env` schema).

## `rollouts` {#rollouts}

Progressive rollout flags structured as `{default, rules[]}` where the first matching rule wins (omitting `default` falls back to the base field). Each rule accepts the [Rule matcher](#rule-matcher) fields plus `value`. See [Progressive Rollouts](../configuration/rollouts.md).

| Field | Value type | Overrides | Allowed values |
| --- | --- | --- | --- |
| `rollouts.homeVolumeMode` | string | Home volume mode when omitted on Workspace | `Filesystem`, `Block` |
| `rollouts.runnerImage` | string | `runtime.runnerImage` (after defaults) | Non-blank |
| `rollouts.rcKubeImage` | string | `runtime.rcKubeImage` | Non-blank |
| `rollouts.lxcfsDir` | string | `runtime.lxcfsDir` | Empty (disables LXCFS) or absolute path |
| `rollouts.dockerDinDImage` | string | `docker.dindImage` | Non-blank |
| `rollouts.dockerStorageVolumeMode` | string | `docker.storageVolumeMode` | `filesystem`, `block` |
| `rollouts.archiveKopiaImage` | string | `storageArchive.kopia.image` | Non-blank |
| `rollouts.archiveRestoreParallel` | int | `storageArchive.restoreParallel` | Positive |
| `rollouts.archiveRestoreMode` | string | `storageArchive.restoreMode` | `pod`, `job` |
| `rollouts.archiveFormat` | string | `storageArchive.format` | `kopia`, `ext4-block`, `volume-snapshot` |
| `rollouts.archiveAfterSuspended` | duration | `storageArchive.afterSuspended` | Non-negative |
| `rollouts.features.<name>` | bool | Named feature flag | `true`, `false` (only `features.dockerLazy`, overriding `docker.lazy`, is read today) |

## Rule matcher {#rule-matcher}

Shared by `defaults.rules[]` and all rollout rules. All set fields must match (logical AND); empty fields match everything. Source: [`defaults.go`](../../../../internal/managerconfig/defaults.go), [`rollout.go`](../../../../internal/managerconfig/rollout.go), [`cel.go`](../../../../internal/managerconfig/cel.go).

| Field | Type | Description |
| --- | --- | --- |
| `name` | string | Required; unique within its list. Recorded in metrics, attributions, and the rollouts Pod annotation. |
| `matchNamespaces` | []string | Glob patterns (`path.Match`) matched against the namespace. |
| `matchRuntimeClasses` | []string | Glob patterns matched against the RuntimeClass name. |
| `matchLabels` | map[string]string | Exact label key-value pairs that must be present. |
| `matchAnnotations` | map[string]string | Exact annotation key-value pairs that must be present. |
| `when` | string | CEL boolean expression (cost limit `1000`); variables: `name`, `uid`, `os`, `runtimeClass`, `labels`, `annotations`, `hasGPU`, `hasResourceClaims`, plus maps `workspace` and `env` (including `namespace`). Compile errors reject the document. |
| `percentage` | int | `0` to `100` (omitted = all matching objects). |
| `bucketBy` | string | Stable hash key for `percentage`: `workspace.uid` (default), `workspace.name`, `namespace`, `label:<key>`, or `annotation:<key>`. Missing label/annotation falls back to UID. |

## ConfigMap flags {#configmap-flags}

| Flag | Default | Description |
| --- | --- | --- |
| `--configmap-name` | `rc-manager-config` | <KubernetesConfigMap /> name in the manager namespace (`POD_NAMESPACE`); empty disables ConfigMap loading. |
| `--configmap-key` | `config.yaml` | Data key containing the document. |
| `--configmap-required` | `false` | Fail manager startup if the ConfigMap is absent. |
