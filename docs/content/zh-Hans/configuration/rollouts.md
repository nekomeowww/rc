# 渐进式发布

本页说明如何先为一组 <RcWorkspace /> 修改运行时、存储、<TechDocker /> 或归档设置，检查结果，然后扩大范围或撤销修改。

**rollout** 是 `rc-manager-config` 中为每个 Workspace 选择一个值的部分。**rollout 标志**是一项可以渐进式发布的设置，例如 `runnerImage`。每个标志有一组有序的**规则**。规则按 <KubernetesRuntimeClass />、<KubernetesNamespace>命名空间</KubernetesNamespace>、标签、注解、CEL 表达式或稳定的百分比选择 Workspace。<RcManager>manager</RcManager> 会热加载 <KubernetesConfigMap />，所以修改 rollout 时无需重启 `rc-controller-manager`，也不会驱逐运行中的 Workspace。

rollout 可用于金丝雀发布、A/B 对比，以及在混合集群中按运行时路由设置。每个字段见[字段参考](../reference/manager-config.md#rollouts)。

## 前提条件 {#prerequisites}

- 已安装 rc 并带有 `rc-manager-config`。<TechHelm>Helm chart</TechHelm> 会创建它。
- 要对比不同变体：`rc-controller-manager` 的[指标](../guide/operate/observability.md)。

## 如何选出一个值 {#how-a-value-is-chosen}

每个标志的写法如下：

```yaml
rollouts:
  <flag>:
    default: <value>          # optional
    rules:
      - name: <rule-name>
        <matchers>
        value: <value>
```

对每个 <RcWorkspace /> 和每个标志，控制器取以下各项中第一个适用的：

1. Workspace spec 上的显式字段（如果存在）。例如，`spec.image` 优先于 `rollouts.runnerImage`，`spec.storage.volumeMode` 优先于 `rollouts.homeVolumeMode`。
2. `rules` 中按列表顺序第一条匹配的规则。
3. 该标志的 `default`。
4. 应用 `defaults` 之后 `rc-manager-config` 中的基础字段。例如，`runnerImage` 回退到 `defaults.workspace.image`，再回退到 `runtime.runnerImage`。

规则的工作方式：

- 一条规则上的所有匹配器都必须匹配（逻辑与）。没有匹配器的规则匹配所有 Workspace。
- 每条规则都需要一个在其列表内唯一的 `name`。重复的名称会导致整个文档被拒绝。同一个名称可以出现在不同的标志中。
- 控制器在 `defaults` 之后计算 rollout。所以 `matchRuntimeClasses` 看到的是 `defaults` 或 `docker.runtimeClass` 赋给 Workspace 的 RuntimeClass。
- 新值在控制器创建下一个运行时 Pod 时到达 Workspace。运行中的 Pod 保留它的值。

来源：[`rollout.go`](../../../../internal/managerconfig/rollout.go) 中的 `ResolveForWorkspaceWithDefaults` 和 `selectValue`。

## rollout 标志 {#rollout-flags}

| 分组 | 标志 | 覆盖 | 取值 |
| --- | --- | --- | --- |
| 运行时和镜像 | `runnerImage` | `runtime.runnerImage` | 镜像引用 |
| | `rcKubeImage` | `runtime.rcKubeImage` | 镜像引用 |
| | `lxcfsDir` | `runtime.lxcfsDir` | 绝对路径；`""` 关闭 <TechLXCFS /> |
| 存储和 Docker | `homeVolumeMode` | <RcWorkspace /> 未设置时的 home 卷模式 | `Filesystem`、`Block` |
| | `dockerDinDImage` | `docker.dindImage` | 镜像引用 |
| | `dockerStorageVolumeMode` | `docker.storageVolumeMode` | `filesystem`、`block` |
| | `features.dockerLazy` | `docker.lazy` | `true`、`false` |
| 归档 | `archiveKopiaImage` | `storageArchive.kopia.image` | 镜像引用 |
| | `archiveFormat` | `storageArchive.format` | `kopia`、`ext4-block`、`volume-snapshot` |
| | `archiveRestoreMode` | `storageArchive.restoreMode` | `pod`、`job` |
| | `archiveRestoreParallel` | `storageArchive.restoreParallel` | 正整数 |
| | `archiveAfterSuspended` | `storageArchive.afterSuspended` | 非负时长，例如 `24h` |

`features` 接受任何名称，但目前只读取 `features.dockerLazy`。

## 规则匹配器 {#rule-matchers}

`rollouts.<flag>.rules[]` 和 `defaults.rules[]` 使用相同的匹配器：

| 字段 | 匹配内容 |
| --- | --- |
| `name`（必填） | 不参与匹配。稳定的规则名称，记录在指标和 <KubernetesPod /> 注解中。 |
| `matchRuntimeClasses` | 对生效 <KubernetesRuntimeClass /> 进行匹配的 glob 模式（<TechGo /> `path.Match`），例如 `["kata-*"]` 或 `["gvisor"]`。 |
| `matchNamespaces` | 对 <RcWorkspace /> <KubernetesNamespace>命名空间</KubernetesNamespace>进行匹配的 glob 模式，例如 `["canary-*"]`。 |
| `matchLabels` | Workspace 上精确匹配的标签键值对。 |
| `matchAnnotations` | Workspace 上精确匹配的注解键值对。 |
| `when` | 一个 CEL 布尔表达式，开销上限为 `1000`。变量：`name`、`uid`、`runtimeClass`、`labels`、`annotations`、`hasGPU`、`hasResourceClaims`，以及同样包含 `namespace` 的 map `workspace` 和 `env`。编译错误会导致整个文档被拒绝。 |
| `percentage`（`0` 到 `100`） | 通过其他匹配器的 Workspace 中一个稳定的比例。省略表示全部。 |
| `bucketBy` | `percentage` 进行哈希的键：`workspace.uid`（默认）、`workspace.name`、`namespace`、`label:<key>` 或 `annotation:<key>`。缺少对应的标签或注解时回退到 UID。 |

### `percentage` 如何工作 {#how-percentage-works}

控制器用 64 位 FNV-1a 对标志名称和 `bucketBy` 键进行哈希，并对结果取模 100。这样每个 Workspace 会得到一个 `0` 到 `99` 的分桶。分桶小于 `percentage` 时规则匹配。来源：[`rollout.go`](../../../../internal/managerconfig/rollout.go) 中的 `deterministicBucket`。

由此可得：

- **稳定。** 同一个 Workspace 每次计算都得到同一个分桶。把 `percentage` 从 `10` 提高到 `25` 会保留最初的 10%，再加入更多。
- **按标志区分。** 标志名称是哈希的一部分。`runnerImage` 上的 `percentage: 10` 和 `rcKubeImage` 上的 `percentage: 10` 会选中不同的 Workspace。要为同一个群组修改多个标志，请用 `matchLabels`、`matchNamespaces` 或 `when` 选中它，而不是使用相同的百分比。
- **可分组。** `bucketBy: namespace` 把一个命名空间中的所有 Workspace 放进同一个分桶。`bucketBy: label:<key>` 把共享同一标签值的 Workspace 分到一组。

## 编写金丝雀规则 {#write-a-canary-rule}

这条规则把新的 <RcRunnerImage>runner 镜像</RcRunnerImage>交给 `canary-*` <KubernetesNamespace>命名空间</KubernetesNamespace>中 10% 的 <RcWorkspace />：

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

不使用 <TechHelm /> 时，把同样的 `rollouts` 部分放进 <KubernetesConfigMap /> 的 `config.yaml` 键中。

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

1. **以一个小群组为目标。** 添加一条用 `matchNamespaces: ["canary-*"]` 或 `matchLabels: {tier: canary}` 限定范围的规则，或者使用 `percentage: 5`。通过 `helm upgrade` 或对 `rc-manager-config` 执行 `kubectl apply` 应用它。
2. **检查重新加载。** 查看 <KubernetesConfigMap /> 上的 `ConfigReloaded` 事件（见[事件](#events)）。
3. **检查归因和健康状况。** 创建或唤醒一个金丝雀 <RcWorkspace />。读取其 <KubernetesPod /> 上的 `workspaces.rc.ayaka.io/rollouts` 注解。观察 `rc.workspace.starts`、`rc.workspace.start.duration` 和 `rc.workspace.suspend.duration`。
4. **扩大范围。** 提高 `percentage`（`10`、`25`、`50`、`100`）。或者把该值移到标志的 `default`（或基础字段）中，并删除临时规则。
5. **必要时撤销。** 回退规则，或设置 `percentage: 0`。重新加载后，新的 Workspace 和唤醒操作重新使用旧值。金丝雀期间创建的 Pod 会保留金丝雀值，直到它们的下一个 Pod。

## 查看决策 {#inspect-decisions}

### Pod 注解 {#pod-annotation}

控制器创建运行时 <KubernetesPod /> 或预热 Pod 时，会把来自规则的决策写入注解 `workspaces.rc.ayaka.io/rollouts`。它的值是一个从标志到决策的 JSON map：

- 对于镜像标志（`runnerImage`、`rcKubeImage`、`dockerDinDImage`、`archiveKopiaImage`），决策是规则名称。
- 对于其他标志，决策是 `<rule-name>=<value>`。
- 键 `defaults` 列出匹配的 `defaults.rules`，以逗号连接。

回退到 `default` 或基础字段的标志不会被列出。

```sh
kubectl -n <namespace> get pod <pod> \
  -o jsonpath='{.metadata.annotations.workspaces\.rc\.ayaka\.io/rollouts}'
```

示例输出：

```json
{"defaults":"kata-block-defaults","features.dockerLazy":"canary-lazy=true","homeVolumeMode":"kata-virtio-blk=Block","runnerImage":"canary-runner-10pct"}
```

来源：[`rollout.go`](../../../../internal/managerconfig/rollout.go) 中的 `rolloutRecorder.record`。

### 事件 {#events}

ConfigMap 上的 `ConfigReloaded` 表示新规则已生效。`ConfigReloadFailed` 表示某个键、值或 CEL 表达式无效，<RcManager>manager</RcManager> 保留最后一份有效的配置。[确认 manager 已接受](manager-config.md#check-that-the-manager-accepted-it)说明了如何读取这些事件。

### 指标 {#metrics}

manager 在 `rc.manager.rollout.evaluations` 中统计每一次计算，属性为 `flag`、`rule` 和 `variant`。没有规则匹配时，`rule` 为 `default`。请把它与金丝雀组和基线组的 `rc.workspace.starts` 和 `rc.workspace.start.duration` 进行对比。见[可观测性](../guide/operate/observability.md)。

## 渐进式发布与预热池 {#rollouts-and-warm-pools}

`WorkspaceWarmPool` 在预热空闲 <KubernetesPod /> 时计算 `rollouts`。它用预热池自身的元数据匹配规则，并在每个预热 Pod 上写入 `workspaces.rc.ayaka.io/rollouts` 和它的模板哈希。

- 如果某次 rollout 改变了预热池解析出的配置，例如 `runnerImage`、`homeVolumeMode` 或 `features.dockerLazy`，模板哈希会变化，控制器会替换空闲的预热 Pod。
- 已经认领了 Pod 的 Workspace 保留 Pod 创建时的配置。

> [!WARNING]
> 在有 `WorkspaceWarmPool` 的<KubernetesNamespace>命名空间</KubernetesNamespace>中，不要按 `workspace.uid` 或 `workspace.name` 分桶。预热 Pod 在被 <RcWorkspace /> 认领之前共享同一个模板，所以按 Workspace 计算的百分比无法让它们彼此不同。请改用 `matchRuntimeClasses`、`matchNamespaces`、`matchLabels` 或 `bucketBy: namespace`。

设置方法和限制见[预热池](../guide/operate/warm-pools.md)。

## 另请参阅 {#see-also}

- [rc-manager-config](manager-config.md)：如何设置和重新加载文档。
- [字段参考](../reference/manager-config.md#rollouts)：每个 rollout 字段。
- [镜像仓库与升级](../guide/operate/registries-and-upgrades.md)：升级 rc 本身。
