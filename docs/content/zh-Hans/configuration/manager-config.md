# rc-manager-config

本页说明如何设置、修改和检查 `rc-manager-config`，即 rc <RcManager>manager</RcManager> 的集群级配置文档。每个字段及其类型和默认值见[字段参考](../reference/manager-config.md)。

`rc-manager-config` 是 manager <KubernetesNamespace>命名空间</KubernetesNamespace>中的一个 ConfigMap。它的 `config.yaml` 键保存一份带有 `apiVersion: config.rc.ayaka.io/v1alpha1` 的 YAML 文档。manager（`rc-controller-manager`）监听这个 ConfigMap，校验文档，并在不重启的情况下重新加载它。

该文档保存非机密的集群级默认值：

| 部分 | 控制内容 |
| --- | --- |
| `runtime` | <RcRunnerImage>runner 镜像</RcRunnerImage>、`rc-kube` 镜像、<TechLXCFS />、Pod 级资源 |
| `lifecycle` | 启动超时和<RcTemporaryWorkspace>临时 Workspace</RcTemporaryWorkspace> 的清理 |
| `docker` | <TechDocker>Docker-in-Docker</TechDocker> sidecar |
| `needy` | <RcActor>needy Actor</RcActor>（仅在启动时读取） |
| `storageArchive` | 把已挂起的 home 归档到 <TechS3 /> 或 <KubernetesVolumeSnapshot /> |
| `gpu` | `spec.gpu` 如何转换为扩展资源或 <KubernetesDRA /> claim |
| `dataPlane` | <RcWorkspace /> 中 <RcDatad /> 服务器的 SPIFFE 身份 |
| `defaults` | Workspace 和 <RcWorkspaceEnvironment /> 的默认值，以及条件规则 |
| `rollouts` | 部分字段按群组和百分比设置的值（[渐进式发布](rollouts.md)） |

该文档不保存的内容：

- **Secret。** schema 中没有对应的字段。请把归档凭据（`RC_ARCHIVE_REPO_PASSWORD_SECRET`、`RC_ARCHIVE_STATIC_ACCESS_KEY_ID`、`RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`）作为来自 Kubernetes <KubernetesSecret /> 的环境变量传入。
- **运行时能力和放置。** 它们位于 <RcRuntimeDefinition /> 中。

> [!WARNING]
> 不要在多租户集群中开启 `docker.allowUnsafeDefaultRuntime`。它允许在默认的 `runc` 运行时上运行特权 Docker-in-Docker sidecar，而 `runc` 与宿主机共享内核。见[隔离](../guide/operate/security/isolation.md)。

## 设置文档 {#set-the-document}

### 使用 Helm {#with-helm}

把文档放在 values 文件的 `managerConfig.config` 下。chart 会添加 `apiVersion` 并渲染 ConfigMap（[`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)）。

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
```

然后运行 `helm upgrade`。见 [Helm Chart](helm.md#manager-configuration)。

> [!NOTE]
> Helm 替换列表而不是合并它们，所以 `defaults.rules` 或某个 rollout 的 `rules` 这样的列表会替换 chart 默认值中的整个列表。见[编写 values 文件](helm.md#write-a-values-file)。

### 不使用 Helm {#without-helm}

自己创建 ConfigMap：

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

用 `kubectl apply -f` 应用它。<RcManager>manager</RcManager> 读取由 `--configmap-name`（默认 `rc-manager-config`）指定的 ConfigMap 和由 `--configmap-key`（默认 `config.yaml`）指定的键。设置 `--configmap-required` 时，manager 在 ConfigMap 存在之前不会启动。完整示例见 [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml)。

### 确认 manager 已接受 {#check-that-the-manager-accepted-it}

```sh
kubectl -n rc-system get events --field-selector involvedObject.name=rc-manager-config
```

- `ConfigReloaded`：manager 已校验整个文档，现在正在使用它。
- `ConfigReloadFailed`（Warning）：文档无效。manager 保留之前有效的快照。事件消息会指出出错的字段。

解码是严格的。未知的键（例如拼写错误）会让整个文档失败，所以拼写错误不会在没有提示的情况下悄悄回退到默认值。

## 以哪个值为准 {#which-value-wins}

manager 把四个来源合并为一份快照，优先级从低到高：

1. 编译进 <RcManager>manager</RcManager> 的内置默认值。
2. 本文档。
3. 受支持的 `RC_ARCHIVE_*` 环境变量（仅限非机密的归档设置）。
4. 在 manager 上设置的命令行标志。

只有出现在命令行上的标志才算数。保持默认值的标志不会覆盖本文档。较高层级省略某个字段时，较低层级的值保持不变。来源：[`store.go`](../../../../internal/managerconfig/store.go) 中的 `NewStore` 和 `resolve`，以及 [`options_config.go`](../../../../cmd/rc-manager/options_config.go) 中的 `BuildExplicitOverlay`。

> [!IMPORTANT]
> Kustomize 清单 [`config/manager/manager.yaml`](../../../../config/manager/manager.yaml) 传入了 `--runner-image`、`--windows-runner-image`、`--darwin-runner-image`、`--darwin-workspace-root`、`--lxcfs-dir`、`--rc-kube-image`、`--env-tools-image` 以及三个 `--gpu-*-resource` 标志。这些标志优先于本文档。如果希望由本文档控制同一字段，请删除对应的标志。<TechHelm>Helm chart</TechHelm> 不传入它们。

随后，对每个 <RcWorkspace />，控制器把快照与 `defaults`、`rollouts`、<RcRuntimeDefinition /> 和 Workspace spec 组合起来。[单个 Workspace 以哪个值为准](README.md#which-value-wins-for-one-workspace)给出了每个值的顺序。

## 修改何时生效 {#when-a-change-takes-effect}

| 修改 | 效果 |
| --- | --- |
| 任何有效的编辑 | 替换快照并发出 `ConfigReloaded`。新的 <RcWorkspace /> 和唤醒操作使用新值。 |
| 影响新 <KubernetesPod /> 形态的字段（`runtime`、`docker`、`dataPlane`、`gpu`、`needy.image`、`defaults`） | <RcManager>manager</RcManager> 把 Workspace 重新加入队列。运行中的 Pod 不会被修改。新值应用到每个 Workspace 的下一个运行时 Pod，例如在一次挂起和启动之后。 |
| 未设置 `spec.image` 的 Workspace 会得到的 <RcRunnerImage>runner 镜像</RcRunnerImage> | Workspace 报告 `Outdated=True`，原因为 `ImageChangePending`，并在下次启动时切换到新镜像。 |
| 对使用 <TechDocker /> 或 <RcDatad /> 的 Workspace 修改 `docker.lazy`、`docker.registryMirror`、`docker.storageVolumeMode` 或 `dataPlane.*` | 这些值是运行时计划指纹的一部分。Workspace 变为 `Outdated`，原因为 `RuntimeDefinitionAdvanced`，并遵循其 <RcRuntimeDefinition /> 的 `updatePolicy`：在空闲时替换，或保持不变（`Pin`）。 |
| `rollouts` | 在每个 Workspace 下一次调谐时重新计算。 |
| `needy` | manager 运行期间会被拒绝。之前的快照保持生效。要修改 `needy`，请重启 manager。 |

来源：[`types.go`](../../../../internal/managerconfig/types.go) 中的 `RuntimeConfigHash`、[`store.go`](../../../../internal/managerconfig/store.go) 中的 `ReloadFromYAML`、[`internal/objects/workspaces/runtime_definition.go`](../../../../internal/objects/workspaces/runtime_definition.go) 中的 `manifestSettings`，以及 [`workspace_types.go`](../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go) 中的 Outdated 原因。

### 修改 `needy` 设置 {#change-needy-settings}

`needy` 只在 manager 启动时生效：

1. 排空活动的 <RcActor />。
2. 修改文档中的 `needy`。
3. 重启 manager：`kubectl -n rc-system rollout restart deployment/rc-controller-manager`。
4. 重启执行器 Workspace。

只要编辑没有改动 `needy`，其他部分仍会热加载。

## 常见任务 {#common-tasks}

### 把 runner 镜像固定到某个版本 {#pin-the-runner-images-to-a-release}

```yaml
runtime:
  runnerImage: ghcr.io/nekomeowww/rc/runner:<version>
  rcKubeImage: ghcr.io/nekomeowww/rc/rc-kube:<version>
  envToolsImage: ghcr.io/nekomeowww/rc/env-tools:<version>
```

Helm chart 已经把这些设为 chart 的版本。

### 安全地开启 Docker-in-Docker {#enable-docker-in-docker-safely}

把使用 <TechDocker /> 的 <RcWorkspace /> 路由到 VM 隔离的运行时，并保持不安全开关关闭：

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

开启 Docker 且未设置 `spec.runtimeClassName` 的 Workspace 会得到 `docker.runtimeClass`。[Docker（DinD）](../guide/deploy/features/docker.md#turn-on-docker-for-the-cluster)说明了每个 `docker` 字段，[选择运行时](../guide/deploy/runtimes/README.md)对比了各运行时。

### 设置默认存储，并按运行时覆盖 {#set-default-storage-with-an-override-per-runtime}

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

每条匹配的规则都会按列表顺序应用。后面的规则可以覆盖前面的规则。

### 开启 S3 归档 {#turn-on-s3-archiving}

```yaml
storageArchive:
  clusterName: example-cluster
  bucket: example-workspace-archives
  region: us-east-1
  accessRoleARN: arn:aws:iam::123456789012:role/example-archive
  afterSuspended: 24h
  format: kopia
```

把 Kopia 仓库密码以 `RC_ARCHIVE_REPO_PASSWORD_SECRET` 的形式从 <KubernetesSecret /> 传给 <RcManager>manager</RcManager>。使用 <TechHelm /> 时，用 `extraEnvFrom`。见[存储与 S3 归档](../guide/operate/storage-archive.md)。

### 为 GPU 使用 DRA {#use-dra-for-gpus}

```yaml
gpu:
  mode: DRA
  dra:
    deviceClassName: gpu.example.com
    driverType: HostDevice
```

`driverType: VFIO` 需要一个 GPU 能力为 `vfio` 的运行时，例如 <TechKata>Kata</TechKata>。见 [GPU](../guide/deploy/features/gpu.md#dra-claims) 和 [RuntimeDefinition](runtime-definitions.md#capabilities)。

### 为 Workspace 提供 datad 身份 {#give-workspaces-a-data-plane-identity}

```yaml
dataPlane:
  gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
  podCertificateSigner: spiffe.io/spire
```

把 `podCertificateSigner` 留空，则改用 `csi.spiffe.io` socket。见 [Sandbox Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)。

## 查看一次决策 {#inspect-a-decision}

要查看一个 <RcWorkspace /> 得到了什么以及原因：

- 读取它的运行时 <KubernetesPod /> 上的 `workspaces.rc.ayaka.io/rollouts`。它列出了匹配的 rollout 规则和 `defaults.rules`。见[渐进式发布](rollouts.md#inspect-decisions)。
- 读取 Workspace 上的 `status.runtime`，查看生效的 <RcRuntimeDefinition /> 和已开启的 Feature。
- 运行 `rcctl doctor`，审计 <RcManager>manager</RcManager> 配置和 RuntimeDefinition。见 [Doctor](../guide/operate/doctor.md)。

在 <TechGo /> 中，整个计算过程只读取一份快照：

```go
snapshot := store.Current()
inputs := snapshot.Sources("runtime.runnerImage")
target := snapshot.Resolved().ForWorkspace(workspace)
image := target.RunnerImage()
winner := image.Source()
assignments := image.Attributions()
```

`inputs` 列出提供该字段的 manager 层级。`assignments` 按从低到高的顺序列出所有符合条件的来源，包括 rollout 规则名称和分桶。读取这个列表不会再次计算 CEL。要查看单条默认规则，请使用 [`defaults.go`](../../../../internal/managerconfig/defaults.go) 中的 `DefaultsConfig.ResolveWorkspaceLayers` 或 `ResolveEnvLayers`。

## 另请参阅 {#see-also}

- [rc-manager-config 字段](../reference/manager-config.md)：每个字段、类型、默认值、标志和环境变量。
- [配置](README.md)：所有配置层级，以及单个 Workspace 以哪个值为准。
- [渐进式发布](rollouts.md)：`rollouts` 和 `defaults.rules`。
- [Manager ConfigMap 热加载设计](../../../design/manager-configmap-hot-reload.md)
