# 渐进式发布

`rc-manager-config` 中的 `rollouts` 节通过有序规则（按 <KubernetesRuntimeClass />、<KubernetesNamespace>命名空间</KubernetesNamespace>、标签、注解、CEL 表达式或稳定百分比）为单个 <RcWorkspace /> 选择运行时、存储、<TechDocker /> 与归档配置。由于 <RcManager>manager</RcManager> 热加载 <KubernetesConfigMap />，调整 rollout 无需重启 `rc-controller-manager`，也不会驱逐运行中的 Workspace。

典型场景包括金丝雀发布、A/B 对比，以及在多运行时集群中按 RuntimeClass 差异化路由配置。完整字段见[字段参考](../reference/manager-config.md#rollouts)。

## 前提条件 {#prerequisites}

- 已部署包含 `rc-manager-config` 的 rc（<TechHelm>Helm chart</TechHelm> 默认创建）。
- 需对比不同变体指标时：接入 `rc-controller-manager` [指标](../guide/operate/observability.md)。

## 如何选出一个值 {#how-a-value-is-chosen}

```yaml
rollouts:
  <flag>:
    default: <value>          # optional
    rules:
      - name: <rule-name>
        <matchers>
        value: <value>
```

对每个 <RcWorkspace /> 与每个 rollout 标志，控制器按以下顺序取首个生效值：

1. Workspace spec 中的显式字段（若存在，如 `spec.image` 覆盖 `rollouts.runnerImage`，`spec.storage.volumeMode` 覆盖 `rollouts.homeVolumeMode`）。
2. `rules` 列表中按序首条匹配的规则。
3. 该标志的 `default`。
4. 应用 `defaults` 后的 `rc-manager-config` 基础字段（如 `defaults.workspace.image` → `runtime.runnerImage`）。

求值规则（[`rollout.go`](../../../../internal/managerconfig/rollout.go) 中的 `ResolveForWorkspaceWithDefaults` 与 `selectValue`）：

- **逻辑与：** 规则内所有已设匹配器均须满足；不含匹配器的规则匹配全部 Workspace。
- **列表内名称唯一：** 每条规则须在所属标志的 `rules` 列表内拥有唯一 `name`（重复将导致整份文档被拒；不同标志间可复用名称）。
- **晚于 `defaults` 求值：** `matchRuntimeClasses` 看到的是 `defaults` 或 `docker.runtimeClass` 赋值后的 <KubernetesRuntimeClass />。
- **下一 Pod 生效：** 运行中的 <KubernetesPod /> 维持原值；变更在 Workspace 下次创建运行时 Pod 时生效。

## rollout 标志 {#rollout-flags}

| 分组 | 标志 | 覆盖字段 | 取值 |
| --- | --- | --- | --- |
| 运行时与镜像 | `runnerImage` | `runtime.runnerImage` | 镜像引用 |
| | `rcKubeImage` | `runtime.rcKubeImage` | 镜像引用 |
| | `lxcfsDir` | `runtime.lxcfsDir` | 绝对路径；`""` 禁用 <TechLXCFS /> |
| 存储与 Docker | `homeVolumeMode` | <RcWorkspace /> 未设置时的 home 卷模式 | `Filesystem`、`Block` |
| | `dockerDinDImage` | `docker.dindImage` | 镜像引用 |
| | `dockerStorageVolumeMode` | `docker.storageVolumeMode` | `filesystem`、`block` |
| | `features.dockerLazy` | `docker.lazy` | `true`、`false` |
| 归档 | `archiveKopiaImage` | `storageArchive.kopia.image` | 镜像引用 |
| | `archiveFormat` | `storageArchive.format` | `kopia`、`ext4-block`、`volume-snapshot` |
| | `archiveRestoreMode` | `storageArchive.restoreMode` | `pod`、`job` |
| | `archiveRestoreParallel` | `storageArchive.restoreParallel` | 正整数 |
| | `archiveAfterSuspended` | `storageArchive.afterSuspended` | 非负时长（如 `24h`） |

`features` 接受任意键名，当前仅消费 `features.dockerLazy`。

## 规则匹配器 {#rule-matchers}

`rollouts.<flag>.rules[]` 与 `defaults.rules[]` 复用同一套匹配器字段：

| 字段 | 匹配规则 |
| --- | --- |
| `name`（必填） | 不参与过滤；写入指标与 <KubernetesPod /> 注解的稳定规则标识 |
| `matchRuntimeClasses` | 对生效 <KubernetesRuntimeClass /> 执行 glob 匹配（<TechGo /> `path.Match`，如 `["kata-*"]`、`["gvisor"]`） |
| `matchNamespaces` | 对 <RcWorkspace /> <KubernetesNamespace>命名空间</KubernetesNamespace>执行 glob 匹配（如 `["canary-*"]`） |
| `matchLabels` | Workspace 上精确匹配的标签键值对 |
| `matchAnnotations` | Workspace 上精确匹配的注解键值对 |
| `when` | CEL 布尔表达式（开销上限 `1000`）；可用变量：`name`、`uid`、`runtimeClass`、`labels`、`annotations`、`hasGPU`、`hasResourceClaims`，以及含 `namespace` 的 map `workspace` / `env`。编译失败将拒绝整份文档。 |
| `percentage`（`0`–`100`） | 在通过其余匹配器的 Workspace 中取确定性比例；省略等价于 `100` |
| `bucketBy` | `percentage` 哈希键：`workspace.uid`（默认）、`workspace.name`、`namespace`、`label:<key>` 或 `annotation:<key>`。缺失指定标签或注解时回退至 UID。 |

### `percentage` 如何工作 {#how-percentage-works}

控制器对标志名与 `bucketBy` 键计算 64 位 FNV-1a 哈希并取模 100（[`rollout.go`](../../../../internal/managerconfig/rollout.go) 中的 `deterministicBucket`），为每个 Workspace 分配 `0`–`99` 的分桶；分桶小于 `percentage` 即命中规则。

- **单调扩量：** 将 `percentage` 从 `10` 调至 `25` 时，原 10% 群体保持命中并平滑扩展。
- **按标志独立：** 标志名参与哈希计算，因此 `runnerImage` 的 `percentage: 10` 与 `rcKubeImage` 的 `percentage: 10` 命中集合不同。如需对同一群体联动多个标志，请改用 `matchLabels`、`matchNamespaces` 或 `when`。
- **群体分桶：** `bucketBy: namespace` 将整个命名空间划入同一分桶；`bucketBy: label:<key>` 按标签值分组。

## 编写金丝雀规则 {#write-a-canary-rule}

向 `canary-*` <KubernetesNamespace>命名空间</KubernetesNamespace>中 10% 的 <RcWorkspace /> 推送新 <RcRunnerImage>runner 镜像</RcRunnerImage>：

```yaml
managerConfig:
  config:
    rollouts:
      runnerImage:
        rules:
          - name: canary-runner-10pct
            matchNamespaces: ["canary-*"]
            percentage: 10
            bucketBy: workspace.uid
            value: ghcr.io/nekomeowww/rc/runner:<canary-version>
```

不使用 <TechHelm /> 时，将同一 `rollouts` 节直接写入 `rc-manager-config` 的 `config.yaml` 键。

<details>
<summary>完整示例：按运行时路由与金丝雀发布</summary>

```yaml
managerConfig:
  config:
    rollouts:
      homeVolumeMode:
        default: Filesystem
        rules:
          - name: kata-virtio-blk
            matchRuntimeClasses: ["kata-*"]
            value: Block
      archiveFormat:
        default: kopia
        rules:
          - name: kata-ext4-block
            matchRuntimeClasses: ["kata-*"]
            value: ext4-block
      archiveRestoreMode:
        default: pod
        rules:
          - name: gvisor-native-runc-restore
            matchRuntimeClasses: ["gvisor"]
            value: job
      lxcfsDir:
        rules:
          - name: disable-on-kata-and-gvisor
            matchRuntimeClasses: ["kata-*", "gvisor"]
            value: ""
          - name: opt-out-via-label
            when: '"rc.ayaka.io/disable-lxcfs" in labels && labels["rc.ayaka.io/disable-lxcfs"] == "true"'
            value: ""
      runnerImage:
        rules:
          - name: canary-runner-10pct
            matchNamespaces: ["canary-*"]
            matchLabels:
              tier: canary
            percentage: 10
            bucketBy: workspace.uid
            value: ghcr.io/nekomeowww/rc/runner:<canary-version>
      features:
        dockerLazy:
          default: true
```

</details>

## 安全地发布一项修改 {#roll-out-a-change-safely}

1. **圈定灰度范围：** 添加由 `matchNamespaces: ["canary-*"]`、`matchLabels: {tier: canary}` 或 `percentage: 5` 限定的规则，通过 `helm upgrade` 或 `kubectl apply` 下发。
2. **确认热加载：** 检查 `rc-manager-config` 上的 `ConfigReloaded` 事件（[事件](#events)）。
3. **验证归因与健康度：** 创建或唤醒金丝雀 <RcWorkspace />，查看其 <KubernetesPod /> 的 `workspaces.rc.ayaka.io/rollouts` 注解，并监控 `rc.workspace.starts`、`rc.workspace.start.duration` 与 `rc.workspace.suspend.duration`。
4. **逐步扩量：** 提高 `percentage`（`10` → `25` → `50` → `100`），或将新值提升至标志的 `default`（或基础字段）后移除临时规则。
5. **按需回滚：** 删除规则或设置 `percentage: 0`。热加载完成后，新建与唤醒的 Workspace 恢复旧值；金丝雀期间创建的 Pod 保持原配置直至下次重建。

## 查看决策 {#inspect-decisions}

### Pod 注解 {#pod-annotation}

创建运行时 <KubernetesPod /> 或预热 Pod 时，控制器将由规则产生的决策以 JSON map 写入 `workspaces.rc.ayaka.io/rollouts`（[`rollout.go`](../../../../internal/managerconfig/rollout.go) 中的 `rolloutRecorder.record`）：

- **镜像标志**（`runnerImage`、`rcKubeImage`、`dockerDinDImage`、`archiveKopiaImage`）：记录 `<rule-name>`。
- **其他标志：** 记录 `<rule-name>=<value>`。
- **`defaults`：** 逗号分隔的命中 `defaults.rules` 列表。
- **回退项：** 回退至 `default` 或基础字段的标志不写入注解。

```sh
kubectl -n <namespace> get pod <pod> \
  -o jsonpath='{.metadata.annotations.workspaces\.rc\.ayaka\.io/rollouts}'
```

示例输出：

```json
{"defaults":"kata-block-defaults","features.dockerLazy":"canary-lazy=true","homeVolumeMode":"kata-virtio-blk=Block","runnerImage":"canary-runner-10pct"}
```

### 事件 {#events}

- **`ConfigReloaded`：** 新规则已校验生效。
- **`ConfigReloadFailed`：** 键名、取值或 CEL 表达式非法，<RcManager>manager</RcManager> 保留上一份有效配置（[确认 manager 已接受](manager-config.md#check-that-the-manager-accepted-it)）。

### 指标 {#metrics}

rc 的 manager 通过 `rc.manager.rollout.evaluations` 统计每次求值，附带属性 `flag`、`rule`（未命中任何规则时为 `default`）与 `variant`。结合金丝雀与基线群体的 `rc.workspace.starts` 及 `rc.workspace.start.duration` 进行效果评估（[可观测性](../guide/operate/observability.md)）。

## 渐进式发布与预热池 {#rollouts-and-warm-pools}

在预热空闲 <KubernetesPod /> 时，<RcWorkspaceWarmPool /> 基于自身元数据求值 `rollouts`，并在每个预热 Pod 上记录 `workspaces.rc.ayaka.io/rollouts` 与模板哈希。

- **模板变更：** 若 rollout 改变了预热池解析出的配置（如 `runnerImage`、`homeVolumeMode`、`features.dockerLazy`），模板哈希随之更新，控制器自动替换空闲预热 Pod。
- **已认领 Pod：** 已被 Workspace 认领的 Pod 保持创建时的配置不变。

> [!WARNING]
> 在使用 `WorkspaceWarmPool` 的<KubernetesNamespace>命名空间</KubernetesNamespace>中，切勿按 `workspace.uid` 或 `workspace.name` 分桶。预热 Pod 在被 <RcWorkspace /> 认领前共享同一预热池模板，无法按单 Workspace 拆分比例。请改用 `matchRuntimeClasses`、`matchNamespaces`、`matchLabels` 或 `bucketBy: namespace`。

配置方法与限制见[预热池](../guide/operate/warm-pools.md)。

## 另请参阅 {#see-also}

- [rc-manager-config](manager-config.md)：文档设置与热加载机制。
- [字段参考](../reference/manager-config.md#rollouts)：完整 rollout 字段说明。
- [镜像仓库与升级](../guide/operate/registries-and-upgrades.md)：升级 rc 本身。
