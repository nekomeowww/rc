# GPUs

GPU access in rc is configured once per cluster by the operator and requested per <RcWorkspace /> through `spec.gpu`, without naming device-plugin resources in Workspace manifests. The <RcManager>manager</RcManager>'s `gpu` configuration controls how that request is projected onto the <KubernetesPod />—as extended resources, <Kubernetes /> <KubernetesDRA /> claims, HAMi shared slices, or inside [Docker-in-Docker](docker.md):

| `gpu.mode` | What the Pod gets | Use it with |
| --- | --- | --- |
| `Extended` (default) | Extended resources in the runtime container's requests and limits, such as `nvidia.com/gpu: 1` | The NVIDIA device plugin, or [HAMi](https://github.com/Project-HAMi/HAMi) for shared GPUs |
| `DRA` | A Workspace-owned `resource.k8s.io/v1` ResourceClaimTemplate, attached as the Pod claim `rc-gpu` | A DRA GPU driver (Kubernetes Dynamic Resource Allocation), for example NVIDIA's or HAMi's DRA driver |

Sources: [`internal/objects/workspaces/gpu.go`](../../../../../../internal/objects/workspaces/gpu.go), [`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go) (`GPUConfig`).

## Prerequisites {#prerequisites}

Verify the prerequisites for your `gpu.mode`. Run `nvidia-smi` on each GPU <KubernetesNode>node</KubernetesNode>; run all other checks from your workstation.

<Prerequisites>
<Prerequisite title="The NVIDIA driver on the GPU nodes" command="nvidia-smi">

Run on each GPU node to confirm the attached GPUs and driver version.

</Prerequisite>
<Prerequisite title="Extended: the nodes advertise GPU resources" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

The device plugin or HAMi must register `nvidia.com/gpu` (`<none>` means no plugin serves the node). Resource names must match the <RcManager>manager</RcManager>'s `gpu` configuration; see [Extended resources](#extended-resources-device-plugin-or-hami).

</Prerequisite>
<Prerequisite title="DRA: the resource.k8s.io/v1 API and a DeviceClass" command="kubectl api-versions | grep resource.k8s.io
kubectl get deviceclasses">

Confirm the <KubernetesDRA /> driver publishes the DeviceClass referenced by `gpu.dra.deviceClassName`.

</Prerequisite>
<Prerequisite title="The manager's GPU settings" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A8 'gpu:'">

An omitted `gpu` section defaults to `Extended` mode with HAMi resource names.

</Prerequisite>
<Prerequisite title="A runner image with the CUDA user-space tools you need">

The device plugin or DRA driver mounts `nvidia-smi` and driver libraries; user-space CUDA toolkits come from the <RcRunnerImage>runner image</RcRunnerImage>.

</Prerequisite>
</Prerequisites>

## Request GPUs for a Workspace {#request-gpus-for-a-workspace}

`rcctl workspace create`, `rcctl run`, and `rcctl exec` (when creating a new <RcWorkspace />) populate `spec.gpu`:

```sh
# One whole GPU
rcctl -n development workspace create train --gpu 1

# A shared slice: 8 GiB of device memory and 30% of the compute of one GPU
rcctl -n development workspace create infer --gpu 1 --gpu-vram 8Gi --gpu-cores 30
```

| Flag | Field | Meaning |
| --- | --- | --- |
| `--gpu COUNT` | `spec.gpu.count` | Number of GPUs. At least `1`. |
| `--gpu-vram QUANTITY` | `spec.gpu.memory` | Device memory per GPU. Requested in whole MiB, rounded up (the unit HAMi uses). |
| `--gpu-cores PERCENT` | `spec.gpu.cores` | Percentage of each GPU's compute, `0` to `100`. In `DRA` mode, `0` asks for best-effort sharing. |
| none | `spec.gpu.deviceClassName` | The <KubernetesDRA /> DeviceClass for this Workspace. Overrides `gpu.dra.deviceClassName`. Ignored in `Extended` mode. |

Equivalent manifest:

```yaml
spec:
  gpu:
    count: 1
    memory: 8Gi
    cores: 30
```

Lower-level options bypass `spec.gpu`:

- **Raw extended resources:** `rcctl workspace create --gpu-resource NAME=QUANTITY` adds any extended resource to `spec.resources` requests and limits (e.g., `--gpu-resource example.com/fpga=1`).
- **User-managed DRA claims:** `rcctl workspace create --resource-claim NAME=TEMPLATE` attaches an external ResourceClaimTemplate or ResourceClaim via `spec.resourceClaims` to the runtime container and, when <TechDocker /> is enabled, to the `docker` sidecar.

::: warning GPU Workspaces start cold
A Workspace with `spec.gpu` or `spec.resourceClaims` is never claimed from a <RcWorkspaceWarmPool />. See [Warm pools](../../operate/warm-pools.md).
:::

## Configure the manager {#configure-the-manager}

### Extended resources (device plugin or HAMi) {#extended-resources-device-plugin-or-hami}

Default resource names match HAMi, so a standard HAMi installation requires no extra manager configuration:

| Field | Manager flag | Default | Gets |
| --- | --- | --- | --- |
| `gpu.resource` | `--gpu-resource` | `nvidia.com/gpu` | `spec.gpu.count` |
| `gpu.memoryResource` | `--gpu-memory-resource` | `nvidia.com/gpumem` | `spec.gpu.memory`, in MiB |
| `gpu.coresResource` | `--gpu-cores-resource` | `nvidia.com/gpucores` | `spec.gpu.cores` |

- **NVIDIA device plugin:** Advertises only `nvidia.com/gpu`. Request whole GPUs with `--gpu` and leave `--gpu-vram` and `--gpu-cores` unset.
- **Custom HAMi resource names:** Override them in [`rc-manager-config`](../../../configuration/manager-config.md#use-dra-for-gpus):

```yaml
managerConfig:
  config:
    gpu:
      mode: Extended
      resource: nvidia.com/gpu
      memoryResource: nvidia.com/gpumem
      coresResource: nvidia.com/gpucores
```

- **Flag distinction:** The <RcManager>manager</RcManager> flag `--gpu-resource` sets the resource name mapped to `spec.gpu.count`; the <Rcctl /> flag `--gpu-resource NAME=QUANTITY` injects a raw extended resource request.

### DRA claims {#dra-claims}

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

| Field | Default | Meaning |
| --- | --- | --- |
| `gpu.dra.deviceClassName` | none | Required in `DRA` mode, unless every GPU <RcWorkspace /> sets `spec.gpu.deviceClassName`. |
| `gpu.dra.driverType` | `HostDevice` | `HostDevice`: the driver exposes host GPU device nodes (for <TechRunc />, <TechSysbox />, <TechGvisor />). `VFIO`: PCIe passthrough into a VM (for <TechKata>Kata</TechKata>). |
| `gpu.dra.memoryCapacityKey` | `memory` | The <KubernetesDRA /> capacity that `spec.gpu.memory` fills. |
| `gpu.dra.coresCapacityKey` | `cores` | The DRA capacity that `spec.gpu.cores` fills. |

Claim template lifecycle:

- **Ownership and immutability:** For each GPU Workspace, rc creates a Workspace-owned ResourceClaimTemplate named `<workspace>-gpu-<hash>`. Because the template spec is immutable, changing `spec.gpu` creates a new template and rebuilds the <KubernetesPod />.
- **Cleanup and suspend:** rc deletes superseded templates once no Pod references them; <Kubernetes /> releases the claim when the Workspace suspends.
- **Reference values:** `charts/rc/examples/values-sysbox-dra-gpu.yaml` provides a complete DRA preset combining Sysbox and <TechDocker>Docker-in-Docker</TechDocker>.

## Match the runtime {#match-the-runtime}

Each runtime exposes GPUs according to the GPU mode declared in its <RcRuntimeDefinition /> ([`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)):

| <KubernetesRuntimeClass /> name starts with | GPU mode | How the GPU arrives |
| --- | --- | --- |
| anything else (`runc`, no RuntimeClass) | `HostDevice` | Host device nodes |
| `sysbox` | `HostDevice` | Host device nodes |
| `gvisor` or `runsc` | `NVProxy` | <TechGvisor />'s `nvproxy` passes CUDA calls through |
| `kata` | `VFIO` | PCIe passthrough into the microVM |

Compatibility rules:

- **`Extended` mode:** Accepted on every runtime.
- **`DRA` mode:** `gpu.dra.driverType` must match the runtime—`HostDevice` serves `HostDevice` and `NVProxy` runtimes, while `VFIO` serves only `VFIO` (<TechKata>Kata</TechKata>). Mismatches block the <RcWorkspace /> with reason `GPUModeUnserved`.
- **Overrides:** Change a runtime's GPU mode via `capabilities.resources.gpu` in a [RuntimeDefinition](../../../configuration/runtime-definitions.md).

## GPUs inside Docker-in-Docker {#gpus-inside-docker-in-docker}

When `spec.docker` is enabled, `dockerd` runs in the `docker` sidecar container. Nested `docker run` workloads can access GPUs only when the sidecar receives the device and a CDI spec:

| Setup | Nested `docker run` gets the GPU? |
| --- | --- |
| `gpu.mode: DRA`, runtime mode `HostDevice` or `NVProxy` | Yes |
| `gpu.mode: DRA`, runtime mode `VFIO` (<TechKata>Kata</TechKata>) | No. VFIO hands the GPU to the VM, and rc writes no CDI spec. |
| `gpu.mode: Extended` (device plugin or HAMi extended resources) | No. Extended resources reach only the runtime container that requests them. |
| Only `spec.resourceClaims` | The claim reaches the sidecar, but rc writes no CDI spec. |

How `DRA` mode wires nested GPUs:

1. rc attaches the `rc-gpu` claim to both the runtime container and the `docker` sidecar.
2. Before starting `dockerd`, `rc-kube` runs the `gpu-cdi` <RcModule /> inside the sidecar ([`internal/rckube/gpucdi`](../../../../../../internal/rckube/gpucdi/), [`pkg/cdi/dind/nvidia`](../../../../../../pkg/cdi/dind/nvidia/)). It verifies `/dev/nvidia[0-9]*` exists and generates a CNCF Container Device Interface (CDI) spec at `/etc/cdi/nvidia.yaml` exposing `nvidia.com/gpu=all`.
3. The CDI spec includes discovered NVIDIA device nodes, driver libraries, `nvidia-smi`, and graphics ICD files. Under HAMi, it also propagates `/usr/local/vgpu`, `/etc/ld.so.preload`, and `CUDA_DEVICE_*` environment variables so memory and compute limits hold inside nested containers.
4. Nested containers request the CDI device directly:

   ```sh
   docker run --rm --device nvidia.com/gpu=all ubuntu nvidia-smi
   ```

With `docker.lazy: true`, `dockerd` starts on the first <TechDocker /> socket connection rather than at <KubernetesPod /> startup. The `gpu-cdi` Module still runs immediately when the sidecar starts so `/etc/cdi/nvidia.yaml` is ready beforehand; if `/dev/nvidia*` nodes are missing, the Module fails and Docker does not start.

## Verify {#verify}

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

Under HAMi, `nvidia-smi` inside the <RcWorkspace /> reports the requested memory limit rather than the full physical card.

## Troubleshooting {#troubleshooting}

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `Ready=False`, reason `Unschedulable` | No <KubernetesNode>node</KubernetesNode> has the requested resources, or `gpu.*` names do not match the device plugin. | Compare `Allocatable` in `kubectl describe node GPU_NODE` with the `gpu` section. |
| Reason `GPUModeUnserved` | `gpu.dra.driverType` does not fit the runtime (for example `HostDevice` with <TechKata>Kata</TechKata>). | Use `VFIO` for Kata, `HostDevice` for the others, or change the <RcRuntimeDefinition />. |
| Reason `DRAPlanInvalid`: `neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set` | `gpu.mode: DRA` without a DeviceClass. | Set `gpu.dra.deviceClassName`. |
| `nvidia-smi: command not found` in the <RcWorkspace /> | The driver did not mount its tools, or the image has none. | Check the device plugin or <KubernetesDRA /> driver configuration, or add the CUDA tools to the image. |
| `docker run --device nvidia.com/gpu=all` fails with an unknown device | No CDI spec in the sidecar: `Extended` mode, Kata VFIO, or only `spec.resourceClaims`. | Use `gpu.mode: DRA` with a `HostDevice` runtime. Check `kubectl exec POD -c docker -- cat /etc/cdi/nvidia.yaml`. |
| <TechDocker /> never starts in a GPU Workspace | The `gpu-cdi` <RcModule /> found no `/dev/nvidia*` in the sidecar. | Check that the DRA claim was allocated: `kubectl get resourceclaims`. |

## Next steps {#next-steps}

- [Choose a Runtime](../runtimes/README.md): select the isolation runtime for GPU <RcWorkspace>Workspaces</RcWorkspace>.
- [`gpu` reference](../../../reference/manager-config.md#gpu): complete field reference.
