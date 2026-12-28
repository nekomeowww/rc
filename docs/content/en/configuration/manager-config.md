# rc-manager-config

This page explains how to set, change, and check `rc-manager-config`, the cluster-wide configuration document of the rc <RcManager>manager</RcManager>. Every field, with its type and default, is in the [field reference](../reference/manager-config.md).

`rc-manager-config` is a ConfigMap in the manager <KubernetesNamespace>namespace</KubernetesNamespace>. Its `config.yaml` key holds one YAML document with `apiVersion: config.rc.ayaka.io/v1alpha1`. The manager (`rc-controller-manager`) watches the ConfigMap, validates the document, and reloads it without a restart.

The document holds non-secret, cluster-wide defaults:

| Section | What it controls |
| --- | --- |
| `runtime` | <RcRunnerImage>Runner images</RcRunnerImage>, the `rc-kube` image, <TechLXCFS />, Pod-level resources |
| `lifecycle` | Start timeouts and cleanup of <RcTemporaryWorkspace>temporary Workspaces</RcTemporaryWorkspace> |
| `docker` | The <TechDocker>Docker-in-Docker</TechDocker> sidecar |
| `needy` | <RcActor>needy Actors</RcActor> (startup only) |
| `storageArchive` | Archiving suspended homes to <TechS3 /> or <KubernetesVolumeSnapshot>VolumeSnapshots</KubernetesVolumeSnapshot> |
| `gpu` | How `spec.gpu` becomes extended resources or <KubernetesDRA /> claims |
| `dataPlane` | The SPIFFE identity of <RcDatad /> in a <RcWorkspace /> |
| `defaults` | Defaults for Workspaces and <RcWorkspaceEnvironment>WorkspaceEnvironments</RcWorkspaceEnvironment>, with conditional rules |
| `rollouts` | Per-cohort and percentage values for some fields ([Progressive Rollouts](rollouts.md)) |

What the document does not hold:

- **Secrets.** The schema has no field for them. Pass archive credentials (`RC_ARCHIVE_REPO_PASSWORD_SECRET`, `RC_ARCHIVE_STATIC_ACCESS_KEY_ID`, `RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`) as environment variables from a Kubernetes <KubernetesSecret />.
- **Runtime capabilities and placement.** These live in <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>.

> [!WARNING]
> Do not enable `docker.allowUnsafeDefaultRuntime` in a multi-tenant cluster. It allows a privileged Docker-in-Docker sidecar on the default `runc` runtime, which shares the host kernel. See [Isolation](../guide/operate/security/isolation.md).

## Set the document

### With Helm

Put the document under `managerConfig.config` in your values file. The chart adds `apiVersion` and renders the ConfigMap ([`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)).

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
```

Then run `helm upgrade`. See [Helm Chart](helm.md#manager-configuration).

> [!NOTE]
> Helm replaces lists instead of merging them, so a list such as `defaults.rules` or a rollout's `rules` replaces the whole list from the chart defaults. See [Write a values file](helm.md#write-a-values-file).

### Without Helm

Create the ConfigMap yourself:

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

Apply it with `kubectl apply -f`. The <RcManager>manager</RcManager> reads the ConfigMap named by `--configmap-name` (default `rc-manager-config`) and the key named by `--configmap-key` (default `config.yaml`). With `--configmap-required`, the manager does not start until the ConfigMap exists. A full example is in [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml).

### Check that the manager accepted it

```sh
kubectl -n rc-system get events --field-selector involvedObject.name=rc-manager-config
```

- `ConfigReloaded`: the manager validated the whole document and uses it now.
- `ConfigReloadFailed` (Warning): the document is invalid. The manager keeps the previous valid snapshot. The event message names the field.

Decoding is strict. An unknown key, such as a typo, fails the whole document, so a typo cannot fall back to a default without notice.

## Which value wins

The manager merges four sources into one snapshot, from lowest to highest precedence:

1. Built-in defaults compiled into the <RcManager>manager</RcManager>.
2. This document.
3. Supported `RC_ARCHIVE_*` environment variables (non-secret archive settings only).
4. Command line flags that are set on the manager.

A flag counts only when it appears on the command line. A flag left at its default does not override the document. A higher layer that omits a field leaves the lower value in place. Source: `NewStore` and `resolve` in [`store.go`](../../../../internal/managerconfig/store.go), and `BuildExplicitOverlay` in [`options_config.go`](../../../../cmd/rc-manager/options_config.go).

> [!IMPORTANT]
> The Kustomize manifest [`config/manager/manager.yaml`](../../../../config/manager/manager.yaml) passes `--runner-image`, `--windows-runner-image`, `--darwin-runner-image`, `--darwin-workspace-root`, `--lxcfs-dir`, `--rc-kube-image`, `--env-tools-image`, and the three `--gpu-*-resource` flags. Those flags win over this document. Remove a flag if you want the document to control the same field. The <TechHelm>Helm chart</TechHelm> does not pass them.

For each <RcWorkspace />, the controller then combines the snapshot with `defaults`, `rollouts`, the <RcRuntimeDefinition />, and the Workspace spec. [Which value wins for one Workspace](README.md#which-value-wins-for-one-workspace) gives the order for each value.

## When a change takes effect

| Change | Effect |
| --- | --- |
| Any valid edit | Replaces the snapshot and emits `ConfigReloaded`. New <RcWorkspace>Workspaces</RcWorkspace> and wakes use the new values. |
| Fields that shape new <KubernetesPod>Pods</KubernetesPod> (`runtime`, `docker`, `dataPlane`, `gpu`, `needy.image`, `defaults`) | The <RcManager>manager</RcManager> requeues the Workspaces. A running Pod is not changed. The new values apply to the next runtime Pod of each Workspace, for example after a suspend and start. |
| The <RcRunnerImage>runner image</RcRunnerImage> a Workspace without `spec.image` would get | The Workspace reports `Outdated=True` with reason `ImageChangePending` and moves to the new image at its next start. |
| `docker.lazy`, `docker.registryMirror`, `docker.storageVolumeMode`, or `dataPlane.*`, for a Workspace that uses <TechDocker /> or <RcDatad /> | These values are part of the runtime plan fingerprint. The Workspace becomes `Outdated` with reason `RuntimeDefinitionAdvanced` and follows the `updatePolicy` of its <RcRuntimeDefinition />: replaced when idle, or kept (`Pin`). |
| `rollouts` | Evaluated again for each Workspace on its next reconcile. |
| `needy` | Rejected while the manager runs. The previous snapshot stays active. Restart the manager to change `needy`. |

Source: `RuntimeConfigHash` in [`types.go`](../../../../internal/managerconfig/types.go), `ReloadFromYAML` in [`store.go`](../../../../internal/managerconfig/store.go), `manifestSettings` in [`internal/objects/workspaces/runtime_definition.go`](../../../../internal/objects/workspaces/runtime_definition.go), and the Outdated reasons in [`workspace_types.go`](../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go).

### Change `needy` settings

`needy` applies at manager startup only:

1. Drain active <RcActor>Actors</RcActor>.
2. Change `needy` in the document.
3. Restart the manager: `kubectl -n rc-system rollout restart deployment/rc-controller-manager`.
4. Restart executor Workspaces.

Other sections still hot reload, as long as the edit leaves `needy` unchanged.

## Common tasks

### Pin the runner images to a release

```yaml
runtime:
  runnerImage: ghcr.io/nekomeowww/rc/runner:<version>
  rcKubeImage: ghcr.io/nekomeowww/rc/rc-kube:<version>
  envToolsImage: ghcr.io/nekomeowww/rc/env-tools:<version>
```

The Helm chart already sets these to the chart version.

### Enable Docker-in-Docker safely

Route <TechDocker /> <RcWorkspace>Workspaces</RcWorkspace> to a VM-isolated runtime, and keep the unsafe gate off:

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

A Workspace that enables Docker and sets no `spec.runtimeClassName` gets `docker.runtimeClass`. [Docker (DinD)](../guide/deploy/features/docker.md#turn-on-docker-for-the-cluster) explains every `docker` field, and [Choose a Runtime](../guide/deploy/runtimes/README.md) compares the runtimes.

### Set default storage, with an override per runtime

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

Every matching rule applies, in list order. A later rule can override an earlier one.

### Turn on S3 archiving

```yaml
storageArchive:
  clusterName: example-cluster
  bucket: example-workspace-archives
  region: us-east-1
  accessRoleARN: arn:aws:iam::123456789012:role/example-archive
  afterSuspended: 24h
  format: kopia
```

Give the <RcManager>manager</RcManager> the Kopia repository password as `RC_ARCHIVE_REPO_PASSWORD_SECRET` from a <KubernetesSecret />. With <TechHelm />, use `extraEnvFrom`. See [Storage & S3 Archival](../guide/operate/storage-archive.md).

### Use DRA for GPUs

```yaml
gpu:
  mode: DRA
  dra:
    deviceClassName: gpu.example.com
    driverType: HostDevice
```

`driverType: VFIO` needs a runtime whose GPU capability is `vfio`, such as <TechKata>Kata</TechKata>. See [GPUs](../guide/deploy/features/gpu.md#dra-claims) and [RuntimeDefinitions](runtime-definitions.md#capabilities).

### Give Workspaces a datad identity {#give-workspaces-a-data-plane-identity}

```yaml
dataPlane:
  gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
  podCertificateSigner: spiffe.io/spire
```

Leave `podCertificateSigner` empty to use the `csi.spiffe.io` socket instead. See [Sandbox Gateway & mTLS](../guide/operate/security/sandbox-gateway.md).

## Inspect a decision

To see what a <RcWorkspace /> got and why:

- Read `workspaces.rc.ayaka.io/rollouts` on its runtime <KubernetesPod />. It lists the rollout rules and `defaults.rules` that matched. See [Progressive Rollouts](rollouts.md#inspect-decisions).
- Read `status.runtime` on the Workspace for the applied <RcRuntimeDefinition /> and the enabled Features.
- Run `rcctl doctor` to audit the <RcManager>manager</RcManager> config and RuntimeDefinitions. See [Doctor](../guide/operate/doctor.md).

In <TechGo />, read one snapshot for the whole evaluation:

```go
snapshot := store.Current()
inputs := snapshot.Sources("runtime.runnerImage")
target := snapshot.Resolved().ForWorkspace(workspace)
image := target.RunnerImage()
winner := image.Source()
assignments := image.Attributions()
```

`inputs` lists the manager layers that supplied the field. `assignments` lists the eligible sources from low to high, including rollout rule names and buckets. Reading the list does not evaluate CEL again. To inspect single default rules, use `DefaultsConfig.ResolveWorkspaceLayers` or `ResolveEnvLayers` in [`defaults.go`](../../../../internal/managerconfig/defaults.go).

## See also

- [rc-manager-config fields](../reference/manager-config.md): every field, type, default, flag, and environment variable.
- [Configuration](README.md): all configuration layers, and which value wins for one Workspace.
- [Progressive Rollouts](rollouts.md): `rollouts` and `defaults.rules`.
- [Manager ConfigMap hot reload design](../../../design/manager-configmap-hot-reload.md)
