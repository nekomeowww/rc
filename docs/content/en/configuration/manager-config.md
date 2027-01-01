# rc-manager-config

`rc-manager-config` is a <KubernetesConfigMap /> in the <RcManager>manager</RcManager> <KubernetesNamespace>namespace</KubernetesNamespace> holding cluster-wide, non-secret defaults in its `config.yaml` key (`apiVersion: config.rc.ayaka.io/v1alpha1`). `rc-controller-manager` watches the ConfigMap, validates edits strictly, and reloads snapshots without restarting. For every field, type, and default, see the [field reference](../reference/manager-config.md).

Document sections:

| Section | Controls |
| --- | --- |
| `runtime` | <RcRunnerImage>Runner images</RcRunnerImage>, `rc-kube` image, <TechLXCFS />, Pod-level resources |
| `lifecycle` | Start timeouts and cleanup of <RcTemporaryWorkspace>temporary Workspaces</RcTemporaryWorkspace> |
| `docker` | <TechDocker>Docker-in-Docker</TechDocker> sidecar |
| `needy` | <RcActor>needy Actors</RcActor> (startup only) |
| `storageArchive` | Archiving suspended homes to <TechS3 /> or <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot> |
| `gpu` | Mapping `spec.gpu` to extended resources or <KubernetesDRA /> claims |
| `dataPlane` | SPIFFE identity for <RcDatad /> inside a <RcWorkspace /> |
| `defaults` | Defaults for Workspaces and <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>, with conditional rules |
| `rollouts` | Per-cohort and percentage overrides ([Progressive Rollouts](rollouts.md)) |

Out of scope for `rc-manager-config`:

- **Secrets:** No secret fields exist in the schema. Supply archive credentials (`RC_ARCHIVE_REPO_PASSWORD_SECRET`, `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`) via environment variables backed by a Kubernetes <KubernetesSecret />.
- **Runtime capabilities and scheduling:** Defined per runtime in <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>.

> [!WARNING]
> Do not enable `docker.allowUnsafeDefaultRuntime` in multi-tenant clusters. It allows a privileged Docker-in-Docker sidecar on the default <TechRunc /> runtime, sharing the host kernel ([Isolation](../guide/operate/security/isolation.md)).

## Set the document {#set-the-document}

### With Helm {#with-helm}

Place the document under `managerConfig.config` in your values file; the chart injects `apiVersion` and renders the ConfigMap ([`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)):

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
```

Apply with `helm upgrade` ([Helm Chart](helm.md#manager-configuration)).

> [!NOTE]
> Helm replaces lists rather than merging them, so lists such as `defaults.rules` or a rollout's `rules` replace the entire default list ([Write a values file](helm.md#write-a-values-file)).

### Without Helm {#without-helm}

Create and apply the ConfigMap directly (`kubectl apply -f`):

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

The <RcManager>manager</RcManager> reads `--configmap-name` (default `rc-manager-config`) and `--configmap-key` (default `config.yaml`). When `--configmap-required` is set, the manager blocks startup until the ConfigMap exists. See [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml) for a full example.

### Check that the manager accepted it {#check-that-the-manager-accepted-it}

```sh
kubectl -n rc-system get events --field-selector involvedObject.name=rc-manager-config
```

- **`ConfigReloaded`:** Document validated and active.
- **`ConfigReloadFailed` (Warning):** Document invalid; the manager keeps the previous valid snapshot and reports the offending field in the event message.

YAML decoding is strict: any unknown key (including typos) rejects the entire document rather than silently falling back to defaults.

## Which value wins {#which-value-wins}

The <RcManager>manager</RcManager> merges four sources into one snapshot (lowest to highest precedence):

1. Built-in defaults compiled into the manager.
2. `rc-manager-config` (`config.yaml`).
3. Supported `RC_ARCHIVE_*` environment variables (non-secret archive settings only).
4. Explicitly passed CLI flags.

Only flags explicitly set on the command line override lower layers; unset flags and omitted fields leave lower values intact (source: `NewStore` and `resolve` in [`store.go`](../../../../internal/managerconfig/store.go); `BuildExplicitOverlay` in [`options_config.go`](../../../../cmd/rc-manager/options_config.go)).

> [!IMPORTANT]
> The Kustomize manifest [`config/manager/manager.yaml`](../../../../config/manager/manager.yaml) passes `--runner-image`, `--windows-runner-image`, `--darwin-runner-image`, `--darwin-workspace-root`, `--lxcfs-dir`, `--rc-kube-image`, `--env-tools-image`, and the three `--gpu-*-resource` flags, which override `rc-manager-config`. Remove any flag you want controlled by the ConfigMap. The <TechHelm>Helm chart</TechHelm> does not pass them.

For per-Workspace resolution combining the manager snapshot, `defaults`, `rollouts`, <RcRuntimeDefinition />, and the Workspace spec, see [Per-Workspace precedence](README.md#which-value-wins-for-one-workspace).

## When a change takes effect {#when-a-change-takes-effect}

| Change | Effect |
| --- | --- |
| Any valid edit | Replaces the active snapshot and emits `ConfigReloaded`. New <RcWorkspace>Workspaces</RcWorkspace> and wakes read the new values. |
| Fields shaping new <KubernetesPod>Pods</KubernetesPod> (`runtime`, `docker`, `dataPlane`, `gpu`, `needy.image`, `defaults`) | Requeues Workspaces without modifying running Pods. Takes effect on each Workspace's next runtime Pod (e.g., after suspend and start). |
| Resolved <RcRunnerImage>runner image</RcRunnerImage> for a Workspace without `spec.image` | Marks the Workspace `Outdated=True` (`ImageChangePending`); applies on next start. |
| `docker.lazy`, `docker.registryMirror`, `docker.storageVolumeMode`, or `dataPlane.*` for Workspaces using <TechDocker /> or <RcDatad /> | Changes the runtime plan fingerprint. Marks the Workspace `Outdated` (`RuntimeDefinitionAdvanced`) and follows its <RcRuntimeDefinition /> `updatePolicy` (`ReplaceWhenIdle` or `Pin`). |
| `rollouts` | Re-evaluated on each Workspace's next reconcile. |
| `needy` | Rejected during live reload; previous snapshot remains active until manager restart. |

Source: `RuntimeConfigHash` in [`types.go`](../../../../internal/managerconfig/types.go), `ReloadFromYAML` in [`store.go`](../../../../internal/managerconfig/store.go), `manifestSettings` in [`internal/objects/workspaces/runtime_definition.go`](../../../../internal/objects/workspaces/runtime_definition.go), and `Outdated` reasons in [`workspace_types.go`](../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go).

### Change `needy` settings {#change-needy-settings}

`needy` is read at manager startup only:

1. Drain active <RcActor>Actors</RcActor>.
2. Update `needy` in `rc-manager-config`.
3. Restart the manager: `kubectl -n rc-system rollout restart deployment/rc-controller-manager`.
4. Restart executor Workspaces.

Edits to other sections continue to hot-reload as long as `needy` is unchanged.

## Common tasks {#common-tasks}

### Pin the runner images to a release {#pin-the-runner-images-to-a-release}

```yaml
runtime:
  runnerImage: ghcr.io/nekomeowww/rc/runner:<version>
  rcKubeImage: ghcr.io/nekomeowww/rc/rc-kube:<version>
  envToolsImage: ghcr.io/nekomeowww/rc/env-tools:<version>
```

The <TechHelm>Helm chart</TechHelm> populates these with the chart version by default.

### Enable Docker-in-Docker safely {#enable-docker-in-docker-safely}

Route <TechDocker /> <RcWorkspace>Workspaces</RcWorkspace> to a VM-isolated runtime while keeping `allowUnsafeDefaultRuntime` off:

```yaml
docker:
  runtimeClass: kata-clh-runtime-rs
  storageClass: <block-storage-class>
  storageVolumeMode: block
  lazy: true
defaults:
  workspace:
    docker:
      enabled: true
```

Workspaces that enable Docker without specifying `spec.runtimeClassName` inherit `docker.runtimeClass`. See [Docker (DinD)](../guide/deploy/features/docker.md#turn-on-docker-for-the-cluster) and [Choose a Runtime](../guide/deploy/runtimes/README.md).

### Set default storage, with an override per runtime {#set-default-storage-with-an-override-per-runtime}

```yaml
defaults:
  workspace:
    storage:
      storageClassName: <storage-class>
      volumeMode: Filesystem
  env:
    storage:
      storageClassName: <storage-class>
  rules:
    - name: kata-block-defaults
      matchRuntimeClasses: ["kata-*"]
      workspace:
        storage:
          volumeMode: Block
```

All matching rules apply in list order; later rules override earlier ones.

### Select Windows storage and tolerations by OS

Use `os` to select a different home volume and tolerate the Windows node taint.
Set the following fields under `managerConfig.config` in Helm values. Replace the
image and class names with those for your cluster.

```yaml
runtime:
  windowsRunnerImage: registry.example.com/runner:windows
defaults:
  workspace:
    runtimeClassName: kata
    storage:
      storageClassName: block-sc
      volumeMode: Block
  rules:
    - name: windows
      when: 'os == "windows"'
      workspace:
        storage:
          storageClassName: windows-smb
          volumeMode: Filesystem
        tolerations:
          - key: os
            operator: Equal
            value: windows
            effect: NoSchedule
```

Run `rcctl workspace create example --os windows`. A Workspace with no OS
uses Linux. The same CEL variable selects `env` defaults from a
WorkspaceEnvironment's own OS.

A rule that sets `tolerations` replaces the previous default list. Use `[]`
to clear it. The manager adds the Workspace's own tolerations after the
defaults and keeps the first copy of each duplicate.

For a blank Workspace submitted without `spec.storage`, the manager requests
a 20Gi home if it selects a default StorageClass. Without a default class,
supply `spec.storage`. This also applies to existing blank Workspaces that
were waiting for storage.

### Turn on S3 archiving {#turn-on-s3-archiving}

```yaml
storageArchive:
  clusterName: example-cluster
  bucket: example-workspace-archives
  region: us-east-1
  accessRoleARN: arn:aws:iam::123456789012:role/example-archive
  afterSuspended: 24h
  format: kopia
```

Provide the Kopia repository password to the <RcManager>manager</RcManager> via `RC_ARCHIVE_REPO_PASSWORD_SECRET` from a <KubernetesSecret /> (`extraEnvFrom` in <TechHelm />). See [Storage & S3 Archival](../guide/operate/storage-archive.md).

### Use DRA for GPUs {#use-dra-for-gpus}

```yaml
gpu:
  mode: DRA
  dra:
    deviceClassName: gpu.example.com
    driverType: HostDevice
```

`driverType: VFIO` requires a runtime advertising GPU capability `vfio` (such as <TechKata>Kata</TechKata>). See [GPUs](../guide/deploy/features/gpu.md#dra-claims) and [RuntimeDefinitions](runtime-definitions.md#capabilities).

### Give Workspaces a datad identity {#give-workspaces-a-data-plane-identity}

```yaml
dataPlane:
  gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
  podCertificateSigner: spiffe.io/spire
```

Omit `podCertificateSigner` to use the `csi.spiffe.io` Workload API socket instead ([Sandbox Gateway & mTLS](../guide/operate/security/sandbox-gateway.md)).

## Inspect a decision {#inspect-a-decision}

- **Pod annotation:** Read `workspaces.rc.ayaka.io/rollouts` on the runtime <KubernetesPod /> for matched rollout rules and `defaults.rules` ([Progressive Rollouts](rollouts.md#inspect-decisions)).
- **Workspace status:** Read `status.runtime` on the <RcWorkspace /> for the applied <RcRuntimeDefinition /> and enabled Features.
- **Cluster audit:** Run `rcctl doctor` to validate `rc-manager-config` and RuntimeDefinitions ([Doctor](../guide/operate/doctor.md)).

In <TechGo />, read a single snapshot per evaluation:

```go
snapshot := store.Current()
inputs := snapshot.Sources("runtime.runnerImage")
target := snapshot.Resolved().ForWorkspace(workspace)
image := target.RunnerImage()
winner := image.Source()
assignments := image.Attributions()
```

- `inputs` lists which manager layers supplied the field.
- `assignments` lists eligible sources from low to high (including rollout rule names and buckets) without re-evaluating CEL.
- For individual default rules, call `DefaultsConfig.ResolveWorkspaceLayers` or `ResolveEnvLayers` in [`defaults.go`](../../../../internal/managerconfig/defaults.go).

## See also {#see-also}

- [rc-manager-config fields](../reference/manager-config.md): every field, type, default, flag, and environment variable.
- [Configuration](README.md): all configuration layers and per-Workspace precedence.
- [Progressive Rollouts](rollouts.md): `rollouts` and `defaults.rules`.
- [Manager ConfigMap hot reload design](../../../design/manager-configmap-hot-reload.md)
