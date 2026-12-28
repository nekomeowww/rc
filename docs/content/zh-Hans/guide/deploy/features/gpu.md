# GPU

本页说明如何为 <RcWorkspace /> 提供 GPU：以设备插件资源或 <Kubernetes /> <KubernetesDRA /> 声明的形式提供，配合 HAMi GPU 共享，以及在 [Docker-in-Docker](docker.md) 中使用。

GPU 是一项集群功能。集群运维人员在<KubernetesNode>节点</KubernetesNode>上安装 GPU 驱动栈，并一次性设置好 <RcManager>manager</RcManager> 的 `gpu` 部分。之后每个 Workspace 按需申请 GPU。

Workspace 通过 `spec.gpu` 申请 GPU。你不需要在这里写设备插件的资源名。manager 的 `gpu` 部分决定这个请求如何到达 <KubernetesPod />：

| `gpu.mode` | Pod 得到什么 | 配合使用 |
| --- | --- | --- |
| `Extended`（默认） | 运行时容器 requests 和 limits 中的扩展资源，例如 `nvidia.com/gpu: 1` | NVIDIA 设备插件，或用于共享 GPU 的 [HAMi](https://github.com/Project-HAMi/HAMi) |
| `DRA` | 一个由 Workspace 拥有的 `resource.k8s.io/v1` ResourceClaimTemplate，以 Pod 声明 `rc-gpu` 的形式挂载 | DRA GPU 驱动（Kubernetes 动态资源分配），例如 NVIDIA 或 HAMi 的 DRA 驱动 |

来源：[`internal/objects/workspaces/gpu.go`](../../../../../../internal/objects/workspaces/gpu.go)、
[`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go)（`GPUConfig`）。

## 前提条件 {#prerequisites}

按你的 `gpu.mode` 检查对应条目。`nvidia-smi` 在 GPU <KubernetesNode>节点</KubernetesNode>上运行，其余命令在本机运行。

<Prerequisites>
<Prerequisite title="GPU 节点装有 NVIDIA 驱动" command="nvidia-smi">

在每个 GPU 节点上运行。它会列出 GPU 和驱动版本。

</Prerequisite>
<Prerequisite title="Extended：节点公布了 GPU 资源" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

设备插件或 HAMi 会注册 `nvidia.com/gpu`。`<none>` 表示没有插件为该节点提供服务。资源名必须与 <RcManager>manager</RcManager> 的 `gpu` 配置一致，见[扩展资源](#extended-resources-device-plugin-or-hami)。

</Prerequisite>
<Prerequisite title="DRA：resource.k8s.io/v1 API 和一个 DeviceClass" command="kubectl api-versions | grep resource.k8s.io
kubectl get deviceclasses">

DRA 驱动会发布 `gpu.dra.deviceClassName` 所指的 DeviceClass。

</Prerequisite>
<Prerequisite title="manager 的 GPU 配置" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A8 'gpu:'">

没有 `gpu` 配置表示使用 `Extended` 模式和 HAMi 的资源名。

</Prerequisite>
<Prerequisite title="一个包含所需 CUDA 用户态工具的 runner 镜像">

`nvidia-smi` 本身来自设备插件或 <KubernetesDRA /> 驱动挂载的驱动文件。

</Prerequisite>
</Prerequisites>

## 为 Workspace 申请 GPU {#request-gpus-for-a-workspace}

`rcctl workspace create`、`rcctl run` 和 `rcctl exec`（用于新 <RcWorkspace /> 时）会设置 `spec.gpu`：

```sh
# One whole GPU
rcctl -n development workspace create train --gpu 1

# A shared slice: 8 GiB of device memory and 30% of the compute of one GPU
rcctl -n development workspace create infer --gpu 1 --gpu-vram 8Gi --gpu-cores 30
```

| 标志 | 字段 | 含义 |
| --- | --- | --- |
| `--gpu COUNT` | `spec.gpu.count` | GPU 数量，至少为 `1`。 |
| `--gpu-vram QUANTITY` | `spec.gpu.memory` | 每块 GPU 的显存。以整 MiB 申请，向上取整（HAMi 使用的单位）。 |
| `--gpu-cores PERCENT` | `spec.gpu.cores` | 每块 GPU 算力的百分比，`0` 到 `100`。在 `DRA` 模式下，`0` 表示尽力而为的共享。 |
| 无 | `spec.gpu.deviceClassName` | 该 Workspace 使用的 <KubernetesDRA /> DeviceClass。覆盖 `gpu.dra.deviceClassName`。在 `Extended` 模式下忽略。 |

在清单中写同样的请求：

```yaml
spec:
  gpu:
    count: 1
    memory: 8Gi
    cores: 30
```

有两个更底层的选项可以绕过 `spec.gpu`：

- `rcctl workspace create --gpu-resource NAME=QUANTITY` 把任意扩展资源加入 `spec.resources` 的 requests 和 limits，例如 `--gpu-resource example.com/fpga=1`。
- `rcctl workspace create --resource-claim NAME=TEMPLATE` 把一个 DRA 声明加入 `spec.resourceClaims`，来源是你自己管理的 ResourceClaimTemplate 或 ResourceClaim。rc 把它挂到运行时容器上，启用 <TechDocker /> 时也挂到 Docker sidecar 上。

::: warning GPU Workspace 冷启动
带有 `spec.gpu` 或 `spec.resourceClaims` 的 Workspace 永远不会从 <RcWorkspaceWarmPool /> 认领。见[预热池](../../operate/warm-pools.md)。
:::

## 配置 manager {#configure-the-manager}

### 扩展资源（设备插件或 HAMi） {#extended-resources-device-plugin-or-hami}

默认值与 HAMi 注册的资源名一致，所以 HAMi 集群无需任何设置：

| 字段 | manager 标志 | 默认值 | 接收 |
| --- | --- | --- | --- |
| `gpu.resource` | `--gpu-resource` | `nvidia.com/gpu` | `spec.gpu.count` |
| `gpu.memoryResource` | `--gpu-memory-resource` | `nvidia.com/gpumem` | `spec.gpu.memory`，单位 MiB |
| `gpu.coresResource` | `--gpu-cores-resource` | `nvidia.com/gpucores` | `spec.gpu.cores` |

使用普通 NVIDIA 设备插件时，只有 `nvidia.com/gpu`。用 `--gpu` 申请整块 GPU，不要设置 `--gpu-vram` 和 `--gpu-cores`。如果你的 HAMi 安装使用了其他名称，在 [`rc-manager-config`](../../../configuration/manager-config.md#use-dra-for-gpus) 中设置：

```yaml
managerConfig:
  config:
    gpu:
      mode: Extended
      resource: nvidia.com/gpu
      memoryResource: nvidia.com/gpumem
      coresResource: nvidia.com/gpucores
```

不要混淆 <RcManager>manager</RcManager> 标志 `--gpu-resource`（`spec.gpu.count` 对应的资源名）和 `rcctl` 标志 `--gpu-resource NAME=QUANTITY`（原始扩展资源请求）。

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
| `gpu.dra.deviceClassName` | 无 | `DRA` 模式下必填，除非每个 GPU <RcWorkspace /> 都设置了 `spec.gpu.deviceClassName`。 |
| `gpu.dra.driverType` | `HostDevice` | `HostDevice`：驱动暴露宿主机 GPU 设备节点（用于 `runc`、<TechSysbox />、<TechGvisor />）。`VFIO`：PCIe 直通进虚拟机（用于 <TechKata>Kata</TechKata>）。 |
| `gpu.dra.memoryCapacityKey` | `memory` | `spec.gpu.memory` 填入的 <KubernetesDRA /> 容量。 |
| `gpu.dra.coresCapacityKey` | `cores` | `spec.gpu.cores` 填入的 DRA 容量。 |

对每个 GPU Workspace，rc 创建一个名为 `<workspace>-gpu-<hash>`、由该 Workspace 拥有的 ResourceClaimTemplate。模板的 spec 不可变，所以修改 `spec.gpu` 会生成新模板并重建 <KubernetesPod />。没有 Pod 使用旧模板后，rc 会删除它。Workspace 挂起时，<Kubernetes /> 释放该声明。

`charts/rc/examples/values-sysbox-dra-gpu.yaml` 是一个完整的 DRA 预设，包含 Sysbox 和 <TechDocker>Docker-in-Docker</TechDocker>。

## 匹配运行时 {#match-the-runtime}

每种运行时以自己的方式传递 GPU。rc 从运行时的 <RcRuntimeDefinition />（[`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)）中读取这一点：

| <KubernetesRuntimeClass /> 名称前缀 | GPU 模式 | GPU 如何到达 |
| --- | --- | --- |
| 其他任何名称（`runc`、无 RuntimeClass） | `HostDevice` | 宿主机设备节点 |
| `sysbox` | `HostDevice` | 宿主机设备节点 |
| `gvisor` 或 `runsc` | `NVProxy` | <TechGvisor /> 的 `nvproxy` 透传 CUDA 调用 |
| `kata` | `VFIO` | PCIe 直通进 microVM |

在 `Extended` 模式下，所有运行时都被接受。在 `DRA` 模式下，驱动类型必须适配运行时：`driverType: HostDevice` 服务 `HostDevice` 和 `NVProxy` 运行时，`driverType: VFIO` 只服务 `VFIO`（<TechKata>Kata</TechKata>）。不匹配时 <RcWorkspace /> 被阻塞，原因为 `GPUModeUnserved`。[RuntimeDefinition](../../../configuration/runtime-definitions.md) 可以修改运行时的 GPU 模式（`capabilities.resources.gpu`）。

## Docker-in-Docker 中的 GPU {#gpus-inside-docker-in-docker}

带有 `spec.docker` 的 <RcWorkspace /> 在名为 `docker` 的 sidecar 容器中运行 `dockerd`。只有 sidecar 拿到 GPU 时，你用 `docker run` 启动的容器才能使用 GPU：

| 配置 | 嵌套 `docker run` 能否拿到 GPU？ |
| --- | --- |
| `gpu.mode: DRA`，运行时模式 `HostDevice` 或 `NVProxy` | 能 |
| `gpu.mode: DRA`，运行时模式 `VFIO`（<TechKata>Kata</TechKata>） | 不能。VFIO 把 GPU 交给虚拟机，rc 不写 CDI spec。 |
| `gpu.mode: Extended`（设备插件或 HAMi 扩展资源） | 不能。扩展资源只到达申请它的运行时容器。 |
| 只有 `spec.resourceClaims` | 声明会到达 sidecar，但 rc 不写 CDI spec。 |

`DRA` 模式下的工作方式：

1. rc 把 `rc-gpu` 声明同时挂到运行时容器和 `docker` sidecar 上。
2. 在 sidecar 中，`rc-kube` 在 `dockerd` 启动前运行 `gpu-cdi` <RcModule />。它检查 `/dev/nvidia[0-9]*` 是否存在，并把 CNCF 容器设备接口（CDI）spec 写到 `/etc/cdi/nvidia.yaml`，设备名为 `nvidia.com/gpu=all`
   （[`internal/rckube/gpucdi`](../../../../../../internal/rckube/gpucdi/)、
   [`pkg/cdi/dind/nvidia`](../../../../../../pkg/cdi/dind/nvidia/)）。
3. 该 spec 列出它找到的 NVIDIA 设备节点、驱动库、`nvidia-smi` 和图形 ICD 文件。使用 HAMi 时，它还会传递 `/usr/local/vgpu`、`/etc/ld.so.preload` 和 `CUDA_DEVICE_*` 变量，使 HAMi 的显存和算力限制在嵌套容器内同样生效。
4. 嵌套容器按 CDI 名称申请设备：

   ```sh
   docker run --rm --device nvidia.com/gpu=all ubuntu nvidia-smi
   ```

设置 `docker.lazy: true` 时，`dockerd` 在第一次 <TechDocker /> socket 连接时启动，而不是在 <KubernetesPod /> 启动时。`gpu-cdi` Module 仍在 sidecar 启动时运行，所以 spec 在 `dockerd` 首次启动前已经就位。如果设备节点不存在，该 Module 失败，Docker 不会启动。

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

使用 HAMi 时，<RcWorkspace /> 内的 `nvidia-smi` 显示的是你申请的显存上限，而不是整张卡。

## 故障排查 {#troubleshooting}

| 现象 | 可能原因 | 解决方法 |
| --- | --- | --- |
| `Ready=False`，原因 `Unschedulable` | 没有<KubernetesNode>节点</KubernetesNode>具备所申请的资源，或 `gpu.*` 名称与设备插件不一致。 | 用 `kubectl describe node GPU_NODE` 中的 `Allocatable` 对照 `gpu` 部分。 |
| 原因 `GPUModeUnserved` | `gpu.dra.driverType` 不适配运行时（例如 <TechKata>Kata</TechKata> 配 `HostDevice`）。 | Kata 用 `VFIO`，其他用 `HostDevice`，或修改 <RcRuntimeDefinition />。 |
| 原因 `DRAPlanInvalid`：`neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set` | `gpu.mode: DRA` 但没有 DeviceClass。 | 设置 `gpu.dra.deviceClassName`。 |
| <RcWorkspace /> 内 `nvidia-smi: command not found` | 驱动没有挂载其工具，或镜像中没有。 | 检查设备插件或 <KubernetesDRA /> 驱动的配置，或把 CUDA 工具加入镜像。 |
| `docker run --device nvidia.com/gpu=all` 报未知设备 | sidecar 中没有 CDI spec：`Extended` 模式、Kata VFIO，或只有 `spec.resourceClaims`。 | 使用 `gpu.mode: DRA` 配合 `HostDevice` 运行时。检查 `kubectl exec POD -c docker -- cat /etc/cdi/nvidia.yaml`。 |
| GPU Workspace 中 <TechDocker /> 一直不启动 | `gpu-cdi` <RcModule /> 在 sidecar 中找不到 `/dev/nvidia*`。 | 检查 DRA 声明是否已分配：`kubectl get resourceclaims`。 |

## 下一步 {#next-steps}

- [选择运行时](../runtimes/README.md)：GPU <RcWorkspace /> 该用哪种运行时。
- [`gpu` 参考](../../../reference/manager-config.md#gpu)：所有字段。
