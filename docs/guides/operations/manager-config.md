# `rc-manager-config` Reference (`config.rc.ayaka.io/v1alpha1`)

`rc-controller-manager` watches a `ConfigMap` in `POD_NAMESPACE` (default name `rc-manager-config`, key `config.yaml`, configurable via `--configmap-name` / `--configmap-key`) and hot-reloads changes without restarting the controller.

> [!IMPORTANT]
> - **Precedence**: `built-in defaults < rc-manager-config < supported archive environment variables < explicit CLI flags`. Remove overlapping CLI flags from the controller Deployment when managing settings via `rc-manager-config`.
> - **Strict decoding**: Unknown YAML keys are rejected so typos cannot silently fall back to defaults. Failed reloads keep the previous valid snapshot and emit a `ConfigReloadFailed` Warning event on the ConfigMap; successful reloads emit `ConfigReloaded`.
> - **Non-disruptive updates**: Changes to fields that affect newly created Pods update `RuntimeConfigHash` and mark existing running Workspaces `Outdated=True` without evicting them.

> [!WARNING]
> - **No secrets in ConfigMap**: Never store credentials (such as `RC_ARCHIVE_REPO_PASSWORD_SECRET`, `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, or `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`) in `rc-manager-config`; inject them via Kubernetes Secrets and environment variables.
> - **Multi-tenant Docker safety**: Do not enable `docker.allowUnsafeDefaultRuntime` in multi-tenant clusters; it permits privileged Docker-in-Docker on the default `runc` runtime when `docker.runtimeClass` is empty.

### Minimal Quick-Start `ConfigMap`

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: rc-manager-config
  namespace: rc-system
data:
  config.yaml: |
    apiVersion: config.rc.ayaka.io/v1alpha1
    runtime:
      podLevelResources: true
```

See [`config/manager/manager_config.example.yaml`](../../../config/manager/manager_config.example.yaml) for a complete, validated YAML example.

---

## Which value wins?

Read each row from lowest to highest precedence. A layer that omits a leaf leaves the previous assignment in place. For example, overriding capacity on a Device keeps the storage class from its DeviceDefinition.

| Field | Order | Evidence |
| --- | --- | --- |
| Manager input | Built-in → ConfigMap → supported archive environment variable → explicitly supplied flag | [Store tests](../../../internal/managerconfig/store_test.go) |
| Repository and Worktree runner | Manager runtime image at startup. Restart the manager to pick up changes. | [Controller registration](../../../cmd/rc-manager/main.go) |
| Linux Workspace and WorkspaceWarmPool runner | Runtime image → Workspace defaults → matching conditional defaults in declaration order → rollout default → first matching rollout rule → explicit image | [Target tests](../../../internal/managerconfig/resolved_test.go) |
| Workspace home volume mode | Filesystem → Workspace defaults and matching rules → rollout → explicit request | [Volume planning tests](../../../internal/controllers/workspaces/runtime_definition_test.go) |
| Workspace ServiceAccount token automount | Runtime default (`true` on Linux/Windows, `false` on Darwin/Hyper-V VM) → Workspace defaults and matching rules (Linux and native Windows only) → explicit `spec.automountServiceAccountToken` | [Target tests](../../../internal/managerconfig/resolved_test.go) |
| WorkspaceEnvironment storage | Environment defaults → matching Environment rules → explicit storage fields | [Default rules](../../../internal/managerconfig/defaults_test.go) |
| Device and DeviceWarmPool storage | Built-in capacity of 10Gi → DeviceDefinition defaults → supported request fields | [Device resolution](../../../internal/managerconfig/device.go) and [tests](../../../internal/controllers/devices/config_test.go) |
| Device Pod requirements | DeviceDefinition Pod defaults → Device Pod override, joined with the one RuntimeDefinition that applies over its RuntimeClass preset; a field set differently on both sides is a conflict | [Device runtime goldens](../../../internal/objects/devices/testdata/runtime/) |

For Workspace placement, conditional defaults see the initial runtime class. Rollouts and RuntimeDefinitions see the class after conditional defaults. Each warm pool matches using its own metadata. Windows and Darwin targets use their platform image settings and skip Linux placement defaults.

Existing PVCs and clone sources constrain the planned mode. A conflicting explicit request can fail planning even if it wins selection. For warm adoption, the controller checks compatibility with the requested runtime. After upgrading, allow capacity for replacement of idle Pods with old fingerprints. [Workspace adoption tests](../../../internal/controllers/workspaces/warmpool_claim_test.go) cover changes in placement and the injected image.

### Inspecting a decision in Go

Use one snapshot for the entire evaluation. The following calls read its manager inputs and the selected target's decisions.

```go
snapshot := store.Current()
inputs := snapshot.Sources("runtime.runnerImage")
target := snapshot.Resolved().ForWorkspace(workspace)
image := target.RunnerImage()
winner := image.Source()
assignments := image.Attributions()
```

`inputs` lists the manager layers that supplied the leaf. `assignments` lists eligible field sources from low to high, including rollout rule names and buckets. The last matching rollout in this list has the highest precedence because rollout rules use first-match order. Reading the list never evaluates CEL again. Conditional defaults are merged before rollout selection. Use [ResolveWorkspaceLayers or ResolveEnvLayers](../../../internal/managerconfig/defaults.go) when inspecting those individual rules during evaluation.

The v1alpha1 manager overlay treats an empty string as omitted. Optional pointer fields preserve explicit zero and false. An explicitly empty rollout value for `lxcfsDir` disables the mount. The Go [patch API](../../../pkg/cfval/resolve.go) also supports clearing a leaf. This does not add a YAML `clear` key to v1alpha1.

---

## `runtime`

<details>
<summary><code>runtime</code> fields (8)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `runnerImage` | `string` | `ghcr.io/nekomeowww/rc/runner:latest` | Default Linux Workspace runner image when `Workspace.spec.image` is empty. |
| `windowsRunnerImage` | `string` | `""` | Default Windows Workspace runner image. |
| `darwinRunnerImage` | `string` | `""` | Default macOS (`darwin`) Workspace runner image. |
| `darwinWorkspaceRoot` | `string` | `""` | Absolute host root path on macOS worker nodes. |
| `lxcfsDir` | `string` | `""` | Absolute host directory serving LXCFS (for example `/var/lib/lxcfs`). Empty disables LXCFS mounts. |
| `rcKubeImage` | `string` | `ghcr.io/nekomeowww/rc/rc-kube:<version>` | Image mounted via `ImageVolume` to inject `rc-kube` and `tini` into Linux Pods. |
| `envToolsImage` | `string` | `ghcr.io/nekomeowww/rc/env-tools:<version>` | Image mounted via `ImageVolume` at `/opt/rc/env-tools` in `WorkspaceEnvironment` build Pods. |
| `podLevelResources` | `*bool` | `false` | Enables Kubernetes pod-level resource accounting (`spec.resources` on Workspace Pods). Recommended on Kata CLH clusters. |

</details>

## `lifecycle`

<details>
<summary><code>lifecycle</code> fields (3)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `workspaceStartTimeout` | `duration` | `1h` | Minimum idle grace period before a starting Workspace becomes Ready. |
| `temporaryWorkspaceStartTimeout` | `duration` | `15m` | Maximum time a temporary Workspace (`rcctl run`) may remain without executions before cleanup. |
| `temporaryWorkspaceCleanupDelay` | `duration` | `5m` | Post-completion grace period before a temporary Workspace is deleted. |

</details>

## `docker`

<details>
<summary><code>docker</code> fields (8)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `runtimeClass` | `string` | `""` | `RuntimeClassName` required when Docker-in-Docker (`spec.docker.enabled: true`) is enabled (for example `kata-clh-runtime-rs`). |
| `allowUnsafeDefaultRuntime` | `*bool` | `false` | Permits privileged DinD on the default `runc` runtime when `runtimeClass` is empty. Do not enable in multi-tenant clusters. |
| `dindImage` | `string` | `docker:28-dind` | Docker-in-Docker sidecar image. |
| `storageClass` | `string` | `""` | StorageClass for the ephemeral DinD `/var/lib/docker` PVC (falls back to Workspace home StorageClass when empty). |
| `storageVolumeMode` | `string` | `filesystem` | Volume mode for Docker PVC: `filesystem` or `block` (recommended for Kata `virtio-blk`). |
| `defaultStorage` | `quantity` | `20Gi` | Default size of the Docker PVC. |
| `registryMirror` | `string` | `""` | Pull-through registry mirror URL passed to `dockerd`. |
| `lazy` | `*bool` | `false` | Delays `dockerd` startup until the first Docker socket access inside the Workspace, saving memory and boot time. |

</details>

`docker.nodeSelector` and `docker.tolerations` are removed. Express Docker placement as a `RuntimeDefinition` that matches the Docker runtime build. `rcctl doctor` reports a manager config that still sets them.

## `needy`

Needy settings are shared by Workspace, Actor, and namespace controllers.
They take effect at manager startup. Changing any `needy` setting through
ConfigMap reload requires a manager restart; the rejected reload preserves
the entire previous snapshot. Other settings can reload while needy settings
remain unchanged. Drain active Actors before changing needy versions, and
restart executor Workspaces afterward. See [ADR 0013](../../adr/0013-needy-actors.md#configuration).

<details>
<summary><code>needy</code> fields (10)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `image` | `string` | `""` | Container image for Needy executor Workspaces and Actors. |
| `kvmGroup` | `*int64` | `0` | Supplemental group owning `/dev/kvm` on KVM nodes. |
| `controllerNamespace` | `string` | `POD_NAMESPACE` | Manager namespace admitted by needy NetworkPolicies; explicit flags/startup identity override it. |
| `kvmResource` | `string` | `""` | Extended resource name for `/dev/kvm` device plugin (if used). |
| `kvmNodeSelector` | `map[string]string` | `{}` | Node selector for KVM-backed Needy Pods. |
| `kvmTolerations` | `[]Toleration` | `[]` | Tolerations for KVM-backed Needy Pods. |
| `daemonKvm` | `*bool` | `false` | Enables KVM acceleration on Needy daemons. |
| `daemonStorageClass` | `string` | `""` | StorageClass for Needy daemon volumes. |
| `gatewayBlockCIDRs` | `[]string` | `["10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"]` | CIDR ranges blocked from Needy gateway egress. |
| `networkPolicies` | `*bool` | `false` | Enables controller-managed NetworkPolicies for Needy Pods. |

</details>

## `storageArchive`

Configures S3/object-store archiving of suspended Workspace home PVCs (so node-local TopoLVM volumes can be released while suspended and restored on wake).[^kopia-deprecated]

<details>
<summary><code>storageArchive</code> fields (20)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `clusterName` | `string` | `""` | Cluster identifier used in S3 object key prefixes. |
| `bucket` | `string` | `""` | S3 bucket name for home volume archives. |
| `region` | `string` | `""` | AWS region for the archive bucket. |
| `endpoint` | `string` | `""` | Custom S3-compatible endpoint URL (optional; leave empty for AWS S3). |
| `disableTLS` | `*bool` | `false` | Disables TLS for local/dev S3-compatible endpoints. |
| `accessRoleARN` | `string` | `""` | AWS IAM Role ARN assumed via STS to mint per-Workspace prefix-scoped credentials. |
| `afterSuspended` | `duration` | `1h` (runtime default when archiving enabled) | Delay after a Workspace suspends before archiving its home PVC. |
| `sessionDuration` | `duration` | `1h` | AWS STS `AssumeRole` session lifetime (`15m` to `12h`, whole seconds). |
| `format` | `string` | `kopia` | Archive format: `kopia` (file-level incremental) or `ext4-block` (`partclone.ext4` + `zstd` for raw `Block` PVCs). |
| `restoreMode` | `string` | `pod` | Where home restore runs on wake: `pod` (initContainer on the waking runtime Pod) or `job` (standalone native `runc` `batch/v1` Job before Pod creation). |
| `restoreParallel` | `*int` | `8` | Parallelism passed to Kopia restore. |
| `blockArchiveImage` | `string` | `ghcr.io/nekomeowww/rc/block-archive:<version>` | Image used for `ext4-block` archive and restore Jobs. |
| `holdImage` | `string` | `registry.k8s.io/pause:3.10` | Lightweight pause image used to hold node-local PVCs while archive Jobs run. |
| `kopia.image` | `string` | `kopia/kopia:0.22.3` | Kopia image for file-level archive/restore. |
| `kopia.resources` | `ResourceRequirements` | req `100m`/`256Mi`, lim `2`/`2Gi` | CPU/memory requests and limits for Kopia archive/restore containers. |
| `kopia.contentCacheMB` | `*int` | `64` | Kopia content cache limit in MiB. |
| `kopia.metadataCacheMB` | `*int` | `128` | Kopia metadata cache limit in MiB. |
| `kopia.tmpfsSize` | `quantity` | `1Gi` | Size limit of the tmpfs `emptyDir` mounted for Kopia cache/temp files. |
| `kopia.extraArgs` | `[]string` | `[]` | Extra CLI arguments appended to Kopia commands. |
| `kopia.extraEnvs` | `[]EnvVar` | `[]` | Extra environment variables injected into Kopia containers. |

</details>

## `gpu`

<details>
<summary><code>gpu</code> fields (8)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `mode` | `string` | `Extended` | GPU allocation mode: `Extended` (device plugin requests/limits) or `DRA` (Workspace-owned `resource.k8s.io/v1` `ResourceClaimTemplate`, with automatic CNCF CDI spec propagation for nested DinD when `docker.lazy: true`). |
| `resource` | `string` | `nvidia.com/gpu` | Extended resource name for `spec.gpu.count` (used in `Extended` mode). |
| `memoryResource` | `string` | `nvidia.com/gpumem` | Extended resource name for `spec.gpu.memory` in MiB, rounded up (used in `Extended` mode). |
| `coresResource` | `string` | `nvidia.com/gpucores` | Extended resource name for `spec.gpu.cores` percentage (used in `Extended` mode). |
| `dra.deviceClassName` | `string` | `""` | Default Kubernetes DRA `DeviceClass` name used when `mode: DRA` and `Workspace.spec.gpu.deviceClassName` is unset (required in `DRA` mode). |
| `dra.driverType` | `string` | `HostDevice` | DRA GPU passthrough driver family: `HostDevice` (runc, Sysbox, gVisor nvproxy) or `VFIO` (Kata microVMs). Checked against the effective `RuntimeDefinition` GPU capability. |
| `dra.memoryCapacityKey` | `string` | `memory` | DRA `CapacityRequirements` key populated from `Workspace.spec.gpu.memory`. |
| `dra.coresCapacityKey` | `string` | `cores` | DRA `CapacityRequirements` key populated from `Workspace.spec.gpu.cores`. |

</details>

## `dataPlane`

<details>
<summary><code>dataPlane</code> fields (3)</summary>

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `gatewaySPIFFEID` | `string` | `""` | SPIFFE ID of the Data Plane Gateway authorized to connect to Workspace Pods over mTLS. |
| `spiffeSocketDir` | `string` | `""` | Host/CSI SPIFFE workload API socket directory when using `csi.spiffe.io` (non-Kata runtimes). |
| `podCertificateSigner` | `string` | `""` | Kubernetes `PodCertificateRequest` signer name (for example `spiffe.io/spire`). Required for Kata microVMs + Data Plane mTLS. |

</details>

## `defaults`

Declares resource-shaped cluster defaults applied when fields are omitted on a `Workspace` or `WorkspaceEnvironment`, plus ordered conditional `rules` that overlay defaults for matching cohorts:

- `defaults.workspace`: `image`, `runtimeClassName`, `automountServiceAccountToken` (applies to Linux and native Windows Workspaces; Darwin and Hyper-V VM runtimes stay `false` unless explicitly set on the Workspace), `storage.storageClassName`, `storage.volumeMode` (`Filesystem` | `Block`), `docker.enabled` (requires `docker.runtimeClass` or `docker.allowUnsafeDefaultRuntime`), `warmPoolRef.name`.
- `defaults.env`: `storage.storageClassName`, `storage.volumeMode`.
- `defaults.rules[]`: embeds the shared rule matcher (`name`, `matchNamespaces`, `matchRuntimeClasses`, `matchLabels`, `matchAnnotations`, `when`, `percentage`, `bucketBy`) plus `workspace` and/or `env` overlays. All matching rules merge in order.

## `rollouts`

Configure cohort-targeted and percentage-based progressive rollout flags (each with an optional `default` and ordered `rules[]` where the first matching rule wins) in [Progressive Rollouts](rollout.md).

## `RuntimeDefinition` CRD (`configs.rc.ayaka.io/v1alpha1`)

Cluster-wide RuntimeClass capabilities and Pod scheduling overlays live in the cluster-scoped `RuntimeDefinition` CRD rather than `rc-manager-config`, so platform operators can watch and manage per-runtime policies declaratively (or render them via `runtimeDefinitions` in the Helm chart).

- **Built-in presets**: `sysbox-*` (unprivileged DinD, `hostUsers: false`, `Filesystem` volumes, `HostDevice` GPU), `kata-*` (privileged VM DinD, `Block`+`Filesystem`, `VFIO` GPU, `PodCertificate`-only SPIFFE), `gvisor`/`runsc*` (DinD disabled, `NVProxy` GPU), and default `runc` (in-place resize, LXCFS).
- **One definition wins** ([ADR 0016](../../adr/0016-resolve-one-runtime-definition-per-workload.md)): among the accepted definitions that select a workload, only the one with the highest `spec.priority` applies, over the built-in preset of its RuntimeClass. Definitions do not stack. A tie at the highest priority fails resolution (`RuntimeResolved=False`, `RuntimeDefinitionTie`).
- **Conflicts fail**: the definition's Pod requirements join the workload's. The same `nodeSelector` key with different values, `affinity` on both sides, or different `hostUsers` fails resolution with the field path. Tolerations are joined.
- **Accepted**: the RuntimeDefinition controller validates each definition and sets `Accepted`. Only definitions accepted at their current generation are candidates; a workload lists the others that its selectors and a compiling `when` select under `status.runtime.skipped`. A `labels` or `annotations` entry requires the key to be present, even with an empty value.
- **Update policy**: `spec.updatePolicy` is `ReplaceWhenIdle` (default; the Workspace Pod is replaced when no process runs) or `Pin` (the Pod keeps running). Both make the Workspace `Outdated` with reason `RuntimeDefinitionAdvanced`.
- **Resolved Runtime**: each Workspace and Device records the applied definition (name, UID, and generation), the plan fingerprint, the enabled Features and their modes, the consulted Feature Gates, and the skipped definitions in `status.runtime`. `rcctl workspace get` and `rcctl device get` show it.
- **Before an upgrade** from a release that stacked definitions, run `rcctl doctor -A` with the new `rcctl` to find ties, conflicts, and workloads that relied on stacking. See [Doctor](../../doctor.md).
- **CEL matching**: `spec.match.when` evaluates against `name`, `uid`, `runtimeClass`, `labels`, `annotations`, `env`, `hasGPU`, `hasResourceClaims`, and `workspace` (including `workspace.namespace`).

See [`config/samples/configs_v1alpha1_runtimedefinition.yaml`](../../../config/samples/configs_v1alpha1_runtimedefinition.yaml) and [Runtime Profiles & DRA GPU Design](../../design/runtime-profiles-and-dra-gpu.md).

---

[^kopia-deprecated]: `kopia.image` and `kopia.resources` replace the deprecated top-level `storageArchive.kopiaImage` and `storageArchive.kopiaResources` fields.

**Back to**: [Operations & Custom Images](README.md) · [Composable Deployment Guides](../deployment/README.md)
