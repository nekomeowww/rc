# Helm Chart

The `charts/rc` <TechHelm /> chart installs and upgrades rc's control plane, configuration, and <KubernetesCRD>CRDs</KubernetesCRD>. Every value and default is documented in the [Helm values reference](../reference/helm-values.md) (source: [`charts/rc/values.yaml`](../../../../charts/rc/values.yaml)).

Default resources rendered by `charts/rc`:

- The <RcManager>manager</RcManager> `<release>-controller-manager` <KubernetesDeployment />, its <KubernetesServiceAccount />, and RBAC.
- The `rc-manager-config` <KubernetesConfigMap />.
- The rc CRDs.

Optional resources: <RcSandboxGateway />, <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>, SPIRE identity objects, and community subcharts (such as SPIRE or <TechKata>Kata</TechKata>). See [Components](components.md) for architecture and [Installation](../guide/deploy/installation.md) for a first-time install.

## Install and upgrade {#install-and-upgrade}

Released chart packages are published to `oci://ghcr.io/nekomeowww/rc/charts/rc` with versions matching each rc release.

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --version <version> \
  --namespace rc-system \
  --create-namespace \
  -f values.yaml
```

- **Pin `--version`:** Reuse the same command for upgrades so the release moves only when you bump the version.
- **Installing from a <TechGit /> checkout (`charts/rc`):** Released OCI packages already bundle CRDs and subchart dependencies. From source, run `make sync-helm-crds` (populates `charts/rc/files/crds/`) and, if enabling subcharts, `make sync-helm-deps` (or `helm dependency build charts/rc`).
- **Pre-upgrade check:** Read the release notes and run `rcctl doctor` ([Registries & Upgrades](../guide/operate/registries-and-upgrades.md)).

## Write a values file {#write-a-values-file}

Maintain one values file per cluster containing only overrides against chart defaults, starting from a [preset](#presets) where applicable.

```yaml
# values.yaml: one file per cluster
replicas: 2

managerConfig:
  config:
    runtime:
      podLevelResources: true
    docker:
      runtimeClass: kata-clh-runtime-rs
```

- **Maps merge; lists replace:** Any list in your values file (`managerConfig.config.defaults.rules`, `runtimeDefinitions`, `tolerations`, etc.) replaces the entire default list.
- **Values file as source of truth:** Direct edits to the <KubernetesConfigMap /> or a <RcRuntimeDefinition /> take effect immediately, but the next `helm upgrade` overwrites them.
- **Replace placeholders:** Substitute every placeholder in presets (registry, account ID, bucket, trust domain, <KubernetesStorageClass />) before installing.

Preview rendered manifests without installing:

```sh
helm template rc oci://ghcr.io/nekomeowww/rc/charts/rc --version <version> -f values.yaml
```

## The manager {#the-manager}

| Task | Values |
| --- | --- |
| Run multiple replicas | `replicas: 2` with `leaderElect: true` (default) |
| Pull from a private registry | `image.repository`, `image.tag` (empty uses chart `appVersion`), `imagePullSecrets` |
| Grant cloud IAM permissions (e.g., <TechS3 /> archiving) | `serviceAccount.annotations` |
| Inject secrets or <TechOpenTelemetry /> settings | `extraEnv`, `extraEnvFrom` |
| Override a <KubernetesConfigMap /> field via CLI flag | `extraArgs` (e.g., `["--docker-lazy=true"]`) |
| Schedule the manager | `nodeSelector`, `tolerations`, `affinity` |
| Size resources | `resources` (defaults: requests `50m`/`128Mi`, limits `500m`/`256Mi`) |

Flags passed directly by [`templates/deployment.yaml`](../../../../charts/rc/templates/deployment.yaml): `--leader-elect`, `--health-probe-bind-address`, `--metrics-bind-address` (`--metrics-secure=false` when `metrics.secure` is `false`), `--configmap-name`, `--configmap-key`, `--configmap-required` (when `managerConfig.required` is `true`), and `--needy-kvm-group` (when `needyKvmGroup` is non-zero). All other settings come from `rc-manager-config` or `extraArgs`.

Example with two replicas, a private registry, and archive credentials from a <KubernetesSecret />:

```yaml
replicas: 2
image:
  repository: registry.example.com/rc/controller
imagePullSecrets:
  - name: registry-credentials
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/example-rc-manager
extraEnvFrom:
  - secretRef:
      name: rc-archive-secrets   # holds RC_ARCHIVE_REPO_PASSWORD_SECRET
```

## Manager configuration {#manager-configuration}

The chart renders `managerConfig.config` into the <KubernetesConfigMap /> and injects `apiVersion: config.rc.ayaka.io/v1alpha1` ([`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)). See [rc-manager-config](manager-config.md) for reload behavior and the [field reference](../reference/manager-config.md) for all fields.

| Value | Default | Description |
| --- | --- | --- |
| `managerConfig.enabled` | `true` | Render the ConfigMap and pass `--configmap-name` and `--configmap-key`. |
| `managerConfig.required` | `true` | Pass `--configmap-required` so the <RcManager>manager</RcManager> fails startup if the ConfigMap is absent. |
| `managerConfig.configMapName`, `configMapKey` | `rc-manager-config`, `config.yaml` | ConfigMap name and data key. |
| `managerConfig.config` | See below | Configuration document body. |

Chart default document:

```yaml
managerConfig:
  config:
    runtime:
      runnerImage: ghcr.io/nekomeowww/rc/runner:<chart version>
      rcKubeImage: ghcr.io/nekomeowww/rc/rc-kube:<chart version>
      envToolsImage: ghcr.io/nekomeowww/rc/env-tools:<chart version>
      podLevelResources: false
    lifecycle:
      workspaceStartTimeout: 1h
      temporaryWorkspaceStartTimeout: 15m
      temporaryWorkspaceCleanupDelay: 5m
    docker:
      dindImage: docker:29-dind
      storageVolumeMode: filesystem
      defaultStorage: 20Gi
      lazy: false
    gpu:
      mode: Extended
      resource: nvidia.com/gpu
      memoryResource: nvidia.com/gpumem
      coresResource: nvidia.com/gpucores
```

> [!NOTE]
> The chart sets `docker.dindImage: docker:29-dind`, overriding the manager's built-in `docker:28-dind` because ConfigMap values win over built-in defaults. Some presets explicitly reset `docker:28-dind` ([The default `dindImage` differs by layer](../guide/deploy/features/docker.md#dind-image)).

Example configuring lazy <TechDocker /> on <TechKata>Kata</TechKata>, default storage, and <TechS3 /> archiving:

```yaml
managerConfig:
  config:
    docker:
      runtimeClass: kata-clh-runtime-rs
      storageClass: <block-storage-class>
      storageVolumeMode: block
      lazy: true
    defaults:
      workspace:
        storage:
          storageClassName: <storage-class>
    storageArchive:
      clusterName: example-cluster
      bucket: example-workspace-archives
      region: us-east-1
      accessRoleARN: arn:aws:iam::123456789012:role/example-archive
```

To stage changes for a subset of Workspaces first, add `managerConfig.config.rollouts` ([Progressive Rollouts](rollouts.md)).

## RuntimeDefinitions {#runtimedefinitions}

Each item in `runtimeDefinitions` renders as a cluster-scoped <RcRuntimeDefinition /> ([`templates/runtimedefinitions.yaml`](../../../../charts/rc/templates/runtimedefinitions.yaml)).

| Key | Required | Description |
| --- | --- | --- |
| `name` | Yes | Object name. |
| `labels`, `annotations` | No | Extra metadata; chart labels are always added. |
| `spec` | No | RuntimeDefinition spec copied verbatim ([RuntimeDefinitions](runtime-definitions.md)). |

```yaml
runtimeDefinitions:
  - name: sysbox-gpu
    spec:
      priority: 50
      match:
        runtimeClasses: ["sysbox-*"]
        when: "hasGPU || hasResourceClaims"
      pod:
        nodeSelector:
          accelerator: nvidia-gpu
```

Exactly one matching RuntimeDefinition — the highest `priority` candidate — applies per workload; ties fail resolution ([How a workload gets its RuntimeDefinition](runtime-definitions.md#how-a-workload-gets-its-runtimedefinition)).

> [!WARNING]
> The comment above `runtimeDefinitions` in `values.yaml` stating that matching definitions "apply in ascending (priority, name) order" is outdated: definitions never stack.

## Sandbox Gateway {#data-plane-gateway}

Disabled by default. Enable when <TechE2B />, <TechOpenSandbox />, or <TechSSH /> clients need network access to <RcWorkspace>Workspaces</RcWorkspace> ([Sandbox Gateway & mTLS](../guide/operate/security/sandbox-gateway.md)).

| Task | Values |
| --- | --- |
| Enable gateway | `dataPlaneGateway.enabled: true` |
| HTTP listener | `dataPlaneGateway.listen` (default `":8080"`) |
| SSH listener | `dataPlaneGateway.sshListen` (e.g., `":2222"`) |
| Unified SSH + HTTPS TLS port | `dataPlaneGateway.unifiedTlsListen` (e.g., `":443"`) plus `--ssh-tls-cert-file` and `--ssh-tls-key-file` in `extraArgs` |
| Service exposure | `dataPlaneGateway.service.type`, `service.annotations`, `service.ports.*` |
| Additional flags | `dataPlaneGateway.extraArgs` |

The gateway reuses the <RcManager>manager</RcManager> image unless `dataPlaneGateway.image.*` is set. When `dataPlaneGateway.rbac.create` is enabled, its RBAC grants read-only access to Workspaces, <KubernetesPod>Pods</KubernetesPod>, and <KubernetesSecret>Secrets</KubernetesSecret>.

### SPIFFE identity {#spiffe-identity}

`dataPlaneGateway.spiffe.mode` controls how the gateway obtains its SPIFFE identity:

| Mode | Mounted in gateway Pod | When to use |
| --- | --- | --- |
| `csi` (default) | `csi.spiffe.io` Workload API socket at `spiffe.socketDir`/`spiffe.socketFile` | SPIRE and its <KubernetesCSI>CSI driver</KubernetesCSI> run on gateway <KubernetesNode>nodes</KubernetesNode> |
| `podCertificate` | Projected Pod certificate and ClusterTrustBundle at `spiffe.socketDir` (requires `spiffe.podCertificateSigner` and `spiffe.trustDomain`) | <TechKata>Kata</TechKata> Workspaces or <Kubernetes /> Pod certificates |
| `none` | None | Credentials supplied externally |

Required configuration details:

- **Trust domain:** Replace the placeholder `dataPlaneGateway.spiffe.trustDomain` (`cluster.example.com`) with your cluster trust domain.
- **Manager trust:** Set `managerConfig.config.dataPlane.gatewaySPIFFEID` to the gateway's SPIFFE ID. With this chart's `ClusterSPIFFEID` templates ([`templates/spire-clusterspiffeids.yaml`](../../../../charts/rc/templates/spire-clusterspiffeids.yaml)), that ID is `spiffe://<trust domain>/ns/<release namespace>/sa/<release>-data-plane-gateway`. In `podCertificate` mode, also set `managerConfig.config.dataPlane.podCertificateSigner`.
- **`ClusterSPIFFEID` rendering:** Rendered for the gateway and datad-enabled <RcWorkspacePod>Workspace Pods</RcWorkspacePod> whenever `dataPlaneGateway.enabled: true` and either `dataPlaneGateway.spiffe.clusterSPIFFEIDs.enabled` or `spire.enabled` is `true`.
- **`PodCertificateRequest` signer:** `dataPlaneGateway.spiffe.pcrSigner.enabled` deploys a SPIRE signer delivering X.509 identities as files for Kata microVMs.

Example using `podCertificate` mode with the bundled SPIRE subchart:

```yaml
spire:
  enabled: true
  global:
    spire:
      trustDomain: cluster.example.com
dataPlaneGateway:
  enabled: true
  spiffe:
    mode: podCertificate
    trustDomain: cluster.example.com
    podCertificateSigner: spiffe.io/spire
    pcrSigner:
      enabled: true
managerConfig:
  config:
    dataPlane:
      gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
      podCertificateSigner: spiffe.io/spire
```

## Metrics {#metrics}

By default, metrics are served over HTTPS on `:8443` with <Kubernetes /> authentication and authorization ([Observability](../guide/operate/observability.md)).

| Task | Values |
| --- | --- |
| Disable metrics | `metrics.enabled: false` (passes `--metrics-bind-address=0`) |
| Serve plain HTTP metrics | `metrics.secure: false`, `metrics.bindAddress: ":8080"`, `metrics.port: 8080` |
| <TechPrometheus /> Operator scraping | `metrics.serviceMonitor.enabled: true` |

## Optional subcharts {#optional-subcharts}

All subcharts are disabled by default; enable with `<name>.enabled: true` and configure under `<name>`. Versions are pinned in [`charts/rc/Chart.yaml`](../../../../charts/rc/Chart.yaml).

| Toggle | Installs | Related rc settings |
| --- | --- | --- |
| `node-feature-discovery.enabled` | Node Feature Discovery (labels <KubernetesNode>nodes</KubernetesNode> such as `feature.node.kubernetes.io/kvm=true`) | `kata-deploy.nodeSelector` |
| `kata-deploy.enabled` | <TechKata>Kata</TechKata> Cloud Hypervisor runtime (`clh-runtime-rs`) on `feature.node.kubernetes.io/kvm: "true"` nodes with a tuned drop-in | `docker.runtimeClass`, `kata-*` <RcRuntimeDefinition /> |
| `spire.enabled` | SPIRE Server, Controller Manager, Agent, and `csi.spiffe.io` driver for datad identities | `dataPlaneGateway.spiffe.*`, `dataPlane.*` |
| `topolvm.enabled` | TopoLVM node-local LVM supporting raw `Block` volumes and cloning | `defaults.workspace.storage`, `docker.storageClass` |
| `tns-csi-driver.enabled` | TrueNAS iSCSI / NVMe-oF <KubernetesCSI>CSI driver</KubernetesCSI> supporting raw `Block` volumes | Same as above |
| `csi-driver-nfs.enabled` | NFS CSI driver for shared filesystem storage | Same as above |

Chart defaults preconfigure `kata-deploy` shim settings and SPIRE agent/CSI placement. SPIRE <KubernetesCRD>CRDs</KubernetesCRD> live in Helm's `charts/rc/crds/` directory: Helm installs them on initial install and does not upgrade them automatically.

## Presets {#presets}

Ready-to-adapt values files in [`charts/rc/examples/`](../../../../charts/rc/examples/):

| File | Target cluster | Key settings |
| --- | --- | --- |
| [`values-kind.yaml`](../../../../charts/rc/examples/values-kind.yaml) | Local Kind or single-node dev | No cloud dependencies, metrics off, no leader election, minimal resources, shorter timeouts, lazy <TechDocker /> without the unsafe `runc` gate, host-path <KubernetesStorageClass /> |
| [`values-baremetal-kata.yaml`](../../../../charts/rc/examples/values-baremetal-kata.yaml) | Bare metal with existing <TechKata>Kata</TechKata> | Kata (`kata-clh-runtime-rs`) for Docker, raw `Block` volumes, lazy Docker-in-Docker, `podLevelResources: true` |
| [`values-baremetal-full-stack.yaml`](../../../../charts/rc/examples/values-baremetal-full-stack.yaml) | Bare metal all-in-one release | Node Feature Discovery, `kata-deploy`, SPIRE, `ClusterSPIFFEID`s, `PodCertificateRequest` signer, gateway in `podCertificate` mode, Kata default RuntimeClass with Docker and `Block` storage |
| [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml) | <TechSysbox /> with <KubernetesDRA /> GPUs | Unprivileged Docker-in-Docker on `sysbox-runc`, `gpu.mode: DRA`, GPU node-routing <RcRuntimeDefinition /> |
| [`values-eks-production.yaml`](../../../../charts/rc/examples/values-eks-production.yaml) | Production cloud with Kata and <TechGvisor /> | Two replicas, private registry, IAM role annotation, <TechS3 /> archiving with per-runtime rollouts, bounded Kopia resources, gateway in `podCertificate` mode, OTLP export variables |

> [!WARNING]
> `values-baremetal-full-stack.yaml` pins its runner, `rc-kube`, and `env-tools` images to `0.54.0` and is not bumped by release automation. Update all three tags (and `defaults.workspace.image`) to your chart version before installing.

## CRD lifecycle {#crd-lifecycle}

The chart renders rc <KubernetesCRD>CRDs</KubernetesCRD> as normal templates from `files/crds/` ([`templates/crds.yaml`](../../../../charts/rc/templates/crds.yaml)) rather than Helm's `crds/` directory, so `helm upgrade` updates them automatically. Authoritative CRD sources live in `config/crd/bases/` and are synced into the chart by `hack/sync-helm-crds.sh`.

| Value | Default | Description |
| --- | --- | --- |
| `crds.enabled` | `true` | Install and upgrade rc CRDs with the release. Set `false` when managing CRDs externally (e.g., `kubectl apply --server-side -f config/crd/bases/` or GitOps). |
| `crds.keep` | `true` | Annotate every CRD with `helm.sh/resource-policy: keep` so `helm uninstall` retains them. |

> [!WARNING]
> Uninstalling with `crds.keep: false` deletes the CRDs and every custom resource of those kinds in the cluster, including all <RcWorkspace>Workspaces</RcWorkspace>.

## Uninstall {#uninstall}

```sh
helm uninstall rc --namespace rc-system
```

When `crds.keep: true`, <KubernetesCRD>CRDs</KubernetesCRD> and all rc custom resources remain intact. Delete the CRDs manually only when you intend to remove every <RcWorkspace />.

## See also {#see-also}

- [Helm values reference](../reference/helm-values.md): complete value and default reference.
- [Installation](../guide/deploy/installation.md): step-by-step installation guide.
- [Deployment Guide](../guide/deploy/README.md): selecting runtimes, storage, and features.
- [`charts/rc/README.md`](../../../../charts/rc/README.md): chart README.
