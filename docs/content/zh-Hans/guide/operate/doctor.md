# Doctor

`rcctl doctor` 对单个<KubernetesNamespace>命名空间</KubernetesNamespace>或整个集群执行只读诊断，不删除、更新或 patch 任何对象，用于快速定位损坏的存储、缺失的运行时 <KubernetesPod />、过期状态、删除阻塞与 <RcRuntimeDefinition /> 冲突。在 <RcWorkspace /> 无法就绪、对象卡在删除阶段以及每次升级 `rc` 前均可运行。

## 前提条件 {#prerequisites}

- 具备目标<KubernetesNamespace>命名空间</KubernetesNamespace>读取权限的 <Rcctl />（[安装 `rcctl`](../deploy/installation.md#install-rcctl)）。
- 升级前：目标版本对应的 `rcctl` 二进制文件。

## 运行 doctor {#run-doctor}

```sh
rcctl -n development doctor
rcctl doctor -A -o json
```

| 参数 | 说明 | 默认值 |
| --- | --- | --- |
| `-n`、`-A`（`--all-namespaces`） | 检查单个或全部命名空间；无权读取的资源类型报告 `unknown`。 | 当前命名空间 |
| `-o`（`--output`） | 输出格式：`table`、`wide`、`json` 或 `yaml`。 | |
| `--large-pvc` | 标记请求容量不低于该阈值的 <KubernetesPVC />（按请求值统计，非实际磁盘用量）。 | `100Gi` |
| `--unhealthy-for` | 异常状态持续达到该时长后报告 `LongUnhealthy`。 | `30m` |
| `--unused-for` | <RcWorktree /> 存续时长与执行不活跃阈值（仅供参考，不代表数据可安全删除）。 | `168h` |
| `--manager-namespace`、`--manager-configmap`、`--manager-configmap-key` | 读取 `rc-manager-config` 的位置。 | `rc-system`、`rc-manager-config`、`config.yaml` |

警告与提示输出至 stderr；结构化 stdout 仅输出单个文档。

## doctor 报告什么 {#what-doctor-reports}

Doctor 检查运行时与存储故障、对象引用、属主关系、删除阻塞及 <KubernetesPVC /> 容量请求（请求容量不等于实际占用或可回收空间）。因 RBAC 缺失而无法列出的资源保持 `unknown`；若另一类资源可正常列出，仍可据此判定其所引用的依赖缺失。

Doctor 直接采信控制器写入 status 的判定结论，不在客户端重复推导：

| 发现项 | 状态来源 |
| --- | --- |
| `MissingStorage`、`PVCConflict` | `StorageReady`（<RcWorkspace />、<RcWorkspaceEnvironment />、<RcRepository />）或 `VolumeReady`（<RcWorktree />），原因为 `VolumeClaimLost` 或 `VolumeClaimConflict` |
| `MissingRuntime`、`TerminalRuntimePod` | Workspace 的 `RuntimeReady`，原因为 `RuntimeMissing` 或 `RuntimeTerminal`（消息区分正常退出与失败及具体原因；直接读取 `RuntimeReady` 以免被 `Ready` 中的其他条件遮蔽） |
| `DeletionPending`、`DeletionBlocker` | `DeletionBlocked`（Workspace、Worktree、Repository）：原因、消息及距上次转换时长；其他资源类型（或控制器尚未写入该条件时）回退展示其 finalizer |
| `StorageUnpublished` | status 未记录 PVC 名称；doctor 从不按对象名推测 PVC 名 |
| 执行完成时间 | <RcWorkspaceExec />、<RcWorktreeExec />、<RcRepositoryExec /> 与 <RcRepositorySync /> 的 `status.completedAt` |
| Workspace 生命周期证据（`idle-suspend-at`、`delete-at`、`active-executions`） | `status.lifecycle`（`none` 表示当前无计划自动动作） |

以下检查因控制器 status 无法覆盖而保留在客户端执行：

- **存活校验：** 核验 status 中引用的 PVC 与 <KubernetesPod /> 是否实际存在；若对象缺失，即使 `Ready=True`（状态过期或控制器停机）仍报告 `MissingStorage` 或 `MissingRuntime`。
- **Generation 滞后：** `status.observedGeneration < metadata.generation` 时报告 `StaleStatus`。
- **孤立卷与可达性：** 标出缺少 owner reference 的 PVC，并检查从 rc 资源出发的可达性。
- **RBAC 可见性缺口：** 对权限隐藏的资源类型报告 `VisibilityUnknown`、`RuntimeUnknown` 与 `StorageUnknown`。
- **阈值与事件：** 基于 PVC Events 与阈值输出 `LongUnhealthy`、`LargeStorageRequest` 与 `ProvisioningFailure`。

## 升级前检查 RuntimeDefinition {#check-runtimedefinitions-before-an-upgrade}

Doctor 使用当前运行 `rcctl` 内置的解析器评估 [RuntimeDefinition](../../configuration/runtime-definitions.md)。升级 manager 前，先用目标版本 `rcctl` 执行预检：

```sh
rcctl doctor -A
rcctl doctor -A --manager-namespace rc-system --manager-configmap rc-manager-config
```

RuntimeDefinition 不再叠加：每个工作负载仅匹配优先级最高的单个定义，定义与工作负载间的字段冲突会导致解析失败。

| 发现项 | 含义 | 修复方式 |
| --- | --- | --- |
| `RuntimeDefinitionTie` | 多个定义以相同最高优先级命中同一 <RcWorkspace /> 或 <RcDevice />。新负载无法启动，运行中负载保留当前 <KubernetesPod /> 但报告 `RuntimeResolved=False`。 | 提高其一优先级或收窄 `spec.match`。 |
| `RuntimeSchedulingConflict` | 生效定义与工作负载在同一 `nodeSelector` 键上取值冲突、同时配置 `affinity`，或 `hostUsers` 不一致。 | 从其中一侧移除冲突字段。 |
| `RuntimeResolutionRejected` | 解析器因其他原因拒绝该负载（例如请求的 Feature 不受运行时支持）。 | 按消息中的具体原因修正。 |
| `RuntimeDefinitionStacking` | 多个定义同时命中工作负载；仅首个定义生效，其余定义独有的字段将不再注入。 | 按目标合并为单个定义。 |
| `RuntimeDefinitionInvalid` | 定义在新版本校验不通过（如 `match.when` 无法编译），不参与候选。 | 修复定义 spec。 |
| `RuntimeDefinitionNotAccepted` | 集群标记 `Accepted=False`，但新版本判定合法（通常因线上 manager 版本不同）。 | 核对运行中的 manager 版本。 |
| `RuntimeDefinitionNotValidated` | 尚无 RuntimeDefinition 控制器校验当前 generation（升级前属正常现象）。 | 无需处理。 |
| `LegacyDockerPlacement` | manager 配置仍保留已移除的 `docker.nodeSelector` 或 `docker.tolerations`。 | 迁移为匹配 <TechDocker /> 运行时的 RuntimeDefinition。 |
| `ManagerConfigUnavailable` | Doctor 无法读取或解码 `rc-manager-config`，已回退至内置默认值。 | 检查 `--manager-namespace` 与 `--manager-configmap`。 |

解析检查机制：

- **本地独立校验：** 逐一本地验证定义而不依赖 `Accepted` 条件，以兼容尚未部署 RuntimeDefinition 控制器的旧版集群。
- **仅读取 ConfigMap：** 从 <KubernetesConfigMap /> 读取配置（无法感知 manager CLI 参数）；报告已移除的 Docker 调度字段后会跳过它们，继续解析其余配置。
- **与控制器同源：** 复用与控制器完全一致的解析代码评估每个 Workspace 与 Device，并将 status 中记录了运行时 Pod 的 Workspace 视为运行中。
- **结构化输出：** JSON 与 YAML 输出中，运行时相关发现归类于 `runtime` 键下。

通过 `rcctl workspace get` 与 `rcctl device get` 可查看工作负载记录在 `status.runtime` 中的 <RcResolvedRuntime /> 及 `RuntimeResolved`、`Outdated` 条件。

执行历史不属于 doctor 巡检或清理范畴：由各 Workspace 内的 <RcKube>supervisor</RcKube> 维护与裁剪，通过 `rcctl ps -a` 查看（[`design/workspace-exec-history.md`](../../../../design/workspace-exec-history.md)）。

`rcctl` 单元测试（`go test ./internal/rcctl/...`）通过拒绝一切非 GET 请求的本地 HTTP 夹具强制保障只读契约。

## 后续步骤 {#next-steps}

- [镜像仓库与升级](registries-and-upgrades.md#upgrade-rc)：完整升级操作手册。
- [可观测性](observability.md)：定位异常资源的指标与告警。
- [命令行界面](../cli/README.md)：查看 <RcWorkspace /> 与执行进程。
