# RuntimeDefinition

本页说明 RuntimeDefinition 是什么、rc 如何为工作负载选出一个 RuntimeDefinition，以及如何编写它。每个字段见 [RuntimeDefinition 参考](../reference/crds/configs/runtime-definition.md)。

## 它解决什么问题 {#what-problem-they-solve}

Kubernetes <KubernetesRuntimeClass /> 只给容器运行时命名，例如 `runc`、<TechGvisor />、<TechSysbox /> 或 <TechKata>Kata</TechKata>。它不说明运行时能做什么。而 rc 在创建 <KubernetesPod /> 之前必须知道这些：

- 这个运行时能否运行 <TechDocker>Docker-in-Docker</TechDocker>，安全程度如何？
- 它如何暴露 GPU？
- 它支持哪种 SPIFFE 身份投递方式？
- 它能否原地调整 CPU 和内存，还是必须替换 Pod？
- 它支持哪些 home 卷模式和 <TechLXCFS /> 挂载？
- 哪些<KubernetesNode>节点</KubernetesNode>可以运行它？

**RuntimeDefinition** 为一组工作负载回答这些问题。它是集群作用域的资源（`configs.rc.ayaka.io/v1alpha1`，简称 `rdef` 和 `runtimedef`），这样平台运维人员可以把每种运行时的策略作为独立的对象来管理。<RcWorkspace />、<RcWorkspaceWarmPool /> 和 <RcDevice /> Pod 都会使用它。

你不需要为每种运行时都编写 RuntimeDefinition。rc 为每种常见运行时提供了**内置预设**。RuntimeDefinition 只修改与预设不同的部分，并添加放置设置。

## 工作负载如何获得它的 RuntimeDefinition {#how-a-workload-gets-its-runtimedefinition}

控制器按以下步骤解析每个工作负载的运行时（[`resolve.go`](../../../../internal/objects/configs/runtimedefinition/resolve.go)）：

1. **找到生效的 <KubernetesRuntimeClass />。** 即 `spec.runtimeClassName`，或来自 `rc-manager-config` 中 `defaults` 和 `docker.runtimeClass` 的 RuntimeClass。名称为空表示集群的默认运行时。
2. **取该 RuntimeClass 的内置预设。**
3. **找到候选。** 候选是在当前 generation 上 `Accepted=True`，并且 `spec.match` 选中该工作负载的 RuntimeDefinition。
4. **选出唯一的胜者。** `spec.priority` 最高的候选胜出。如果两个或更多候选同为最高优先级，解析失败，原因为 `RuntimeDefinitionTie`。如果没有候选，只应用预设。
5. **合并。** 胜者的字段覆盖预设（见[覆盖如何合并](#how-overrides-merge)）。然后它的 <KubernetesPod /> 放置与工作负载自身的放置合并。
6. **检查 Feature。** 工作负载请求的每个 Feature（<TechDocker />、GPU、<RcDatad />）都必须有对应的能力。
7. **与运行中的 Pod 比较。** 结果是一个带指纹的计划。如果某个 Pod 运行的是较旧的计划，由 `spec.updatePolicy` 决定接下来发生什么。

RuntimeDefinition 不会叠加。恰好有一个生效。请把一组工作负载需要的所有内容放进同一个定义。

### 匹配 {#matching}

`spec.match` 选择工作负载。所有已设置的字段都必须匹配（逻辑与）。空字段匹配所有工作负载。

| 字段 | 匹配内容 |
| --- | --- |
| `runtimeClasses` | 对生效 RuntimeClass 进行匹配的 glob 模式（<TechGo /> `path.Match`），例如 `"kata-*"`。`""` 匹配默认运行时。 |
| `namespaces` | 对工作负载<KubernetesNamespace>命名空间</KubernetesNamespace>进行匹配的 glob 模式 |
| `labels` | 必须全部存在的标签键值对 |
| `annotations` | 必须全部存在的注解键值对 |
| `when` | 一个 CEL 布尔表达式。变量：`name`、`uid`、`runtimeClass`、`labels`、`annotations`、`hasGPU`、`hasResourceClaims`，以及同样包含 `namespace` 的 map `workspace` 和 `env`。 |

WorkspaceWarmPool 用它自己的元数据进行匹配，而不是用之后认领其 Pod 的 <RcWorkspace /> 的元数据。

### 更新策略 {#update-policy}

`spec.updatePolicy` 决定已经拥有 Pod 的工作负载在计划变化时会发生什么。当你编辑生效的定义、另一个定义开始胜出，或者属于计划一部分的 <RcManager>manager</RcManager> 设置发生变化时（见 [rc-manager-config](manager-config.md#when-a-change-takes-effect)），计划就会变化。

| 策略 | 效果 |
| --- | --- |
| `ReplaceWhenIdle`（默认） | 工作负载变为 `Outdated`，原因为 `RuntimeDefinitionAdvanced`。控制器在没有活动进程时替换 Pod。 |
| `Pin` | 工作负载变为 `Outdated`，并保留它的 Pod。新计划在下一次因其他原因创建 Pod 时应用。 |

只要旧定义或新定义中有一个是 `Pin`，工作负载就会固定。

拥有 Pod 的工作负载从不会回退到另一个定义。如果你删除了它生效的定义，或者该定义不再被接受，解析会失败，原因为 `AppliedRuntimeDefinitionUnavailable`，Pod 继续运行。没有 Pod 的工作负载会重新解析。

## 内置预设 {#built-in-presets}

预设由 <KubernetesRuntimeClass /> 名称的小写前缀决定（[`pkg/k8s/runtimedef/defaults.go`](../../../../pkg/k8s/runtimedef/defaults.go)）：

| RuntimeClass 前缀 | Docker | GPU | SPIFFE 模式 | CPU 和内存调整 | 卷模式 | LXCFS | Pod |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `sysbox` | `unprivileged` | `hostDevice` | `CSI`、`PodCertificate` | `rebuild` | `Filesystem` | 不支持 | `hostUsers: false` |
| `kata` | `privileged` | `vfio` | `PodCertificate` | `rebuild` | `Filesystem`、`Block` | 不支持 | |
| `gvisor`、`runsc` | `disabled` | `nvproxy` | `CSI`、`PodCertificate` | `rebuild` | `Filesystem` | 不支持 | |
| 其他任何名称，包括空名称（`runc`） | `unsafePrivileged` | `hostDevice` | `CSI`、`PodCertificate` | `inPlace` | `Filesystem`、`Block` | 支持 | |

例如，名为 `kata-clh-runtime-rs` 的 RuntimeClass 会得到 <TechKata>Kata</TechKata> 预设。名称不带上述任何前缀的 RuntimeClass 会得到最后一行，即使它运行的是 VM。请为它编写一个 RuntimeDefinition。

## 能力 {#capabilities}

`spec.capabilities` 描述运行时能做什么。有些字段是联合类型：最多设置一个分支，形式为空对象，例如 `unprivileged: {}`。<KubernetesCRD /> 会拒绝设置了两个分支的联合类型。

| 字段 | 取值 | rc 如何使用它 |
| --- | --- | --- |
| `docker` | `disabled`、`unprivileged`、`privileged`、`unsafePrivileged` 之一 | `spec.docker` 的 <TechDocker /> 模式。`disabled` 拒绝 Docker。`unsafePrivileged`（在宿主机内核上运行特权 Docker）还需要 `rc-manager-config` 中的 `docker.allowUnsafeDefaultRuntime: true`，否则解析失败，原因为 `FeatureGateRefused`。 |
| `resources.gpu` | `disabled`、`hostDevice`、`nvproxy`、`vfio` 之一 | `spec.gpu` 的 GPU 模式。使用 `gpu.mode: DRA` 时，`gpu.dra.driverType: VFIO` 需要 `vfio`，`HostDevice` 需要 `hostDevice` 或 `nvproxy`。 |
| `resources.cpu.resizeBehavior`、`resources.memory.resizeBehavior` | `inPlace`、`rebuild` 之一 | 只有两者都是 `inPlace` 时，rc 才会原地调整运行中的 <KubernetesPod />。否则资源修改会替换 Pod。 |
| `trust.spiffe.modes` | `CSI`、`PodCertificate` 组成的列表 | <RcDatad /> 身份。开启 datad 的 <RcWorkspace /> 在设置了 `dataPlane.podCertificateSigner` 时需要 `PodCertificate`，否则需要 `CSI`。 |
| `storage.volume.modes` | `Filesystem`、`Block` 组成的列表 | 允许的 home 卷模式。如果继承来的默认模式不被允许，rc 使用 `Filesystem` 或列表中的第一个模式。当不被允许的模式来自 Workspace spec、rollout 规则或已有的 <KubernetesPVC /> 时，会失败。只有列出了 `Block` 时，Docker 卷才使用 `Block`。 |
| `storage.lxcfs.supported` | `true`、`false` | 只有该值为 `true` 且设置了 `runtime.lxcfsDir` 时，rc 才挂载 <TechLXCFS />。 |

如果某个 Feature 没有对应的能力，解析失败，原因为 `IncompatibleRuntimeCapabilities`。rc 从不会为工作负载选择更弱的模式。

> [!WARNING]
> rc 信任 RuntimeDefinition。它不会检查运行时是否真的隔离了定义所声明的内容。例如，为 `runc` RuntimeClass 声明 `docker: {privileged: {}}` 的定义会绕过 `docker.allowUnsafeDefaultRuntime` 开关。只声明运行时实际提供的能力。要在真实 Pod 上检查声明，见[下文](#check-a-runtimedefinition-against-a-real-pod)。

## Pod 放置 {#pod-placement}

`spec.pod` 使用 <Kubernetes /> 原生的字段名和类型：`hostUsers`、`nodeSelector`、`affinity` 和 `tolerations`。它们按每个字段一条规则与工作负载自身的设置合并：

| 字段 | 规则 |
| --- | --- |
| `nodeSelector` | 键合并。同一个键取不同的值是冲突。 |
| `tolerations` | 列表合并，去除重复项。 |
| `affinity` | 归设置了它的一方所有。双方都设置是冲突。 |
| `hostUsers` | 与 `affinity` 相同。 |

冲突会导致解析失败，原因为 `RuntimeSchedulingConflict`。来源：[`merge.go`](../../../../internal/objects/configs/runtimedefinition/merge.go)。

## 覆盖如何合并 {#how-overrides-merge}

胜者逐字段覆盖预设（[`definition.go`](../../../../pkg/k8s/runtimedef/definition.go)，`ApplyOverride`）：

- 你省略的字段保留预设值。
- 你设置的联合类型会替换整个联合类型。设置 `gpu: {vfio: {}}` 会移除预设的 `hostDevice`。
- 你设置的列表（`trust.spiffe.modes`、`storage.volume.modes`）会替换预设的列表。
- 只有设置了 `supported` 时，`storage.lxcfs` 才会替换预设。
- 在 `spec.pod` 中，`hostUsers` 和 `affinity` 在设置时替换，`nodeSelector` 和 `tolerations` 在非空时替换。

## 控制器校验什么 {#what-the-controller-validates}

RuntimeDefinition 控制器设置 `Accepted` 条件（[`validate.go`](../../../../internal/objects/configs/runtimedefinition/validate.go)）。只有在当前 generation 上 `Accepted=True` 的定义才会成为候选。

| 检查项 | 位置 |
| --- | --- |
| 每个联合类型最多一个分支、枚举值、列表类型 | <KubernetesCRD /> schema（OpenAPI 和 CEL）。API server 拒绝该对象。 |
| `match.namespaces` 和 `match.runtimeClasses` 中的 glob 模式 | 控制器。`Accepted=False`，原因为 `Invalid`。 |
| `match.when` 能在 <RcManager>manager</RcManager> 的 CEL 环境中编译 | 控制器。`Accepted=False`，原因为 `Invalid`。 |
| 能力联合类型以及列表中重复的模式 | 控制器。`Accepted=False`，原因为 `Invalid`。 |

未被接受的定义会被跳过。如果它本会选中某个工作负载，该工作负载会在 `status.runtime` 中把它列为已跳过。

## 用 Helm 设置 {#set-it-with-helm}

chart 把 `runtimeDefinitions` 的每个条目渲染为一个 RuntimeDefinition。见 [Helm Chart](helm.md#runtimedefinitions)。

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

不使用 <TechHelm /> 时，用 `kubectl apply -f` 应用该对象。示例见 [`config/samples/configs_v1alpha1_runtimedefinition.yaml`](../../../../config/samples/configs_v1alpha1_runtimedefinition.yaml)。

## 示例 {#examples}

### runc：让 Docker 远离宿主机内核 {#runc-keep-docker-off-the-host-kernel}

`runc` 预设在不安全开关之后允许特权 <TechDocker />。要在默认运行时上拒绝 Docker（即使有人打开了该开关），并关闭 <TechLXCFS />：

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

`runtimeClasses: [""]` 只选中没有 <KubernetesRuntimeClass /> 的工作负载。该运行时上设置了 `spec.docker` 的 <RcWorkspace /> 会失败，原因为 `IncompatibleRuntimeCapabilities`。

### gVisor：路由到 gVisor 节点 {#gvisor-route-to-gvisor-nodes}

gVisor 预设已经禁用 Docker，并为 GPU 使用 `nvproxy`。只需添加放置设置：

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

使用 `modes: ["Block"]` 时，只是继承了 `Filesystem` 的新 home 会得到 `Block`。`updatePolicy: Pin` 让你之后编辑这个定义时保留运行中的 <KubernetesPod />。<TechKata>Kata</TechKata> 上开启 <RcDatad /> 的 Workspace 需要 `dataPlane.podCertificateSigner`，因为 Kata 预设只支持 `PodCertificate`。

### Sysbox 上的 GPU 工作负载 {#gpu-workloads-on-sysbox}

只把 GPU 工作负载发送到 GPU <KubernetesNode>节点</KubernetesNode>，其他 <TechSysbox /> Workspace 保持原位。这是 [`values-sysbox-dra-gpu.yaml`](../../../../charts/rc/examples/values-sysbox-dra-gpu.yaml) 中的定义：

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

如果你还有一个通用的 `sysbox-*` 定义，请给这个定义设置比它更高的 `priority`。两个定义以相同优先级选中同一个工作负载时会失败，原因为 `RuntimeDefinitionTie`。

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

`status.runtime` 保存生效的定义、计划指纹、已开启的 Feature 及其模式、参考过的 Feature Gate，以及被跳过的定义。`rcctl doctor` 也会审计 RuntimeDefinition。见 [Doctor](../guide/operate/doctor.md)。

### 在真实 Pod 上检查 RuntimeDefinition {#check-a-runtimedefinition-against-a-real-pod}

`rc-kube modules --probe` 在 <KubernetesPod /> 内运行只读探测，并报告 Pod 实际提供了什么。加上 `--runtime-definition FILE` 时，它会把文件中的每项声明与探测结果进行比较。FILE 保存一个 RuntimeDefinition 的 `spec` 或一个 <RcWorkspace /> 的 `status.runtime`，格式为 JSON 或 YAML。

```sh
kubectl -n <namespace> exec <pod> -c rc-kube -- \
  /opt/rc/bin/rc-kube modules --probe --runtime-definition /tmp/rdef.yaml
```

该命令不做任何修改，无论发现什么都以 `0` 退出。来源：[`cmd/rc-kube/modules.go`](../../../../cmd/rc-kube/modules.go)。

## 另请参阅 {#see-also}

- [RuntimeDefinition 参考](../reference/crds/configs/runtime-definition.md)：每个字段。
- [选择运行时](../guide/deploy/runtimes/README.md)：比较并安装各运行时。
- [隔离](../guide/operate/security/isolation.md)：每种运行时隔离了什么。
