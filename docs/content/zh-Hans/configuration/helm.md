# Helm Chart

rc 的 `charts/rc` <TechHelm /> chart 用于安装与升级控制面、集群配置及 <KubernetesCRD />。全部配置项与默认值见 [Helm values 参考](../reference/helm-values.md)（源码：[`charts/rc/values.yaml`](../../../../charts/rc/values.yaml)）。

`charts/rc` 默认渲染的资源：

- 控制器 <RcManager>manager</RcManager>（`<release>-controller-manager` <KubernetesDeployment />）、对应 <KubernetesServiceAccount /> 与 RBAC。
- `rc-manager-config` <KubernetesConfigMap />。
- rc CRD。

按需启用的可选资源：<RcSandboxGateway />、<RcRuntimeDefinition />、SPIRE 身份对象，以及 SPIRE、<TechKata>Kata</TechKata> 等社区 subchart。组件职责见[组件](components.md)，首次部署流程见[安装](../guide/deploy/installation.md)。

## 安装和升级 {#install-and-upgrade}

已发布的 chart 包推送至 `oci://ghcr.io/nekomeowww/rc/charts/rc`，版本号与 rc 发行版本一致。

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --version <version> \
  --namespace rc-system \
  --create-namespace \
  -f values.yaml
```

- **固定 `--version`：** 升级时复用同一条命令，仅在显式调整版本号时触发升级。
- **从 <TechGit /> 源码目录安装（`charts/rc`）：** 发布的 OCI 包已内置 CRD 与 subchart 依赖；直接从源码安装时，需先执行 `make sync-helm-crds`（同步至 `charts/rc/files/crds/`），启用 subchart 时再执行 `make sync-helm-deps`（或 `helm dependency build charts/rc`）。
- **升级前校验：** 阅读发行说明并执行 `rcctl doctor`（[镜像仓库与升级](../guide/operate/registries-and-upgrades.md)）。

## 编写 values 文件 {#write-a-values-file}

每个集群维护一份独立的 values 文件，仅写入偏离默认值的覆盖项；若有匹配场景，可从[预设](#presets)起步。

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

- **Map 合并，列表整段替换：** values 文件中的任意列表（如 `managerConfig.config.defaults.rules`、`runtimeDefinitions`、`tolerations`）都会完整替换默认列表。
- **以 values 文件为准：** 直接编辑 <KubernetesConfigMap /> 或 <RcRuntimeDefinition /> 会即时生效，但下次 `helm upgrade` 将覆盖在线修改。
- **替换占位值：** 安装前须替换预设中的所有占位符（镜像仓库、账号 ID、存储桶、信任域、<KubernetesStorageClass />）。

安装前预览渲染结果：

```sh
helm template rc oci://ghcr.io/nekomeowww/rc/charts/rc --version <version> -f values.yaml
```

## Manager {#the-manager}

| 场景 | Values |
| --- | --- |
| 多副本高可用 | `replicas: 2` 且保持 `leaderElect: true`（默认） |
| 私有镜像仓库 | `image.repository`、`image.tag`（为空时采用 chart `appVersion`）、`imagePullSecrets` |
| 授予云厂商 IAM 权限（如 <TechS3 /> 归档） | `serviceAccount.annotations` |
| 注入 Secret 或 <TechOpenTelemetry /> 配置 | `extraEnv`、`extraEnvFrom` |
| 通过 CLI 参数覆盖 <KubernetesConfigMap /> 字段 | `extraArgs`（如 `["--docker-lazy=true"]`） |
| 控制 manager 调度位置 | `nodeSelector`、`tolerations`、`affinity` |
| 调整资源配额 | `resources`（默认 requests `50m`/`128Mi`，limits `500m`/`256Mi`） |

[`templates/deployment.yaml`](../../../../charts/rc/templates/deployment.yaml) 直接传入的标志包括：`--leader-elect`、`--health-probe-bind-address`、`--metrics-bind-address`（`metrics.secure` 为 `false` 时附加 `--metrics-secure=false`）、`--configmap-name`、`--configmap-key`、`--configmap-required`（`managerConfig.required` 为 `true` 时）及 `--needy-kvm-group`（`needyKvmGroup` 非 `0` 时）。其余配置均取自 `rc-manager-config` 或 `extraArgs`。

双副本、私有镜像仓库并通过 <KubernetesSecret /> 注入归档凭据示例：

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

chart 将 `managerConfig.config` 渲染进 <KubernetesConfigMap />，并自动补充 `apiVersion: config.rc.ayaka.io/v1alpha1`（[`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)）。热加载机制见 [rc-manager-config](manager-config.md)，完整字段见[字段参考](../reference/manager-config.md)。

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `managerConfig.enabled` | `true` | 渲染 ConfigMap 并传入 `--configmap-name` 与 `--configmap-key`。 |
| `managerConfig.required` | `true` | 传入 `--configmap-required`，ConfigMap 缺失时阻止 <RcManager>manager</RcManager> 启动。 |
| `managerConfig.configMapName`、`configMapKey` | `rc-manager-config`、`config.yaml` | ConfigMap 名称与数据键名。 |
| `managerConfig.config` | 见下文 | 配置文档正文。 |

chart 默认文档内容：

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
> chart 将 `docker.dindImage` 设为 `docker:29-dind`，由于 ConfigMap 优先级高于内置默认值，该值会覆盖 manager 内置的 `docker:28-dind`。部分预设会显式改回 `docker:28-dind`（[各层的默认 `dindImage` 不同](../guide/deploy/features/docker.md#dind-image)）。

在 <TechKata>Kata</TechKata> 上启用懒启动 <TechDocker />、默认存储与 <TechS3 /> 归档示例：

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

如需先向部分 Workspace 灰度推送配置变更，可配置 `managerConfig.config.rollouts`（[渐进式发布](rollouts.md)）。

## RuntimeDefinition {#runtimedefinitions}

`runtimeDefinitions` 列表中的每一项都会被渲染为集群作用域的 <RcRuntimeDefinition />（[`templates/runtimedefinitions.yaml`](../../../../charts/rc/templates/runtimedefinitions.yaml)）。

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `name` | 是 | 对象名称。 |
| `labels`、`annotations` | 否 | 附加元数据；chart 标签始终自动注入。 |
| `spec` | 否 | RuntimeDefinition spec，原样透传（[RuntimeDefinition](runtime-definitions.md)）。 |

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

每个工作负载仅生效一个匹配的 RuntimeDefinition（`priority` 最高者）；若存在同最高优先级并列，解析失败（[工作负载如何获得 RuntimeDefinition](runtime-definitions.md#how-a-workload-gets-its-runtimedefinition)）。

> [!WARNING]
> `values.yaml` 中 `runtimeDefinitions` 上方关于匹配定义“按 (priority, name) 升序应用”的注释已过时：定义之间不会叠加。

## Sandbox Gateway {#data-plane-gateway}

默认关闭。当 <TechE2B />、<TechOpenSandbox /> 或 <TechSSH /> 客户端需要访问 <RcWorkspace /> 时启用（[Sandbox Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)）。

| 场景 | Values |
| --- | --- |
| 启用网关 | `dataPlaneGateway.enabled: true` |
| HTTP 监听器 | `dataPlaneGateway.listen`（默认 `":8080"`） |
| SSH 监听器 | `dataPlaneGateway.sshListen`（如 `":2222"`） |
| SSH 与 HTTPS 复用单 TLS 端口 | `dataPlaneGateway.unifiedTlsListen`（如 `":443"`），并在 `extraArgs` 中指定 `--ssh-tls-cert-file` 与 `--ssh-tls-key-file` |
| 对外暴露方式 | `dataPlaneGateway.service.type`、`service.annotations`、`service.ports.*` |
| 其他网关参数 | `dataPlaneGateway.extraArgs` |

未指定 `dataPlaneGateway.image.*` 时，网关复用 <RcManager>manager</RcManager> 镜像。开启 `dataPlaneGateway.rbac.create` 后，其 RBAC 仅授予对 Workspace、<KubernetesPod /> 与 <KubernetesSecret /> 的只读权限。

### SPIFFE 身份 {#spiffe-identity}

`dataPlaneGateway.spiffe.mode` 决定网关获取 SPIFFE 身份的方式：

| 模式 | 网关 Pod 挂载内容 | 适用场景 |
| --- | --- | --- |
| `csi`（默认） | `spiffe.socketDir`/`spiffe.socketFile` 处的 `csi.spiffe.io` Workload API socket | 网关所在<KubernetesNode>节点</KubernetesNode>运行了 SPIRE 及 <KubernetesCSI>CSI 驱动</KubernetesCSI> |
| `podCertificate` | `spiffe.socketDir` 处的投射 Pod 证书与 ClusterTrustBundle（需配置 `spiffe.podCertificateSigner` 与 `spiffe.trustDomain`） | <TechKata>Kata</TechKata> Workspace 或基于 <Kubernetes /> Pod 证书的集群 |
| `none` | 无 | 通过其他机制向网关提供凭据 |

关键联动配置：

- **信任域：** 将占位默认值 `dataPlaneGateway.spiffe.trustDomain`（`cluster.example.com`）替换为实际集群信任域。
- **Manager 信任配置：** 将 `managerConfig.config.dataPlane.gatewaySPIFFEID` 设为网关 SPIFFE ID。使用本 chart 的 `ClusterSPIFFEID` 模板（[`templates/spire-clusterspiffeids.yaml`](../../../../charts/rc/templates/spire-clusterspiffeids.yaml)）时，该 ID 为 `spiffe://<trust domain>/ns/<release namespace>/sa/<release>-data-plane-gateway`。`podCertificate` 模式下还须设置 `managerConfig.config.dataPlane.podCertificateSigner`。
- **`ClusterSPIFFEID` 渲染条件：** 当 `dataPlaneGateway.enabled: true` 且 `dataPlaneGateway.spiffe.clusterSPIFFEIDs.enabled` 或 `spire.enabled` 为 `true` 时，chart 自动为网关及开启 datad 的 <RcWorkspacePod /> 创建 `ClusterSPIFFEID`。
- **`PodCertificateRequest` 签发器：** `dataPlaneGateway.spiffe.pcrSigner.enabled` 部署 SPIRE 签发器，以文件形式向 Kata microVM 下发 X.509 身份证书。

结合同 release 内置 SPIRE 使用 `podCertificate` 模式示例：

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

指标默认通过 HTTPS 在 `:8443` 上暴露，并启用 <Kubernetes /> 认证与鉴权（[可观测性](../guide/operate/observability.md)）。

| 场景 | Values |
| --- | --- |
| 关闭指标 | `metrics.enabled: false`（传入 `--metrics-bind-address=0`） |
| 改用明文 HTTP | `metrics.secure: false`、`metrics.bindAddress: ":8080"`、`metrics.port: 8080` |
| <TechPrometheus /> Operator 采集 | `metrics.serviceMonitor.enabled: true` |

## 可选 subchart {#optional-subcharts}

所有 subchart 默认关闭；通过 `<name>.enabled: true` 启用，并在对应键下传入配置。版本固定于 [`charts/rc/Chart.yaml`](../../../../charts/rc/Chart.yaml)。

| 开关 | 安装内容 | 关联 rc 设置 |
| --- | --- | --- |
| `node-feature-discovery.enabled` | Node Feature Discovery（为<KubernetesNode>节点</KubernetesNode>打上 `feature.node.kubernetes.io/kvm=true` 等标签） | `kata-deploy.nodeSelector` |
| `kata-deploy.enabled` | 在带 `feature.node.kubernetes.io/kvm: "true"` 标签的节点部署 <TechKata>Kata</TechKata> Cloud Hypervisor 运行时（`clh-runtime-rs`）及调优 drop-in | `docker.runtimeClass`、`kata-*` <RcRuntimeDefinition /> |
| `spire.enabled` | SPIRE Server、Controller Manager、Agent 及用于 datad 身份的 `csi.spiffe.io` 驱动 | `dataPlaneGateway.spiffe.*`、`dataPlane.*` |
| `topolvm.enabled` | TopoLVM 节点本地 LVM，支持原始 `Block` 卷与克隆 | `defaults.workspace.storage`、`docker.storageClass` |
| `tns-csi-driver.enabled` | TrueNAS iSCSI / NVMe-oF <KubernetesCSI>CSI 驱动</KubernetesCSI>，支持原始 `Block` 卷 | 同上 |
| `csi-driver-nfs.enabled` | 面向共享文件系统的 NFS CSI 驱动 | 同上 |

chart 默认值已预置 `kata-deploy` shim 参数及 SPIRE agent/CSI 调度规则。SPIRE <KubernetesCRD /> 位于 Helm 原生 `charts/rc/crds/` 目录：Helm 仅在首次安装时创建，不会随升级自动更新。

## 预设 {#presets}

[`charts/rc/examples/`](../../../../charts/rc/examples/) 提供常见集群形态的 values 模板，可直接通过 `-f` 引用并按需调整：

| 文件 | 适用场景 | 主要配置 |
| --- | --- | --- |
| [`values-kind.yaml`](../../../../charts/rc/examples/values-kind.yaml) | 本地 Kind 或单节点开发环境 | 无云依赖、关闭指标与领导者选举、轻量资源、缩短超时、不开启不安全 `runc` 开关的懒启动 <TechDocker />、host-path <KubernetesStorageClass /> |
| [`values-baremetal-kata.yaml`](../../../../charts/rc/examples/values-baremetal-kata.yaml) | 已部署 <TechKata>Kata</TechKata> 的裸金属集群 | Docker 使用 Kata（`kata-clh-runtime-rs`）、原始 `Block` 卷、懒启动 Docker-in-Docker、`podLevelResources: true` |
| [`values-baremetal-full-stack.yaml`](../../../../charts/rc/examples/values-baremetal-full-stack.yaml) | 裸金属单 release 全栈部署 | Node Feature Discovery、`kata-deploy`、SPIRE、`ClusterSPIFFEID`、`PodCertificateRequest` 签发器、`podCertificate` 模式网关、Kata 作为默认 RuntimeClass 并启用 Docker 与 `Block` 存储 |
| [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml) | <TechSysbox /> 搭配 <KubernetesDRA /> GPU | `sysbox-runc` 非特权 Docker-in-Docker、`gpu.mode: DRA`，以及将 GPU 工作负载定向至 GPU 节点的 <RcRuntimeDefinition /> |
| [`values-eks-production.yaml`](../../../../charts/rc/examples/values-eks-production.yaml) | 含 Kata 与 <TechGvisor /> 节点的生产云集群 | 双副本、私有镜像仓库、IAM 角色注解、按运行时灰度发布的 <TechS3 /> 归档、受限 Kopia 资源、`podCertificate` 模式网关、OTLP 导出变量 |

> [!WARNING]
> `values-baremetal-full-stack.yaml` 将 runner、`rc-kube` 与 `env-tools` 镜像固定在 `0.54.0`，且发版流程不会自动更新该文件。使用前请将上述三个镜像标签（及 `defaults.workspace.image`）改为当前 chart 版本。

## CRD 生命周期 {#crd-lifecycle}

chart 将 rc <KubernetesCRD /> 置于 `files/crds/` 并以常规模板渲染（[`templates/crds.yaml`](../../../../charts/rc/templates/crds.yaml)），而非放在 Helm `crds/` 目录中，因此 `helm upgrade` 会同步升级 CRD。CRD 源文件位于 `config/crd/bases/`，发版流程通过 `hack/sync-helm-crds.sh` 同步至 chart 包。

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `crds.enabled` | `true` | 随 release 一并安装与升级 rc CRD。若通过 `kubectl apply --server-side -f config/crd/bases/` 或 GitOps 独立管理 CRD，请设为 `false`。 |
| `crds.keep` | `true` | 为每个 CRD 添加 `helm.sh/resource-policy: keep`，避免 `helm uninstall` 删除 CRD。 |

> [!WARNING]
> 若设为 `crds.keep: false` 后卸载 release，<Kubernetes /> 会删除这些 CRD 以及集群中所有对应自定义资源，包括全部 <RcWorkspace />。

## 卸载 {#uninstall}

```sh
helm uninstall rc --namespace rc-system
```

当 `crds.keep: true` 时，<KubernetesCRD /> 及所有 rc 自定义资源均会保留。仅在确认清除全部 <RcWorkspace /> 时再手动删除 CRD。

## 另请参阅 {#see-also}

- [Helm values 参考](../reference/helm-values.md)：完整配置项与默认值。
- [安装](../guide/deploy/installation.md)：分步安装流程。
- [部署指南](../guide/deploy/README.md)：运行时、存储与特性选型。
- [`charts/rc/README.md`](../../../../charts/rc/README.md)：chart 自带说明。
