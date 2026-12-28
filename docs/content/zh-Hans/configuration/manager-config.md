# rc-manager-config

`rc-manager-config` 是位于 <RcManager>manager</RcManager> <KubernetesNamespace>命名空间</KubernetesNamespace>内的 <KubernetesConfigMap />，在 `config.yaml` 键下存放集群级非机密默认配置（`apiVersion: config.rc.ayaka.io/v1alpha1`）。`rc-controller-manager` 监听该 ConfigMap，严格校验每次变更并在免重启前提下热加载新快照。完整字段、类型与默认值见[字段参考](../reference/manager-config.md)。

文档结构：

| 配置节 | 控制范围 |
| --- | --- |
| `runtime` | <RcRunnerImage>runner 镜像</RcRunnerImage>、`rc-kube` 镜像、<TechLXCFS />、Pod 级资源 |
| `lifecycle` | 启动超时与<RcTemporaryWorkspace>临时 Workspace</RcTemporaryWorkspace> 清理策略 |
| `docker` | <TechDocker>Docker-in-Docker</TechDocker> sidecar |
| `needy` | <RcActor>needy Actor</RcActor>（仅启动时读取） |
| `storageArchive` | 已挂起 home 卷归档至 <TechS3 /> 或 <KubernetesVolumeSnapshot /> |
| `gpu` | 将 `spec.gpu` 映射为扩展资源或 <KubernetesDRA /> claim |
| `dataPlane` | <RcWorkspace /> 内 <RcDatad /> 服务的 SPIFFE 身份 |
| `defaults` | Workspace 与 <RcWorkspaceEnvironment /> 默认值及条件规则 |
| `rollouts` | 按群组与比例生效的灰度覆盖（[渐进式发布](rollouts.md)） |

不包含在 `rc-manager-config` 中的内容：

- **机密凭据：** Schema 不提供机密字段。归档凭据（`RC_ARCHIVE_REPO_PASSWORD_SECRET`、`RC_ARCHIVE_STATIC_ACCESS_KEY_ID`、`RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY`）须通过引用 Kubernetes <KubernetesSecret /> 的环境变量注入。
- **运行时能力与调度放置：** 按运行时声明在 <RcRuntimeDefinition /> 中。

> [!WARNING]
> 切勿在多租户集群中启用 `docker.allowUnsafeDefaultRuntime`。该开关允许在共享宿主机内核的默认 <TechRunc /> 运行时上启动特权 Docker-in-Docker sidecar（[隔离](../guide/operate/security/isolation.md)）。

## 设置文档 {#set-the-document}

### 使用 Helm {#with-helm}

将配置写入 values 文件的 `managerConfig.config` 下，chart 会自动添加 `apiVersion` 并渲染 ConfigMap（[`templates/configmap.yaml`](../../../../charts/rc/templates/configmap.yaml)）：

```yaml
managerConfig:
  config:
    runtime:
      podLevelResources: true
```

执行 `helm upgrade` 生效（[Helm Chart](helm.md#manager-configuration)）。

> [!NOTE]
> Helm 对列表执行整段替换而非合并，因此 `defaults.rules` 或 rollout 中的 `rules` 会替换 chart 默认值里的整条列表（[编写 values 文件](helm.md#write-a-values-file)）。

### 不使用 Helm {#without-helm}

直接创建并通过 `kubectl apply -f` 应用 ConfigMap：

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

rc 的 <RcManager>manager</RcManager> 读取 `--configmap-name`（默认 `rc-manager-config`）和 `--configmap-key`（默认 `config.yaml`）。启用 `--configmap-required` 时，ConfigMap 不存在会阻止 manager 启动。完整示例见 [`config/manager/manager_config.example.yaml`](../../../../config/manager/manager_config.example.yaml)。

### 确认 manager 已接受 {#check-that-the-manager-accepted-it}

```sh
kubectl -n rc-system get events --field-selector involvedObject.name=rc-manager-config
```

- **`ConfigReloaded`：** 文档校验通过并已切换为当前快照。
- **`ConfigReloadFailed`（Warning）：** 文档无效；manager 保持上一个有效快照不变，并在事件消息中指出错误字段。

YAML 解码为严格模式：任意未知键（包括拼写错误）均会导致整份文档被拒，不会静默回退到默认值。

## 以哪个值为准 {#which-value-wins}

rc 的 <RcManager>manager</RcManager> 按优先级从低到高合并四个来源，生成单份快照：

1. 编译进 manager 的内置默认值。
2. `rc-manager-config`（`config.yaml`）。
3. 受支持的 `RC_ARCHIVE_*` 环境变量（仅非机密归档配置）。
4. 显式传入的命令行参数。

仅在命令行显式指定的标志才覆盖下层；保持默认值的标志或上层省略的字段不会覆盖下层取值（源码：[`store.go`](../../../../internal/managerconfig/store.go) 中的 `NewStore` 与 `resolve`，[`options_config.go`](../../../../cmd/rc-manager/options_config.go) 中的 `BuildExplicitOverlay`）。

> [!IMPORTANT]
> Kustomize 清单 [`config/manager/manager.yaml`](../../../../config/manager/manager.yaml) 显式传入了 `--runner-image`、`--windows-runner-image`、`--darwin-runner-image`、`--darwin-workspace-root`、`--lxcfs-dir`、`--rc-kube-image`、`--env-tools-image` 及三个 `--gpu-*-resource` 参数，这些参数优先于 `rc-manager-config`。如需改由 ConfigMap 控制，请移除对应参数。<TechHelm>Helm chart</TechHelm> 不会传入这些参数。

单个 <RcWorkspace /> 综合快照、`defaults`、`rollouts`、<RcRuntimeDefinition /> 与自身 spec 的完整优先级见[单个 Workspace 的优先级](README.md#which-value-wins-for-one-workspace)。

## 修改何时生效 {#when-a-change-takes-effect}

| 变更内容 | 生效效果 |
| --- | --- |
| 任意有效编辑 | 替换活跃快照并发送 `ConfigReloaded` 事件；新建 <RcWorkspace /> 与唤醒流程立即使用新值。 |
| 影响新 <KubernetesPod /> 形态的字段（`runtime`、`docker`、`dataPlane`、`gpu`、`needy.image`、`defaults`） | 将 Workspace 重新入队，不改动运行中的 Pod；新配置在下一个运行时 Pod 创建时生效（如挂起后重新启动）。 |
| 未设 `spec.image` 的 Workspace 解析到的 <RcRunnerImage>runner 镜像</RcRunnerImage> | Workspace 标记 `Outdated=True`（原因 `ImageChangePending`），下次启动时切换至新镜像。 |
| 已启用 <TechDocker /> 或 <RcDatad /> 的 Workspace 涉及 `docker.lazy`、`docker.registryMirror`、`docker.storageVolumeMode` 或 `dataPlane.*` | 改变运行时计划指纹；Workspace 标记为 `Outdated`（原因 `RuntimeDefinitionAdvanced`），按对应 <RcRuntimeDefinition /> 的 `updatePolicy` 空闲替换（`ReplaceWhenIdle`）或固定不动（`Pin`）。 |
| `rollouts` | 在各 Workspace 下次调谐时重新求值。 |
| `needy` | 运行期热加载直接拒绝，维持旧快照不变；修改需重启 manager。 |

源码：[`types.go`](../../../../internal/managerconfig/types.go) 中的 `RuntimeConfigHash`、[`store.go`](../../../../internal/managerconfig/store.go) 中的 `ReloadFromYAML`、[`internal/objects/workspaces/runtime_definition.go`](../../../../internal/objects/workspaces/runtime_definition.go) 中的 `manifestSettings`，以及 [`workspace_types.go`](../../../../apis/kubernetes/workspaces/v1alpha1/workspace_types.go) 中的 `Outdated` 原因。

### 修改 `needy` 设置 {#change-needy-settings}

`needy` 仅在 manager 启动时加载：

1. 排空活跃的 <RcActor />。
2. 更新 `rc-manager-config` 中的 `needy` 节。
3. 重启 manager：`kubectl -n rc-system rollout restart deployment/rc-controller-manager`。
4. 重启执行器 Workspace。

只要 `needy` 字段未变动，其他配置节依然正常热加载。

## 常见任务 {#common-tasks}

### 把 runner 镜像固定到某个版本 {#pin-the-runner-images-to-a-release}

```yaml
runtime:
  runnerImage: ghcr.io/nekomeowww/rc/runner:<version>
  rcKubeImage: ghcr.io/nekomeowww/rc/rc-kube:<version>
  envToolsImage: ghcr.io/nekomeowww/rc/env-tools:<version>
```

使用 <TechHelm>Helm chart</TechHelm> 部署时，默认已将这些镜像固定为当前 chart 版本。

### 安全地开启 Docker-in-Docker {#enable-docker-in-docker-safely}

将启用 <TechDocker /> 的 <RcWorkspace /> 路由至 VM 隔离运行时，并保持 `allowUnsafeDefaultRuntime` 关闭：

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

启用 Docker 且未指定 `spec.runtimeClassName` 的 Workspace 会自动继承 `docker.runtimeClass`。详见 [Docker（DinD）](../guide/deploy/features/docker.md#turn-on-docker-for-the-cluster) 与[选择运行时](../guide/deploy/runtimes/README.md)。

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

所有匹配的规则按列表顺序依次叠加，靠后的规则覆盖靠前的规则。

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

通过引用 <KubernetesSecret /> 的环境变量 `RC_ARCHIVE_REPO_PASSWORD_SECRET` 向 <RcManager>manager</RcManager> 注入 Kopia 仓库密码（<TechHelm /> 中使用 `extraEnvFrom`）。详见[存储与 S3 归档](../guide/operate/storage-archive.md)。

### 为 GPU 使用 DRA {#use-dra-for-gpus}

```yaml
gpu:
  mode: DRA
  dra:
    deviceClassName: gpu.example.com
    driverType: HostDevice
```

`driverType: VFIO` 要求目标运行时声明 GPU 能力为 `vfio`（如 <TechKata>Kata</TechKata>）。详见 [GPU](../guide/deploy/features/gpu.md#dra-claims) 与 [RuntimeDefinition](runtime-definitions.md#capabilities)。

### 为 Workspace 提供 datad 身份 {#give-workspaces-a-data-plane-identity}

```yaml
dataPlane:
  gatewaySPIFFEID: spiffe://cluster.example.com/ns/rc-system/sa/rc-data-plane-gateway
  podCertificateSigner: spiffe.io/spire
```

省略 `podCertificateSigner` 时改用 `csi.spiffe.io` Workload API socket（[Sandbox Gateway 与 mTLS](../guide/operate/security/sandbox-gateway.md)）。

## 查看一次决策 {#inspect-a-decision}

- **Pod 注解：** 查看运行时 <KubernetesPod /> 的 `workspaces.rc.ayaka.io/rollouts` 注解，确认命中的 rollout 规则与 `defaults.rules`（[渐进式发布](rollouts.md#inspect-decisions)）。
- **Workspace 状态：** 查看 <RcWorkspace /> 的 `status.runtime`，确认生效的 <RcRuntimeDefinition /> 与已启用的 Feature。
- **集群审计：** 运行 `rcctl doctor` 校验 `rc-manager-config` 与 RuntimeDefinition（[Doctor](../guide/operate/doctor.md)）。

在 <TechGo /> 中，单次求值应始终基于同一份快照：

```go
snapshot := store.Current()
inputs := snapshot.Sources("runtime.runnerImage")
target := snapshot.Resolved().ForWorkspace(workspace)
image := target.RunnerImage()
winner := image.Source()
assignments := image.Attributions()
```

- `inputs` 列出提供该字段的所有 manager 配置层。
- `assignments` 按优先级从低到高列出全部命中来源（含 rollout 规则名与分桶），读取时不重复执行 CEL。
- 检查单条默认规则时，可调用 [`defaults.go`](../../../../internal/managerconfig/defaults.go) 中的 `DefaultsConfig.ResolveWorkspaceLayers` 或 `ResolveEnvLayers`。

## 另请参阅 {#see-also}

- [rc-manager-config 字段](../reference/manager-config.md)：完整字段、类型、默认值、标志与环境变量。
- [配置](README.md)：配置层级与单个 Workspace 优先级。
- [渐进式发布](rollouts.md)：`rollouts` 与 `defaults.rules`。
- [Manager ConfigMap 热加载设计](../../../design/manager-configmap-hot-reload.md)
