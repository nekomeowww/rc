# Helm Chart

本页说明如何用 Helm chart 配置 rc：安装和升级、编写 values 文件、为每个组件设置常用的值，以及管理 <KubernetesCRD />。每个值及其默认值见 [Helm values 参考](../reference/helm-values.md)。权威列表是 [`charts/rc/values.yaml`](../../../../charts/rc/values.yaml)。

chart `charts/rc` 安装：

- rc <RcManager>manager</RcManager>（`<release>-controller-manager`）、它的 <KubernetesServiceAccount /> 和 RBAC；
- `rc-manager-config` <KubernetesConfigMap />；
- rc 的 CRD。

它还可以安装 <RcSandboxGateway />、<RcRuntimeDefinition />、SPIRE 身份对象，以及 SPIRE 或 <TechKata>Kata</TechKata> 等社区 subchart。每个部分做什么，见[组件](components.md)。首次安装请按照[安装](../guide/deploy/installation.md)操作。

## 安装和升级 {#install-and-upgrade}

已发布的 chart 包推送到 `oci://ghcr.io/nekomeowww/rc/charts/rc`。chart 版本与 rc 版本一致。

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --version <version> \
  --namespace rc-system \
  --create-namespace \
  -f values.yaml
```

升级时使用同一条命令。固定 `--version`，这样只有在你修改它时才会升级。

已发布的包已经包含 <KubernetesCRD /> 和 subchart 依赖。如果改为从 <TechGit /> 检出安装（`helm upgrade --install rc charts/rc ...`）：

1. 运行 `make sync-helm-crds`，把 CRD 复制到 `charts/rc/files/crds/`。
2. 启用 subchart 时，运行 `make sync-helm-deps`（或 `helm dependency build charts/rc`）。

升级前，请阅读发布说明并运行 `rcctl doctor`。见[镜像仓库与升级](../guide/operate/registries-and-upgrades.md)。

## 编写 values 文件 {#write-a-values-file}

每个集群保留一个 values 文件，其中只写与 chart 默认值不同的部分。有合适的[预设](#presets)时，从预设开始。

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

三条规则：

- **Helm 合并 map，替换列表。** 你的文件中的列表，例如 `managerConfig.config.defaults.rules`、`runtimeDefinitions` 或 `tolerations`，会替换整个列表。
- **values 文件是事实来源。** 你可以直接编辑 <KubernetesConfigMap /> 或某个 <RcRuntimeDefinition />，但下一次 `helm upgrade` 会把 values 写回去。
- **共享文件中使用占位值。** 安装前，替换预设中的每个占位值（镜像仓库、账号 ID、存储桶、信任域、<KubernetesStorageClass />）。

不安装、只查看 chart 渲染出的内容：

```sh
helm template rc oci://ghcr.io/nekomeowww/rc/charts/rc --version <version> -f values.yaml
```

## Manager {#the-manager}

| 任务 | Values |
| --- | --- |
| 运行多于一个副本 | `replicas: 2`，并保持 `leaderElect: true`（默认值） |
| 使用私有镜像仓库 | `image.repository`、`image.tag`（为空时使用 chart 的 `appVersion`）、`imagePullSecrets` |
| 为 <RcManager>manager</RcManager> 授予云权限，例如用于 <TechS3 /> 归档的 IAM 角色 | `serviceAccount.annotations` |
| 传入 Secret 或 <TechOpenTelemetry /> 设置 | `extraEnv`、`extraEnvFrom` |
| 添加必须优先于 <KubernetesConfigMap /> 的标志 | `extraArgs`，例如 `["--docker-lazy=true"]` |
| 放置 manager | `nodeSelector`、`tolerations`、`affinity` |
| 设置 manager 的资源 | `resources`（默认 requests `50m`/`128Mi`，limits `500m`/`256Mi`） |

chart 向 manager 传入这些标志（[`templates/deployment.yaml`](../../../../charts/rc/templates/deployment.yaml)）：`--leader-elect`、`--health-probe-bind-address`、`--metrics-bind-address`（`metrics.secure` 为 `false` 时还有 `--metrics-secure=false`）、`--configmap-name`、`--configmap-key`、`managerConfig.required` 为 `true` 时的 `--configmap-required`，以及 `needyKvmGroup` 不为 `0` 时的 `--needy-kvm-group`。其他设置都来自 ConfigMap 或 `extraArgs`。

示例：两个副本从私有镜像仓库拉取镜像，归档 Secret 来自一个 <KubernetesSecret />：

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

## Manager 配置 {#manager-configuration}

`managerConfig.config` 保存 `rc-manager-config` 文档。chart 把它渲染到 <KubernetesConfigMap /> 中，并添加 `apiVersion: config.rc.ayaka.io/v1alpha1`（[`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)）。文档如何工作，见 [rc-manager-config](manager-config.md)。每个字段见[字段参考](../reference/manager-config.md)。

| 值 | 默认值 | 说明 |
| --- | --- | --- |
| `managerConfig.enabled` | `true` | 渲染 ConfigMap，并传入 `--configmap-name` 和 `--configmap-key`。 |
| `managerConfig.required` | `true` | 传入 `--configmap-required`，这样没有 ConfigMap 时 <RcManager>manager</RcManager> 不会启动。 |
| `managerConfig.configMapName`、`configMapKey` | `rc-manager-config`、`config.yaml` | ConfigMap 名称和数据键。 |
| `managerConfig.config` | 见下文 | 文档本身。 |

chart 默认的文档设置了：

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
> chart 设置了 `docker.dindImage: docker:29-dind`，而 manager 的内置默认值是 `docker:28-dind`。chart 的值写在 ConfigMap 中，所以以它为准。有些预设会重新设为 `docker:28-dind`。见[各层的默认 `dindImage` 不同](../guide/deploy/features/docker.md#dind-image)。

示例：在 <TechKata>Kata</TechKata> 上运行懒启动的 <TechDocker />、默认存储和 <TechS3 /> 归档：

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

要先把某个值发布给一个群组，请添加 `managerConfig.config.rollouts`。见[渐进式发布](rollouts.md)。

## RuntimeDefinition {#runtimedefinitions}

`runtimeDefinitions` 是一个列表。chart 把每个条目渲染为一个集群作用域的 <RcRuntimeDefinition />（[`templates/runtimedefinitions.yaml`](../../../../charts/rc/templates/runtimedefinitions.yaml)）。

| 条目的键 | 必填 | 说明 |
| --- | --- | --- |
| `name` | 是 | 对象名称。 |
| `labels`、`annotations` | 否 | 额外的元数据。chart 的标签总会被加上。 |
| `spec` | 否 | RuntimeDefinition 的 spec，原样复制。见 [RuntimeDefinition](runtime-definitions.md)。 |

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

对一个工作负载恰好有一个 RuntimeDefinition 生效：选中它且 `priority` 最高的那一个。两个定义同为最高优先级时，该工作负载的解析失败。见[工作负载如何获得它的 RuntimeDefinition](runtime-definitions.md#how-a-workload-gets-its-runtimedefinition)。

> [!WARNING]
> `values.yaml` 中 `runtimeDefinitions` 上方的注释说匹配的定义“按 (priority, name) 升序应用”。这个说法已经过时：定义不会叠加。

## Sandbox Gateway {#data-plane-gateway}

网关默认关闭。当 <TechE2B />、<TechOpenSandbox /> 或 <TechSSH /> 客户端需要访问 <RcWorkspace /> 时开启它。完整的设置见 [Sandbox Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)。

| 任务 | Values |
| --- | --- |
| 开启网关 | `dataPlaneGateway.enabled: true` |
| HTTP 监听器 | `dataPlaneGateway.listen`（默认 `":8080"`） |
| SSH 监听器 | `dataPlaneGateway.sshListen`，例如 `":2222"` |
| 用一个 TLS 端口承载 SSH 和 HTTPS | `dataPlaneGateway.unifiedTlsListen`，例如 `":443"`，并在 `extraArgs` 中加上 `--ssh-tls-cert-file` 和 `--ssh-tls-key-file` |
| 对外暴露 | `dataPlaneGateway.service.type`、`service.annotations`、`service.ports.*` |
| 其他网关标志 | `dataPlaneGateway.extraArgs` |

除非设置了 `dataPlaneGateway.image.*`，网关使用 <RcManager>manager</RcManager> 的镜像。它的 RBAC（`dataPlaneGateway.rbac.create`）授予对 Workspace、<KubernetesPod /> 和 <KubernetesSecret /> 的只读访问。

### SPIFFE 身份 {#spiffe-identity}

网关和 <RcWorkspacePod /> 用 SPIFFE 证明各自的身份。`dataPlaneGateway.spiffe.mode` 选择网关获取身份的方式：

| 模式 | 网关挂载的内容 | 适用场景 |
| --- | --- | --- |
| `csi`（默认） | 位于 `spiffe.socketDir`/`spiffe.socketFile` 的 `csi.spiffe.io` Workload API socket | SPIRE 及其 <KubernetesCSI>CSI 驱动</KubernetesCSI>运行在网关所在的<KubernetesNode>节点</KubernetesNode>上 |
| `podCertificate` | 位于 `spiffe.socketDir` 的投射 Pod 证书和 ClusterTrustBundle。需要 `spiffe.podCertificateSigner` 和 `spiffe.trustDomain`。 | <TechKata>Kata</TechKata> Workspace，或你更倾向于使用 <Kubernetes /> Pod 证书 |
| `none` | 不挂载任何内容 | 你通过其他方式为网关提供凭据 |

把 `dataPlaneGateway.spiffe.trustDomain` 设为你的信任域。默认值 `cluster.example.com` 是占位值。

manager 也必须知道网关的身份。把 `managerConfig.config.dataPlane.gatewaySPIFFEID` 设为网关的 SPIFFE ID。使用本 chart 的 `ClusterSPIFFEID` 对象时，它是 `spiffe://<trust domain>/ns/<release namespace>/sa/<release>-data-plane-gateway`（[`templates/spire-clusterspiffeids.yaml`](../../../../charts/rc/templates/spire-clusterspiffeids.yaml)）。对于 `podCertificate` 模式，还要设置 `managerConfig.config.dataPlane.podCertificateSigner`。

当 `dataPlaneGateway.enabled` 为 `true`，并且 `dataPlaneGateway.spiffe.clusterSPIFFEIDs.enabled` 或 `spire.enabled` 为 `true` 时，chart 会为网关和开启 datad 的 Workspace Pod 渲染 `ClusterSPIFFEID` 对象。

`dataPlaneGateway.spiffe.pcrSigner.enabled` 会部署一个 SPIRE `PodCertificateRequest` 签发器。它让 Kata microVM 以文件形式获得 X.509 身份。

示例：`podCertificate` 模式的网关，使用同一 release 中的 SPIRE：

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

## 指标 {#metrics}

| 任务 | Values |
| --- | --- |
| 关闭指标 | `metrics.enabled: false`（chart 传入 `--metrics-bind-address=0`） |
| 使用普通 HTTP 提供指标 | `metrics.secure: false`、`metrics.bindAddress: ":8080"`、`metrics.port: 8080` |
| 由 <TechPrometheus /> Operator 抓取 | `metrics.serviceMonitor.enabled: true` |

默认情况下，指标在 `:8443` 上通过 HTTPS 提供，并使用 <Kubernetes /> 认证和鉴权。rc 导出的指标见[可观测性](../guide/operate/observability.md)。

## 可选 subchart {#optional-subcharts}

每个 subchart 默认都是关闭的。用 `<name>.enabled: true` 开启。每个键下的值会传给对应的 subchart。版本固定在 [`charts/rc/Chart.yaml`](../../../../charts/rc/Chart.yaml) 中。

| 开关 | 安装内容 | 相关的 rc 设置 |
| --- | --- | --- |
| `node-feature-discovery.enabled` | Node Feature Discovery，为<KubernetesNode>节点</KubernetesNode>打上 `feature.node.kubernetes.io/kvm=true` 等标签 | `kata-deploy.nodeSelector` |
| `kata-deploy.enabled` | 在带有 `feature.node.kubernetes.io/kvm: "true"` 标签的节点上安装 <TechKata>Kata</TechKata> Cloud Hypervisor 运行时（`clh-runtime-rs`），并附带调优过的 Cloud Hypervisor drop-in 配置 | `docker.runtimeClass`、一个 `kata-*` <RcRuntimeDefinition /> |
| `spire.enabled` | SPIRE Server、Controller Manager、Agent，以及为 datad 身份提供的 `csi.spiffe.io` 驱动 | `dataPlaneGateway.spiffe.*`、`dataPlane.*` |
| `topolvm.enabled` | TopoLVM，节点本地 LVM，支持原始 `Block` 卷和克隆 | `defaults.workspace.storage`、`docker.storageClass` |
| `tns-csi-driver.enabled` | TrueNAS iSCSI 和 NVMe-oF <KubernetesCSI>CSI 驱动</KubernetesCSI>，支持原始 `Block` 卷 | 同上 |
| `csi-driver-nfs.enabled` | 用于共享文件系统存储的 NFS CSI 驱动 | 同上 |

chart 的默认值已经包含 `kata-deploy` 的 shim 设置，以及 SPIRE agent 和 CSI 驱动的放置设置。SPIRE 的 <KubernetesCRD /> 位于 Helm 的 CRD 目录 `charts/rc/crds/` 中：Helm 在首次安装时安装它们，但不会升级它们。

## 预设 {#presets}

[`charts/rc/examples/`](../../../../charts/rc/examples/) 中有适用于常见集群的 values 文件。用 `-f` 选用其中一个作为起点。

| 文件 | 适用于 | 设置内容 |
| --- | --- | --- |
| [`values-kind.yaml`](../../../../charts/rc/examples/values-kind.yaml) | 本地 Kind 或单节点开发集群 | 无云依赖、关闭指标、不使用领导者选举、较小的资源、较短的生命周期超时、不带 `runc` 不安全开关的懒启动 <TechDocker />，以及为 home 和环境使用 host-path <KubernetesStorageClass />。 |
| [`values-baremetal-kata.yaml`](../../../../charts/rc/examples/values-baremetal-kata.yaml) | 已安装 <TechKata>Kata</TechKata> 的裸金属环境 | 为 Docker 使用 Kata（`kata-clh-runtime-rs`）、原始 `Block` 卷、懒启动的 Docker-in-Docker，以及 `podLevelResources: true`。 |
| [`values-baremetal-full-stack.yaml`](../../../../charts/rc/examples/values-baremetal-full-stack.yaml) | 裸金属环境，所有组件放在一个 release 中 | Node Feature Discovery、`kata-deploy`、SPIRE、`ClusterSPIFFEID`、`PodCertificateRequest` 签发器，以及 `podCertificate` 模式的网关。Kata 是默认 RuntimeClass，并开启 Docker 和 `Block` 存储。 |
| [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml) | 使用 <KubernetesDRA /> GPU 的 <TechSysbox /> | 在 `sysbox-runc` 上运行非特权 Docker-in-Docker、`gpu.mode: DRA`，以及一个把 GPU 工作负载路由到 GPU 节点的 <RcRuntimeDefinition />。 |
| [`values-eks-production.yaml`](../../../../charts/rc/examples/values-eks-production.yaml) | 带 Kata 和 <TechGvisor /> 节点的生产云集群 | 两个副本、私有镜像仓库、IAM 角色注解、按运行时渐进式发布的 <TechS3 /> 归档、有上限的 Kopia 资源、`podCertificate` 模式的网关，以及 OTLP 导出变量。 |

> [!WARNING]
> `values-baremetal-full-stack.yaml` 把 runner、`rc-kube` 和 `env-tools` 镜像固定为 `0.54.0`，比 chart 旧。发布工具不会更新这个文件。使用前，请把这三个镜像标签（以及 `defaults.workspace.image`）替换为你的 chart 版本。

## CRD 生命周期 {#crd-lifecycle}

chart 从 `files/crds/` 把 rc 的 <KubernetesCRD /> 作为普通模板渲染（[`templates/crds.yaml`](../../../../charts/rc/templates/crds.yaml)），而不是放在 Helm 的 `crds/` 目录中。所以 `helm upgrade` 也会升级它们。

| 值 | 默认值 | 说明 |
| --- | --- | --- |
| `crds.enabled` | `true` | 随 release 安装和升级 rc 的 CRD。如果你用其他方式管理 CRD，例如 `kubectl apply --server-side -f config/crd/bases/` 或 GitOps，请设为 `false`。 |
| `crds.keep` | `true` | 为每个 CRD 添加 `helm.sh/resource-policy: keep`，这样 `helm uninstall` 不会删除它们。 |

CRD 的事实来源是 `config/crd/bases/`。发布流程用 `hack/sync-helm-crds.sh` 把它们复制到 chart 包中。

> [!WARNING]
> 如果设置 `crds.keep: false` 并卸载 release，<Kubernetes /> 会删除这些 CRD 以及这些类型的所有自定义资源，包括 <RcWorkspace />。

## 卸载 {#uninstall}

```sh
helm uninstall rc --namespace rc-system
```

在 `crds.keep: true` 时，<KubernetesCRD /> 和所有 rc 自定义资源都会保留。只有在你确实要删除每个 <RcWorkspace /> 时，才自行删除它们。

## 另请参阅 {#see-also}

- [Helm values 参考](../reference/helm-values.md)：每个值及其默认值。
- [安装](../guide/deploy/installation.md)：安装演练。
- [部署指南](../guide/deploy/README.md)：选择运行时、存储和功能。
- [`charts/rc/README.md`](../../../../charts/rc/README.md)：chart 自带的 README。
