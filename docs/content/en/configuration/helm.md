# Helm Chart

This page explains how to configure rc with its Helm chart: install and upgrade, write a values file, set the common values for each component, and manage <KubernetesCRD>CRDs</KubernetesCRD>. Every value, with its default, is in the [Helm values reference](../reference/helm-values.md). The authoritative list is [`charts/rc/values.yaml`](../../../../charts/rc/values.yaml).

The chart `charts/rc` installs:

- the rc <RcManager>manager</RcManager> (`<release>-controller-manager`), its <KubernetesServiceAccount />, and its RBAC;
- the `rc-manager-config` <KubernetesConfigMap />;
- the rc CRDs.

It can also install the <RcSandboxGateway />, <RcRuntimeDefinition>RuntimeDefinitions</RcRuntimeDefinition>, SPIRE identity objects, and community subcharts such as SPIRE or <TechKata>Kata</TechKata>. For what each part does, see [Components](components.md). For a first install, follow [Installation](../guide/deploy/installation.md).

## Install and upgrade

Released chart packages are pushed to `oci://ghcr.io/nekomeowww/rc/charts/rc`. The chart version matches the rc release.

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --version <version> \
  --namespace rc-system \
  --create-namespace \
  -f values.yaml
```

Use the same command to upgrade. Pin `--version`, so an upgrade happens only when you change it.

A released package already contains the <KubernetesCRD>CRDs</KubernetesCRD> and the subchart dependencies. To install from a <TechGit /> checkout instead (`helm upgrade --install rc charts/rc ...`):

1. Run `make sync-helm-crds` to copy the CRDs into `charts/rc/files/crds/`.
2. When you enable a subchart, run `make sync-helm-deps` (or `helm dependency build charts/rc`).

Before an upgrade, read the release notes and run `rcctl doctor`. See [Registries & Upgrades](../guide/operate/registries-and-upgrades.md).

## Write a values file

Keep one values file per cluster, and put only what differs from the chart defaults in it. Start from a [preset](#presets) when one fits.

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

Three rules help:

- **Helm merges maps and replaces lists.** A list in your file, such as `managerConfig.config.defaults.rules`, `runtimeDefinitions`, or `tolerations`, replaces the whole list.
- **The values file is the source of truth.** You can edit the <KubernetesConfigMap /> or a <RcRuntimeDefinition /> directly, but the next `helm upgrade` writes the values back.
- **Use placeholders in shared files.** Replace every placeholder in a preset (registry, account ID, bucket, trust domain, <KubernetesStorageClass />) before you install.

To see what the chart renders without installing:

```sh
helm template rc oci://ghcr.io/nekomeowww/rc/charts/rc --version <version> -f values.yaml
```

## The manager

| Task | Values |
| --- | --- |
| Run more than one replica | `replicas: 2` with `leaderElect: true` (the default) |
| Use a private registry | `image.repository`, `image.tag` (empty uses the chart `appVersion`), `imagePullSecrets` |
| Give the <RcManager>manager</RcManager> cloud permissions, such as an IAM role for <TechS3 /> archiving | `serviceAccount.annotations` |
| Pass secrets or <TechOpenTelemetry /> settings | `extraEnv`, `extraEnvFrom` |
| Add a flag that must win over the <KubernetesConfigMap /> | `extraArgs`, for example `["--docker-lazy=true"]` |
| Place the manager | `nodeSelector`, `tolerations`, `affinity` |
| Size the manager | `resources` (requests `50m`/`128Mi`, limits `500m`/`256Mi` by default) |

The chart passes these flags to the manager ([`templates/deployment.yaml`](../../../../charts/rc/templates/deployment.yaml)): `--leader-elect`, `--health-probe-bind-address`, `--metrics-bind-address` (and `--metrics-secure=false` when `metrics.secure` is `false`), `--configmap-name`, `--configmap-key`, `--configmap-required` when `managerConfig.required` is `true`, and `--needy-kvm-group` when `needyKvmGroup` is not `0`. Anything else comes from the ConfigMap or `extraArgs`.

Example: two replicas pulling from a private registry, with archive secrets from a <KubernetesSecret />:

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

## Manager configuration

`managerConfig.config` holds the `rc-manager-config` document. The chart renders it into the <KubernetesConfigMap /> and adds `apiVersion: config.rc.ayaka.io/v1alpha1` ([`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)). For how the document works, see [rc-manager-config](manager-config.md). For every field, see the [field reference](../reference/manager-config.md).

| Value | Default | Description |
| --- | --- | --- |
| `managerConfig.enabled` | `true` | Render the ConfigMap and pass `--configmap-name` and `--configmap-key`. |
| `managerConfig.required` | `true` | Pass `--configmap-required`, so the <RcManager>manager</RcManager> does not start without the ConfigMap. |
| `managerConfig.configMapName`, `configMapKey` | `rc-manager-config`, `config.yaml` | ConfigMap name and data key. |
| `managerConfig.config` | See below | The document. |

The chart's default document sets:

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
> The chart sets `docker.dindImage: docker:29-dind`. The manager's built-in default is `docker:28-dind`. The chart value wins, because it is in the ConfigMap. Some presets set `docker:28-dind` again. See [The default `dindImage` differs by layer](../guide/deploy/features/docker.md#dind-image).

Example: lazy <TechDocker /> on <TechKata>Kata</TechKata>, default storage, and <TechS3 /> archiving:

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

To roll a value out to a group first, add `managerConfig.config.rollouts`. See [Progressive Rollouts](rollouts.md).

## RuntimeDefinitions

`runtimeDefinitions` is a list. The chart renders each entry as a cluster-scoped <RcRuntimeDefinition /> ([`templates/runtimedefinitions.yaml`](../../../../charts/rc/templates/runtimedefinitions.yaml)).

| Key of an entry | Required | Description |
| --- | --- | --- |
| `name` | Yes | Object name. |
| `labels`, `annotations` | No | Extra metadata. The chart labels are always added. |
| `spec` | No | The RuntimeDefinition spec, copied as is. See [RuntimeDefinitions](runtime-definitions.md). |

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

Exactly one RuntimeDefinition applies to a workload: the selecting one with the highest `priority`. Two at the same highest priority fail resolution for that workload. See [How a workload gets its RuntimeDefinition](runtime-definitions.md#how-a-workload-gets-its-runtimedefinition).

> [!WARNING]
> The comment above `runtimeDefinitions` in `values.yaml` says that matching definitions "apply in ascending (priority, name) order". That is outdated: definitions do not stack.

## Sandbox Gateway {#data-plane-gateway}

The gateway is off by default. Turn it on when <TechE2B />, <TechOpenSandbox />, or <TechSSH /> clients must reach <RcWorkspace>Workspaces</RcWorkspace>. For the full setup, see [Sandbox Gateway & mTLS](../guide/operate/security/sandbox-gateway.md).

| Task | Values |
| --- | --- |
| Turn it on | `dataPlaneGateway.enabled: true` |
| HTTP listener | `dataPlaneGateway.listen` (default `":8080"`) |
| SSH listener | `dataPlaneGateway.sshListen`, for example `":2222"` |
| One TLS port for SSH and HTTPS | `dataPlaneGateway.unifiedTlsListen`, for example `":443"`, plus `--ssh-tls-cert-file` and `--ssh-tls-key-file` in `extraArgs` |
| Expose it | `dataPlaneGateway.service.type`, `service.annotations`, `service.ports.*` |
| Other gateway flags | `dataPlaneGateway.extraArgs` |

The gateway uses the <RcManager>manager</RcManager> image unless `dataPlaneGateway.image.*` is set. Its RBAC (`dataPlaneGateway.rbac.create`) grants read-only access to Workspaces, <KubernetesPod>Pods</KubernetesPod>, and <KubernetesSecret>Secrets</KubernetesSecret>.

### SPIFFE identity

The gateway and the <RcWorkspacePod>Workspace Pods</RcWorkspacePod> prove their identity with SPIFFE. `dataPlaneGateway.spiffe.mode` selects how the gateway gets its identity:

| Mode | The gateway mounts | Use it when |
| --- | --- | --- |
| `csi` (default) | The `csi.spiffe.io` Workload API socket at `spiffe.socketDir`/`spiffe.socketFile` | SPIRE runs with its <KubernetesCSI>CSI driver</KubernetesCSI> on the gateway's <KubernetesNode>nodes</KubernetesNode> |
| `podCertificate` | A projected Pod certificate and ClusterTrustBundle at `spiffe.socketDir`. Needs `spiffe.podCertificateSigner` and `spiffe.trustDomain`. | <TechKata>Kata</TechKata> Workspaces, or you prefer <Kubernetes /> Pod certificates |
| `none` | Nothing | You give the gateway its credentials another way |

Set `dataPlaneGateway.spiffe.trustDomain` to your trust domain. The default `cluster.example.com` is a placeholder.

The manager must also know the gateway's identity. Set `managerConfig.config.dataPlane.gatewaySPIFFEID` to the gateway's SPIFFE ID. With the `ClusterSPIFFEID` objects of this chart, that is `spiffe://<trust domain>/ns/<release namespace>/sa/<release>-data-plane-gateway` ([`templates/spire-clusterspiffeids.yaml`](../../../../charts/rc/templates/spire-clusterspiffeids.yaml)). For `podCertificate` mode, set `managerConfig.config.dataPlane.podCertificateSigner` too.

The chart renders `ClusterSPIFFEID` objects for the gateway and for the Pods of Workspaces with datad on when `dataPlaneGateway.enabled` is `true` and either `dataPlaneGateway.spiffe.clusterSPIFFEIDs.enabled` or `spire.enabled` is `true`.

`dataPlaneGateway.spiffe.pcrSigner.enabled` deploys a SPIRE `PodCertificateRequest` signer. It lets Kata microVMs get X.509 identities as files.

Example: gateway in `podCertificate` mode with the in-release SPIRE:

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

## Metrics

| Task | Values |
| --- | --- |
| Turn metrics off | `metrics.enabled: false` (the chart passes `--metrics-bind-address=0`) |
| Plain HTTP metrics | `metrics.secure: false`, `metrics.bindAddress: ":8080"`, `metrics.port: 8080` |
| <TechPrometheus /> Operator scraping | `metrics.serviceMonitor.enabled: true` |

By default, metrics are served over HTTPS on `:8443` with <Kubernetes /> authentication and authorization. See [Observability](../guide/operate/observability.md) for the metrics rc exports.

## Optional subcharts

Every subchart is off by default. Turn one on with `<name>.enabled: true`. The values under each key go to that subchart. Versions are pinned in [`charts/rc/Chart.yaml`](../../../../charts/rc/Chart.yaml).

| Toggle | Installs | Related rc settings |
| --- | --- | --- |
| `node-feature-discovery.enabled` | Node Feature Discovery, which labels <KubernetesNode>nodes</KubernetesNode> such as `feature.node.kubernetes.io/kvm=true` | `kata-deploy.nodeSelector` |
| `kata-deploy.enabled` | The <TechKata>Kata</TechKata> Cloud Hypervisor runtime (`clh-runtime-rs`) on nodes labeled `feature.node.kubernetes.io/kvm: "true"`, with a tuned Cloud Hypervisor drop-in | `docker.runtimeClass`, a `kata-*` <RcRuntimeDefinition /> |
| `spire.enabled` | SPIRE Server, Controller Manager, Agent, and the `csi.spiffe.io` driver for datad identities | `dataPlaneGateway.spiffe.*`, `dataPlane.*` |
| `topolvm.enabled` | TopoLVM, node-local LVM with raw `Block` volumes and cloning | `defaults.workspace.storage`, `docker.storageClass` |
| `tns-csi-driver.enabled` | TrueNAS iSCSI and NVMe-oF <KubernetesCSI>CSI driver</KubernetesCSI> with raw `Block` volumes | Same as above |
| `csi-driver-nfs.enabled` | NFS CSI driver for shared filesystem storage | Same as above |

The chart's defaults already include the `kata-deploy` shim settings and the placement of the SPIRE agent and CSI driver. The SPIRE <KubernetesCRD>CRDs</KubernetesCRD> are in `charts/rc/crds/`, Helm's CRD directory: Helm installs them on the first install but does not upgrade them.

## Presets

[`charts/rc/examples/`](../../../../charts/rc/examples/) holds values files for common clusters. Use one with `-f` as a starting point.

| File | For | What it sets |
| --- | --- | --- |
| [`values-kind.yaml`](../../../../charts/rc/examples/values-kind.yaml) | A local Kind or single-node development cluster | No cloud dependencies, metrics off, no leader election, small resources, shorter lifecycle timeouts, lazy <TechDocker /> without the unsafe `runc` gate, and a host-path <KubernetesStorageClass /> for homes and environments. |
| [`values-baremetal-kata.yaml`](../../../../charts/rc/examples/values-baremetal-kata.yaml) | Bare metal with <TechKata>Kata</TechKata> already installed | Kata (`kata-clh-runtime-rs`) for Docker, raw `Block` volumes, lazy Docker-in-Docker, and `podLevelResources: true`. |
| [`values-baremetal-full-stack.yaml`](../../../../charts/rc/examples/values-baremetal-full-stack.yaml) | Bare metal, everything in one release | Node Feature Discovery, `kata-deploy`, SPIRE, `ClusterSPIFFEID`s, the `PodCertificateRequest` signer, and the gateway in `podCertificate` mode. Kata is the default RuntimeClass, with Docker on and `Block` storage. |
| [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml) | <TechSysbox /> with <KubernetesDRA /> GPUs | Unprivileged Docker-in-Docker on `sysbox-runc`, `gpu.mode: DRA`, and a <RcRuntimeDefinition /> that routes GPU workloads to GPU nodes. |
| [`values-eks-production.yaml`](../../../../charts/rc/examples/values-eks-production.yaml) | A production cloud cluster with Kata and <TechGvisor /> nodes | Two replicas, a private registry, an IAM role annotation, <TechS3 /> archiving with per-runtime rollouts, bounded Kopia resources, the gateway in `podCertificate` mode, and OTLP export variables. |

> [!WARNING]
> `values-baremetal-full-stack.yaml` pins its runner, `rc-kube`, and `env-tools` images to `0.54.0`, older than the chart. The release tooling does not update this file. Replace the three image tags (and `defaults.workspace.image`) with your chart version before you use it.

## CRD lifecycle

The chart renders the rc <KubernetesCRD>CRDs</KubernetesCRD> as normal templates from `files/crds/` ([`templates/crds.yaml`](../../../../charts/rc/templates/crds.yaml)), not from Helm's `crds/` directory. So `helm upgrade` upgrades them too.

| Value | Default | Description |
| --- | --- | --- |
| `crds.enabled` | `true` | Install and upgrade the rc CRDs with the release. Set `false` when you manage CRDs another way, for example `kubectl apply --server-side -f config/crd/bases/` or GitOps. |
| `crds.keep` | `true` | Add `helm.sh/resource-policy: keep` to every CRD, so `helm uninstall` does not delete them. |

The source of truth for the CRDs is `config/crd/bases/`. The release workflow copies them into the chart package with `hack/sync-helm-crds.sh`.

> [!WARNING]
> If you set `crds.keep: false` and uninstall the release, <Kubernetes /> deletes the CRDs and every custom resource of those kinds, including <RcWorkspace>Workspaces</RcWorkspace>.

## Uninstall

```sh
helm uninstall rc --namespace rc-system
```

With `crds.keep: true`, the <KubernetesCRD>CRDs</KubernetesCRD> and all rc custom resources stay. Delete them yourself only when you mean to delete every <RcWorkspace />.

## See also

- [Helm values reference](../reference/helm-values.md): every value and its default.
- [Installation](../guide/deploy/installation.md): the install walkthrough.
- [Deployment Guide](../guide/deploy/README.md): choose runtimes, storage, and features.
- [`charts/rc/README.md`](../../../../charts/rc/README.md): the chart's own README.
