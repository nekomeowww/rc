# GPU

GPU 能力由集群运维在 GPU <KubernetesNode>节点</KubernetesNode>安装驱动栈并在 <RcManager>manager</RcManager> 的 `gpu` 段配置一次；各 <RcWorkspace /> 通过 `spec.gpu` 按需申请，无需在清单中硬编码设备插件资源名。manager 根据 `gpu.mode` 将请求投射到 <KubernetesPod />，支持扩展资源、<Kubernetes /> <KubernetesDRA /> 声明、HAMi 共享切分以及 [Docker-in-Docker](docker.md) 嵌套调用：

| `gpu.mode` | Pod 获得的内容 | 配合组件 |
| --- | --- | --- |
| `Extended`（默认） | 运行时容器 requests 与 limits 中的扩展资源，例如 `nvidia.com/gpu: 1` | NVIDIA 设备插件，或支持 GPU 共享的 [HAMi](https://github.com/Project-HAMi/HAMi) |
| `DRA` | 归属该 Workspace 的 `resource.k8s.io/v1` ResourceClaimTemplate，以 Pod 声明 `rc-gpu` 挂载 | DRA GPU 驱动（Kubernetes 动态资源分配），例如 NVIDIA 或 HAMi 的 DRA 驱动 |

来源：[`internal/objects/workspaces/gpu.go`](../../../../../../internal/objects/workspaces/gpu.go)、[`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go)（`GPUConfig`）。

## 前提条件 {#prerequisites}

按所选 `gpu.mode` 检查对应条件。`nvidia-smi` 在各 GPU <KubernetesNode>节点</KubernetesNode>运行，其余命令在本机执行。

<Prerequisites>
<Prerequisite title="GPU 节点已安装 NVIDIA 驱动" command="nvidia-smi">

在每个 GPU 节点运行，确认可见 GPU 列表与驱动版本。

</Prerequisite>
<Prerequisite title="Extended：节点已上报 GPU 资源" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

设备插件或 HAMi 需注册 `nvidia.com/gpu`（显示 `<none>` 表示节点未被插件接管）。资源名必须与 <RcManager>manager</RcManager> 的 `gpu` 配置一致，见[扩展资源](#extended-resources-device-plugin-or-hami)。

</Prerequisite>
<Prerequisite title="DRA：集群启用 resource.k8s.io/v1 且存在目标 DeviceClass" command="kubectl api-versions | grep resource.k8s.io
kubectl get deviceclasses">

确认 <KubernetesDRA /> 驱动已发布 `gpu.dra.deviceClassName` 指向的 DeviceClass。

</Prerequisite>
<Prerequisite title="检查 manager 的 GPU 配置" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A8 'gpu:'">

未配置 `gpu` 段时，默认启用 `Extended` 模式并使用 HAMi 资源名。

</Prerequisite>
<Prerequisite title="准备包含所需 CUDA 用户态工具的 runner 镜像">

`nvidia-smi` 与驱动库由设备插件或 <KubernetesDRA /> 驱动挂载；CUDA 用户态工具链需包含在 <RcRunnerImage>runner 镜像</RcRunnerImage>中。

</Prerequisite>
</Prerequisites>

## 为 Workspace 申请 GPU {#request-gpus-for-a-workspace}

`rcctl workspace create`、`rcctl run` 和 `rcctl exec`（新建 <RcWorkspace /> 时）均写入 `spec.gpu`：

```sh
# One whole GPU
rcctl -n development workspace create train --gpu 1

# A shared slice: 8 GiB of device memory and 30% of the compute of one GPU
rcctl -n development workspace create infer --gpu 1 --gpu-vram 8Gi --gpu-cores 30
```

| 参数 | 字段 | 含义 |
| --- | --- | --- |
| `--gpu COUNT` | `spec.gpu.count` | GPU 数量，至少为 `1`。 |
| `--gpu-vram QUANTITY` | `spec.gpu.memory` | 单卡显存。按整 MiB 向上取整申请（对齐 HAMi 单位）。 |
| `--gpu-cores PERCENT` | `spec.gpu.cores` | 单卡算力占比，`0` 到 `100`。`DRA` 模式下 `0` 表示尽力共享。 |
| 无 | `spec.gpu.deviceClassName` | 该 Workspace 使用的 <KubernetesDRA /> DeviceClass，覆盖 `gpu.dra.deviceClassName`；`Extended` 模式下忽略。 |

等效清单写法：

```yaml
spec:
  gpu:
    count: 1
    memory: 8Gi
    cores: 30
```

以下底层参数可绕过 `spec.gpu`：

- **原始扩展资源：** `rcctl workspace create --gpu-resource NAME=QUANTITY` 将任意扩展资源写入 `spec.resources` 的 requests 与 limits（如 `--gpu-resource example.com/fpga=1`）。
- **自定义 DRA 声明：** `rcctl workspace create --resource-claim NAME=TEMPLATE` 通过 `spec.resourceClaims` 挂载自管理的 ResourceClaimTemplate 或 ResourceClaim，同时注入运行时容器与（启用 <TechDocker /> 时的）`docker` sidecar。

::: warning GPU Workspace 冷启动
声明了 `spec.gpu` 或 `spec.resourceClaims` 的 Workspace 不会从 <RcWorkspaceWarmPool /> 认领。见[预热池](../../operate/warm-pools.md)。
:::

## 配置 manager {#configure-the-manager}

### 扩展资源（设备插件或 HAMi） {#extended-resources-device-plugin-or-hami}

默认资源名与 HAMi 一致，标准 HAMi 部署无需额外配置：

| 字段 | manager 参数 | 默认值 | 映射来源 |
| --- | --- | --- | --- |
| `gpu.resource` | `--gpu-resource` | `nvidia.com/gpu` | `spec.gpu.count` |
| `gpu.memoryResource` | `--gpu-memory-resource` | `nvidia.com/gpumem` | `spec.gpu.memory`（MiB） |
| `gpu.coresResource` | `--gpu-cores-resource` | `nvidia.com/gpucores` | `spec.gpu.cores` |

- **标准 NVIDIA 设备插件：** 仅提供 `nvidia.com/gpu`。使用 `--gpu` 申请整卡，不要设置 `--gpu-vram` 与 `--gpu-cores`。
- **自定义 HAMi 资源名：** 在 [`rc-manager-config`](../../../configuration/manager-config.md#use-dra-for-gpus) 中覆盖：

```yaml
managerConfig:
  config:
    gpu:
      mode: Extended
      resource: nvidia.com/gpu
      memoryResource: nvidia.com/gpumem
      coresResource: nvidia.com/gpucores
```

- **参数区分：** <RcManager>manager</RcManager> 参数 `--gpu-resource` 指定 `spec.gpu.count` 对应的资源名；<Rcctl /> 参数 `--gpu-resource NAME=QUANTITY` 则直接注入原始扩展资源请求。

### DRA 声明 {#dra-claims}

```yaml
managerConfig:
  config:
    gpu:
      mode: DRA
      dra:
        # The DeviceClass your DRA driver publishes,
        # for example nvidia.com/gpu or hami-core-gpu.project-hami.io
        deviceClassName: gpu.example.com
        driverType: HostDevice     # or VFIO for Kata
        memoryCapacityKey: memory
        coresCapacityKey: cores
```

| 字段 | 默认值 | 含义 |
| --- | --- | --- |
| `gpu.dra.deviceClassName` | 无 | `DRA` 模式下必填，除非每个 GPU <RcWorkspace /> 均显式设置 `spec.gpu.deviceClassName`。 |
| `gpu.dra.driverType` | `HostDevice` | `HostDevice`：暴露宿主机 GPU 设备节点（适用于 <TechRunc />、<TechSysbox />、<TechGvisor />）。`VFIO`：PCIe 直通至虚拟机（适用于 <TechKata>Kata</TechKata>）。 |
| `gpu.dra.memoryCapacityKey` | `memory` | `spec.gpu.memory` 映射的 <KubernetesDRA /> 容量键。 |
| `gpu.dra.coresCapacityKey` | `cores` | `spec.gpu.cores` 映射的 DRA 容量键。 |

声明模板生命周期：

- **归属与不可变性：** rc 为每个 GPU Workspace 创建归属该 Workspace 的 ResourceClaimTemplate（`<workspace>-gpu-<hash>`）。模板 spec 不可变，修改 `spec.gpu` 会生成新模板并重建 <KubernetesPod />。
- **清理与挂起：** 旧模板在不再被任何 Pod 引用后由 rc 清理；Workspace 挂起时，<Kubernetes /> 自动释放对应声明。
- **预设参考：** `charts/rc/examples/values-sysbox-dra-gpu.yaml` 提供了整合 Sysbox 与 <TechDocker>Docker-in-Docker</TechDocker> 的完整 DRA 预设。

## 匹配运行时 {#match-the-runtime}

各运行时的 GPU 透传方式由对应 <RcRuntimeDefinition /> 声明（[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)）：

| <KubernetesRuntimeClass /> 名称前缀 | GPU 模式 | GPU 传递方式 |
| --- | --- | --- |
| 其他名称（`runc` 或未指定 RuntimeClass） | `HostDevice` | 宿主机设备节点 |
| `sysbox` | `HostDevice` | 宿主机设备节点 |
| `gvisor` 或 `runsc` | `NVProxy` | <TechGvisor /> `nvproxy` 透传 CUDA 调用 |
| `kata` | `VFIO` | PCIe 直通至 microVM |

兼容性规则：

- **`Extended` 模式：** 接受所有运行时。
- **`DRA` 模式：** `gpu.dra.driverType` 必须与运行时匹配——`HostDevice` 适配 `HostDevice` 与 `NVProxy` 运行时，`VFIO` 仅适配 `VFIO`（<TechKata>Kata</TechKata>）。不匹配会阻塞 <RcWorkspace />，原因为 `GPUModeUnserved`。
- **自定义覆盖：** 可在 [RuntimeDefinition](../../../configuration/runtime-definitions.md) 中通过 `capabilities.resources.gpu` 调整运行时的 GPU 模式。

## Docker-in-Docker 中的 GPU {#gpus-inside-docker-in-docker}

启用 `spec.docker` 时，`dockerd` 运行在 `docker` sidecar 容器中。嵌套 `docker run` 容器仅在 sidecar 同时获得 GPU 与 CDI spec 时才能使用 GPU：

| 配置 | 嵌套 `docker run` 能否使用 GPU |
| --- | --- |
| `gpu.mode: DRA`，运行时模式 `HostDevice` 或 `NVProxy` | 能 |
| `gpu.mode: DRA`，运行时模式 `VFIO`（<TechKata>Kata</TechKata>） | 不能。VFIO 将 GPU 直通给虚拟机，rc 不生成 CDI spec。 |
| `gpu.mode: Extended`（设备插件或 HAMi 扩展资源） | 不能。扩展资源仅到达申请该资源的运行时容器。 |
| 仅配置 `spec.resourceClaims` | 声明会挂载到 sidecar，但 rc 不生成 CDI spec。 |

`DRA` 模式下的嵌套调用链路：

1. rc 将 `rc-gpu` 声明同时挂载到运行时容器与 `docker` sidecar。
2. `dockerd` 启动前，`rc-kube` 在 sidecar 内运行 `gpu-cdi` <RcModule>模块</RcModule>（[`internal/rckube/gpucdi`](../../../../../../internal/rckube/gpucdi/)、[`pkg/cdi/dind/nvidia`](../../../../../../pkg/cdi/dind/nvidia/)），校验 `/dev/nvidia[0-9]*` 存在并生成 CNCF 容器设备接口（CDI）spec `/etc/cdi/nvidia.yaml`，暴露设备名 `nvidia.com/gpu=all`。
3. 生成的 spec 收录已发现的 NVIDIA 设备节点、驱动库、`nvidia-smi` 与图形 ICD 文件；在 HAMi 环境下还会透传 `/usr/local/vgpu`、`/etc/ld.so.preload` 及 `CUDA_DEVICE_*` 环境变量，使显存与算力限制在嵌套容器内同样生效。
4. 嵌套容器直接通过 CDI 设备名申请 GPU：

   ```sh
   docker run --rm --device nvidia.com/gpu=all ubuntu nvidia-smi
   ```

启用 `docker.lazy: true` 时，`dockerd` 在首次 <TechDocker /> socket 连接时按需拉起，而非随 <KubernetesPod /> 启动。`gpu-cdi` 模块仍在 sidecar 启动阶段运行，确保 `/etc/cdi/nvidia.yaml` 提前就绪；若缺少 `/dev/nvidia*` 设备节点，模块报错且 Docker 不会启动。

## 验证 {#verify}

```sh
# The Pod requests the GPU (Extended mode)
POD=$(kubectl -n development get workspace train -o jsonpath='{.status.podName}')
kubectl -n development get pod "$POD" \
  -o jsonpath='{.spec.containers[*].resources.limits}{"\n"}'

# The claim template exists (DRA mode)
kubectl -n development get resourceclaimtemplates -l workspaces.rc.ayaka.io/workspace=train

# The GPU is visible in the Workspace
rcctl -n development exec train -- nvidia-smi

# Nested Docker (DRA mode with Docker)
rcctl -n development exec train -- docker run --rm --device nvidia.com/gpu=all ubuntu nvidia-smi
```

使用 HAMi 时，<RcWorkspace /> 内 `nvidia-smi` 显示的是申请的显存上限，而非物理整卡容量。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| `Ready=False`，原因 `Unschedulable` | 无<KubernetesNode>节点</KubernetesNode>满足所申请的资源，或 `gpu.*` 名称与设备插件不一致。 | 对照 `kubectl describe node GPU_NODE` 的 `Allocatable` 与 `gpu` 配置段。 |
| 原因 `GPUModeUnserved` | `gpu.dra.driverType` 与运行时不匹配（例如 <TechKata>Kata</TechKata> 使用 `HostDevice`）。 | Kata 改用 `VFIO`，其余改用 `HostDevice`，或调整 <RcRuntimeDefinition />。 |
| 原因 `DRAPlanInvalid`：`neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set` | 启用了 `gpu.mode: DRA` 但未指定 DeviceClass。 | 设置 `gpu.dra.deviceClassName`。 |
| <RcWorkspace /> 内提示 `nvidia-smi: command not found` | 驱动未挂载工具，或镜像不含 CUDA 工具。 | 检查设备插件或 <KubernetesDRA /> 驱动配置，或在镜像中补齐 CUDA 工具。 |
| `docker run --device nvidia.com/gpu=all` 报未知设备 | sidecar 中缺少 CDI spec：`Extended` 模式、Kata VFIO 或仅设置了 `spec.resourceClaims`。 | 改用 `gpu.mode: DRA` 配合 `HostDevice` 运行时，并用 `kubectl exec POD -c docker -- cat /etc/cdi/nvidia.yaml` 确认。 |
| GPU Workspace 中 <TechDocker /> 始终未启动 | `gpu-cdi` <RcModule>模块</RcModule>在 sidecar 中未找到 `/dev/nvidia*`。 | 通过 `kubectl get resourceclaims` 确认 DRA 声明已成功分配。 |

## 下一步 {#next-steps}

- [选择运行时](../runtimes/README.md)：为 GPU <RcWorkspace /> 选择隔离运行时。
- [`gpu` 参考](../../../reference/manager-config.md#gpu)：完整字段说明。
