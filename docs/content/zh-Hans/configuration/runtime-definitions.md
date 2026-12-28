# RuntimeDefinition

**RuntimeDefinition**（`configs.rc.ayaka.io/v1alpha1`，集群作用域；简称 `rdef`、`runtimedef`）为 <RcWorkspace />、<RcWorkspaceWarmPool /> 与 <RcDevice /> Pod 声明 <KubernetesRuntimeClass /> 的 <RcCapability>能力</RcCapability>、更新策略及 <KubernetesPod /> 调度放置规则。完整字段见 [RuntimeDefinition 参考](../reference/crds/configs/runtime-definition.md)。

## 解决的问题 {#what-problem-they-solve}

Kubernetes <KubernetesRuntimeClass /> 仅标识容器运行时名称（`runc`、<TechGvisor />、<TechSysbox />、<TechKata>Kata</TechKata>），不表达运行时的能力边界。在创建 <KubernetesPod /> 前，rc 需要明确：

- 是否支持 <TechDocker>Docker-in-Docker</TechDocker> 及其隔离等级。
- 采用何种 GPU 挂载模式。
- 支持哪些 SPIFFE 身份投递方式。
- CPU/内存变更能否原地调整，还是必须重建 Pod。
- 支持哪些 home 卷模式及 <TechLXCFS /> 挂载。
- 可调度到哪些<KubernetesNode>节点</KubernetesNode>。

rc 为常见运行时内置了**预设**。仅在需要覆盖预设能力或附加节点调度规则时，才需创建 RuntimeDefinition。

## 工作负载如何获得 RuntimeDefinition {#how-a-workload-gets-its-runtimedefinition}

控制器按七个步骤解析工作负载的运行时（[`resolve.go`](../../../../internal/objects/configs/runtimedefinition/resolve.go)）：

1. **确定生效的 <KubernetesRuntimeClass />：** 取自 `spec.runtimeClassName`，或来自 `rc-manager-config` 的 `defaults` 与 `docker.runtimeClass`（空值表示集群默认运行时）。
2. **加载内置预设：** 按 RuntimeClass 名称前缀匹配。
3. **筛选候选定义：** 收集当前 generation 下 `Accepted=True` 且 `spec.match` 命中该工作负载的 RuntimeDefinition。
4. **选出唯一胜者：** `spec.priority` 最高者胜出；同最高优先级并列时解析失败（`RuntimeDefinitionTie`）；无候选时直接沿用预设。
5. **合并覆盖与调度放置：** 胜者逐字段覆盖预设（[覆盖如何合并](#how-overrides-merge)），随后 `spec.pod` 与工作负载自身放置规则合并。
6. **校验 Feature 能力：** 工作负载请求的每项 Feature（<TechDocker />、GPU、<RcDatad />）均须匹配兼容能力。
7. **比对计划指纹：** 若运行中的 Pod 持有旧计划指纹，由 `spec.updatePolicy` 决定是否替换。

RuntimeDefinition 不会叠加——每个工作负载仅生效一个。请将同一类工作负载所需的全部能力覆盖与调度约束写入同一个定义。

### 匹配 {#matching}

`spec.match` 中所有已设字段均须同时满足（逻辑与）；省略字段匹配全部工作负载。

| 字段 | 匹配规则 |
| --- | --- |
| `runtimeClasses` | 对生效 RuntimeClass 执行 glob 匹配（<TechGo /> `path.Match`，如 `"kata-*"`）；`""` 匹配默认运行时 |
| `namespaces` | 对工作负载<KubernetesNamespace>命名空间</KubernetesNamespace>执行 glob 匹配 |
| `labels` | 必须全部存在的精确标签键值对 |
| `annotations` | 必须全部存在的精确注解键值对 |
| `when` | CEL 布尔表达式，可用变量：`name`、`uid`、`runtimeClass`、`labels`、`annotations`、`hasGPU`、`hasResourceClaims`，以及均包含 `namespace` 的 map `workspace` 和 `env` |

对 <RcWorkspaceWarmPool /> 而言，匹配仅依据其自身元数据，不受后续认领其 Pod 的 <RcWorkspace /> 元数据影响。

### 更新策略 {#update-policy}

当运行中 Pod 对应的计划发生变化（编辑生效定义、胜出定义切换，或影响计划指纹的 <RcManager>manager</RcManager> 配置变更，见 [rc-manager-config](manager-config.md#when-a-change-takes-effect)）时，由 `spec.updatePolicy` 决定后续行为：

| 策略 | 效果 |
| --- | --- |
| `ReplaceWhenIdle`（默认） | 标记工作负载为 `Outdated`（原因 `RuntimeDefinitionAdvanced`），在无活跃进程时替换 Pod。 |
| `Pin` | 标记工作负载为 `Outdated` 并保留运行中的 Pod；新计划在下一次因其他原因重建 Pod 时生效。 |

- **严格固定：** 旧定义与新定义中任一方为 `Pin`，工作负载即保持固定。
- **不静默回退：** 已有运行中 Pod 的工作负载不会回退至其他定义。若其生效定义被删除或变为未接受，解析失败并报告 `AppliedRuntimeDefinitionUnavailable`，同时保持现有 Pod 继续运行；尚无 Pod 的工作负载则会重新解析。

## 内置预设 {#built-in-presets}

依据 <KubernetesRuntimeClass /> 名称的小写前缀自动选择预设（[`pkg/k8s/runtimedef/defaults.go`](../../../../pkg/k8s/runtimedef/defaults.go)）：

| RuntimeClass 前缀 | Docker | GPU | SPIFFE 模式 | CPU 与内存调整 | 卷模式 | LXCFS | Pod |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `sysbox` | `unprivileged` | `hostDevice` | `CSI`、`PodCertificate` | `rebuild` | `Filesystem` | 不支持 | `hostUsers: false` |
| `kata` | `privileged` | `vfio` | `PodCertificate` | `rebuild` | `Filesystem`、`Block` | 不支持 | |
| `gvisor`、`runsc` | `disabled` | `nvproxy` | `CSI`、`PodCertificate` | `rebuild` | `Filesystem` | 不支持 | |
| 其他任意名称（含空值 `runc`） | `unsafePrivileged` | `hostDevice` | `CSI`、`PodCertificate` | `inPlace` | `Filesystem`、`Block` | 支持 | |

例如 `kata-clh-runtime-rs` 命中 <TechKata>Kata</TechKata> 预设。不带上述前缀的自定义 VM RuntimeClass 会落入 `runc` 行，须为其显式编写 RuntimeDefinition。

## 能力 {#capabilities}

`spec.capabilities` 中的联合字段最多设置一个分支（形式为空对象，如 `unprivileged: {}`）；同时设置多个分支会被 <KubernetesCRD /> schema 拒绝。

| 字段 | 可选值 | 校验与执行逻辑 |
| --- | --- | --- |
| `docker` | `disabled`、`unprivileged`、`privileged`、`unsafePrivileged` 之一 | 控制 `spec.docker`。`disabled` 拒绝 Docker；`unsafePrivileged`（宿主机内核上的特权 Docker）还要求 `rc-manager-config` 中 `docker.allowUnsafeDefaultRuntime: true`，否则解析失败（`FeatureGateRefused`）。 |
| `resources.gpu` | `disabled`、`hostDevice`、`nvproxy`、`vfio` 之一 | 控制 `spec.gpu`。在 `gpu.mode: DRA` 下，`gpu.dra.driverType: VFIO` 要求 `vfio`，`HostDevice` 要求 `hostDevice` 或 `nvproxy`。 |
| `resources.cpu.resizeBehavior`、`resources.memory.resizeBehavior` | `inPlace`、`rebuild` 之一 | 仅当两者均为 `inPlace` 时对运行中 <KubernetesPod /> 执行原地调整，否则资源变更触发 Pod 替换。 |
| `trust.spiffe.modes` | `CSI`、`PodCertificate` 列表 | 控制 <RcDatad /> 身份：配置 `dataPlane.podCertificateSigner` 时要求 `PodCertificate`，否则要求 `CSI`。 |
| `storage.volume.modes` | `Filesystem`、`Block` 列表 | 允许的 home 卷模式。继承的默认模式不在列表内时回退到 `Filesystem` 或列表首项；来自 Workspace spec、rollout 规则或既有 <KubernetesPVC /> 的冲突请求直接失败。仅当列表包含 `Block` 时 Docker 卷才使用 `Block`。 |
| `storage.lxcfs.supported` | `true`、`false` | 仅当取值为 `true` 且 `runtime.lxcfsDir` 非空时挂载 <TechLXCFS />。 |

若请求的 Feature 无匹配能力，解析失败并报告 `IncompatibleRuntimeCapabilities`；rc 不会将请求降级至更弱模式。

> [!WARNING]
> rc 信任 RuntimeDefinition 声明，不在调度前校验底层运行时的实际隔离强度。例如为 `runc` RuntimeClass 声明 `docker: {privileged: {}}` 将绕过 `docker.allowUnsafeDefaultRuntime` 开关。请仅声明运行时真实具备的能力，并结合实测 Pod 验证（[见下文](#check-a-runtimedefinition-against-a-real-pod)）。

## Pod 放置 {#pod-placement}

`spec.pod` 使用原生 <Kubernetes /> 字段 `hostUsers`、`nodeSelector`、`affinity` 与 `tolerations`，按字段规则与工作负载设置合并（[`merge.go`](../../../../internal/objects/configs/runtimedefinition/merge.go)）：

| 字段 | 合并规则 |
| --- | --- |
| `nodeSelector` | 键集合并；同名键取值不同则冲突。 |
| `tolerations` | 列表合并并去重。 |
| `affinity` | 单侧生效；两侧同时设置则冲突。 |
| `hostUsers` | 单侧生效；两侧同时设置则冲突。 |

任意冲突均导致解析失败（`RuntimeSchedulingConflict`）。

## 覆盖如何合并 {#how-overrides-merge}

胜出的 RuntimeDefinition 逐字段覆盖内置预设（[`definition.go`](../../../../pkg/k8s/runtimedef/definition.go) 中的 `ApplyOverride`）：

- **省略字段：** 保留预设值。
- **联合类型：** 整段替换（例如设置 `gpu: {vfio: {}}` 会清除预设的 `hostDevice`）。
- **列表（`trust.spiffe.modes`、`storage.volume.modes`）：** 完整替换预设列表。
- **`storage.lxcfs`：** 仅在显式设置 `supported` 时替换预设。
- **`spec.pod`：** `hostUsers` 与 `affinity` 设置即替换；`nodeSelector` 与 `tolerations` 非空即替换。

## 控制器校验什么 {#what-the-controller-validates}

RuntimeDefinition 控制器维护 `Accepted` 状态条件（[`validate.go`](../../../../internal/objects/configs/runtimedefinition/validate.go)）。仅当前 generation 上 `Accepted=True` 的定义参与候选筛选。

| 校验项 | 执行方 | 失败结果 |
| --- | --- | --- |
| 联合字段单分支、枚举值、列表类型 | <KubernetesCRD /> OpenAPI + CEL schema | API server 拒绝写入 |
| `match.namespaces` 与 `match.runtimeClasses` 的 glob 语法 | 控制器 | `Accepted=False`（`Invalid`） |
| `match.when` 能否在 <RcManager>manager</RcManager> CEL 环境中编译 | 控制器 | `Accepted=False`（`Invalid`） |
| 能力联合字段与列表重复项 | 控制器 | `Accepted=False`（`Invalid`） |

未通过校验的定义会被跳过，并记录在本应命中该定义的工作负载 `status.runtime` 跳过列表中。

## 用 Helm 设置 {#set-it-with-helm}

在 Helm values 中通过 `runtimeDefinitions` 渲染集群级定义（[Helm Chart](helm.md#runtimedefinitions)）：

```yaml
runtimeDefinitions:
  - name: kata-nodes
    spec:
      match:
        runtimeClasses: ["kata-*"]
      pod:
        nodeSelector:
          feature.node.kubernetes.io/kvm: "true"
```

不使用 <TechHelm /> 时，可通过 `kubectl apply -f` 直接应用（示例：[`config/samples/configs_v1alpha1_runtimedefinition.yaml`](../../../../config/samples/configs_v1alpha1_runtimedefinition.yaml)）。

## 示例 {#examples}

### runc：让 Docker 远离宿主机内核 {#runc-keep-docker-off-the-host-kernel}

在默认运行时上彻底禁用 <TechDocker />（即使开启 `allowUnsafeDefaultRuntime` 亦不放行），同时关闭 <TechLXCFS />：

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: default-runtime
spec:
  match:
    runtimeClasses: [""]
  capabilities:
    docker:
      disabled: {}
    storage:
      lxcfs:
        supported: false
```

`runtimeClasses: [""]` 仅匹配未指定 <KubernetesRuntimeClass /> 的工作负载；此类工作负载设置 `spec.docker` 时将失败并报告 `IncompatibleRuntimeCapabilities`。

### gVisor：路由到 gVisor 节点 {#gvisor-route-to-gvisor-nodes}

内置的 <TechGvisor /> 预设已包含 `docker: disabled` 与 `gpu: nvproxy`，仅需补充节点放置规则：

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: gvisor-nodes
spec:
  match:
    runtimeClasses: ["gvisor"]
  pod:
    nodeSelector:
      sandbox.example.com/runtime: gvisor
    tolerations:
      - key: sandbox.example.com/gvisor
        operator: Exists
        effect: NoSchedule
```

### Kata：KVM 节点、Block 存储、固定 Pod {#kata-kvm-nodes-block-storage-pinned-pods}

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: kata-clh
spec:
  updatePolicy: Pin
  match:
    runtimeClasses: ["kata-*"]
  pod:
    nodeSelector:
      feature.node.kubernetes.io/kvm: "true"
  capabilities:
    storage:
      volume:
        modes: ["Block"]
```

- `modes: ["Block"]` 会将仅继承 `Filesystem` 默认值的新建 home 卷自动转为 `Block`。
- `updatePolicy: Pin` 确保后续编辑此定义时保留运行中的 <KubernetesPod />。
- 在 <TechKata>Kata</TechKata> 上启用 <RcDatad /> 的 Workspace 须配置 `dataPlane.podCertificateSigner`，因为 Kata 预设仅支持 `PodCertificate`。

### Sysbox 上的 GPU 工作负载 {#gpu-workloads-on-sysbox}

仅将 GPU 工作负载调度至 GPU <KubernetesNode>节点</KubernetesNode>，其余 <TechSysbox /> Workspace 维持原状（摘自 [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml)）：

```yaml
apiVersion: configs.rc.ayaka.io/v1alpha1
kind: RuntimeDefinition
metadata:
  name: sysbox-gpu-nodes
spec:
  priority: 50
  match:
    runtimeClasses: ["sysbox-*"]
    when: "hasGPU || hasResourceClaims"
  pod:
    nodeSelector:
      accelerator: nvidia-gpu
  capabilities:
    docker:
      unprivileged: {}
    resources:
      gpu:
        hostDevice: {}
    storage:
      volume:
        modes: ["Filesystem"]
```

若集群同时存在通用 `sysbox-*` 定义，请为本定义设置更高的 `priority`，避免触发 `RuntimeDefinitionTie`。

## 检查结果 {#check-the-result}

```sh
# Is the definition accepted?
kubectl get runtimedefinitions

# Which definition and Features did a Workspace get?
kubectl -n <namespace> get workspace <name> -o jsonpath='{.status.runtime}'

# Why did resolution fail?
kubectl -n <namespace> get workspace <name> \
  -o jsonpath='{.status.conditions[?(@.type=="RuntimeResolved")]}'
```

`status.runtime` 记录生效定义、计划指纹、已启用的 Feature 及其模式、所检查的 Feature Gate 与被跳过的定义。`rcctl doctor` 同样会审计全部 RuntimeDefinition（[Doctor](../guide/operate/doctor.md)）。

### 在真实 Pod 上检查 RuntimeDefinition {#check-a-runtimedefinition-against-a-real-pod}

`rc-kube modules --probe` 在 <KubernetesPod /> 内执行只读能力探测；传入 `--runtime-definition FILE`（含 RuntimeDefinition `spec` 或 <RcWorkspace /> `status.runtime` 的 JSON/YAML 文件）可将声明与实测结果逐项比对：

```sh
kubectl -n <namespace> exec <pod> -c rc-kube -- \
  /opt/rc/bin/rc-kube modules --probe --runtime-definition /tmp/rdef.yaml
```

该命令只读不改，无论结果如何均以退出码 `0` 结束（[`cmd/rc-kube/modules.go`](../../../../cmd/rc-kube/modules.go)）。

## 另请参阅 {#see-also}

- [RuntimeDefinition 参考](../reference/crds/configs/runtime-definition.md)：完整字段 schema。
- [选择运行时](../guide/deploy/runtimes/README.md)：运行时对比与部署方式。
- [隔离](../guide/operate/security/isolation.md)：各类运行时的隔离保证。
