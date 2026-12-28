# GPUs

This page shows how to give <RcWorkspace>Workspaces</RcWorkspace> GPUs: as device-plugin resources or
as <Kubernetes /> <KubernetesDRA /> claims, with HAMi GPU sharing, and inside
[Docker-in-Docker](docker.md).

GPUs are a cluster feature. A cluster operator installs the GPU driver stack
on the <KubernetesNode>nodes</KubernetesNode> and sets the <RcManager>manager</RcManager>'s `gpu` section once. Then each Workspace
asks for GPUs.

A Workspace asks for GPUs with `spec.gpu`. You do not name a device plugin's
resources there. The manager's `gpu` section decides how that request reaches
the <KubernetesPod />:

| `gpu.mode` | What the Pod gets | Use it with |
| --- | --- | --- |
| `Extended` (default) | Extended resources in the runtime container's requests and limits, such as `nvidia.com/gpu: 1` | The NVIDIA device plugin, or [HAMi](https://github.com/Project-HAMi/HAMi) for shared GPUs |
| `DRA` | A Workspace-owned `resource.k8s.io/v1` ResourceClaimTemplate, attached as the Pod claim `rc-gpu` | A DRA GPU driver (Kubernetes Dynamic Resource Allocation), for example NVIDIA's or HAMi's DRA driver |

Sources: [`internal/objects/workspaces/gpu.go`](../../../../../../internal/objects/workspaces/gpu.go),
[`internal/managerconfig/types.go`](../../../../../../internal/managerconfig/types.go) (`GPUConfig`).

## Prerequisites {#prerequisites}

Check the items for your `gpu.mode`. The `nvidia-smi` check runs on a GPU <KubernetesNode>node</KubernetesNode>;
the others run from your machine.

<Prerequisites>
<Prerequisite title="The NVIDIA driver on the GPU nodes" command="nvidia-smi">

Run it on each GPU node. It lists the GPUs and the driver version.

</Prerequisite>
<Prerequisite title="Extended: the nodes advertise GPU resources" command="kubectl get nodes -o custom-columns='NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu'">

A device plugin, or HAMi, registers `nvidia.com/gpu`. `<none>` means no plugin serves the node. The names must match the <RcManager>manager</RcManager>'s `gpu` section, see [Extended resources](#extended-resources-device-plugin-or-hami).

</Prerequisite>
<Prerequisite title="DRA: the resource.k8s.io/v1 API and a DeviceClass" command="kubectl api-versions | grep resource.k8s.io
kubectl get deviceclasses">

Your <KubernetesDRA /> driver publishes the DeviceClass that `gpu.dra.deviceClassName` names.

</Prerequisite>
<Prerequisite title="The manager's GPU settings" command="kubectl -n rc-system get configmap rc-manager-config -o yaml | grep -A8 'gpu:'">

No `gpu` section means `Extended` mode with the HAMi resource names.

</Prerequisite>
<Prerequisite title="A runner image with the CUDA user-space tools you need">

`nvidia-smi` itself comes from the driver mounts of your device plugin or DRA driver.

</Prerequisite>
</Prerequisites>

## Request GPUs for a Workspace

`rcctl workspace create`, `rcctl run`, and `rcctl exec` (for a
new <RcWorkspace />) set `spec.gpu`:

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

The same request in a manifest:

```yaml
spec:
  gpu:
    count: 1
    memory: 8Gi
    cores: 30
```

Two lower-level options skip `spec.gpu`:

- `rcctl workspace create --gpu-resource NAME=QUANTITY` adds any extended
  resource to `spec.resources` requests and limits, for example
  `--gpu-resource example.com/fpga=1`.
- `rcctl workspace create --resource-claim NAME=TEMPLATE` adds a DRA claim to
  `spec.resourceClaims`, from a ResourceClaimTemplate or ResourceClaim you
  manage yourself. rc attaches it to the runtime container and, when <TechDocker /> is
  on, to the Docker sidecar.

::: warning GPU Workspaces start cold
A Workspace with `spec.gpu` or `spec.resourceClaims` is never claimed from
a <RcWorkspaceWarmPool />. See [Warm pools](../../operate/warm-pools.md).
:::

## Configure the manager

### Extended resources (device plugin or HAMi)

The defaults match the resource names that HAMi registers, so a HAMi cluster
needs no settings:

| Field | Manager flag | Default | Gets |
| --- | --- | --- | --- |
| `gpu.resource` | `--gpu-resource` | `nvidia.com/gpu` | `spec.gpu.count` |
| `gpu.memoryResource` | `--gpu-memory-resource` | `nvidia.com/gpumem` | `spec.gpu.memory`, in MiB |
| `gpu.coresResource` | `--gpu-cores-resource` | `nvidia.com/gpucores` | `spec.gpu.cores` |

With the plain NVIDIA device plugin, only `nvidia.com/gpu` exists. Ask for
whole GPUs with `--gpu` and leave `--gpu-vram` and `--gpu-cores` unset. If
your HAMi install uses other names, set them in [`rc-manager-config`](../../../configuration/manager-config.md#use-dra-for-gpus):

```yaml
managerConfig:
  config:
    gpu:
      mode: Extended
      resource: nvidia.com/gpu
      memoryResource: nvidia.com/gpumem
      coresResource: nvidia.com/gpucores
```

Do not confuse the <RcManager>manager</RcManager> flag `--gpu-resource` (the resource name for
`spec.gpu.count`) with the `rcctl` flag `--gpu-resource NAME=QUANTITY` (a raw
extended resource request).

### DRA claims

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
| `gpu.dra.driverType` | `HostDevice` | `HostDevice`: the driver exposes host GPU device nodes (for `runc`, <TechSysbox />, <TechGvisor />). `VFIO`: PCIe passthrough into a VM (for <TechKata>Kata</TechKata>). |
| `gpu.dra.memoryCapacityKey` | `memory` | The <KubernetesDRA /> capacity that `spec.gpu.memory` fills. |
| `gpu.dra.coresCapacityKey` | `cores` | The DRA capacity that `spec.gpu.cores` fills. |

For each GPU Workspace, rc creates a ResourceClaimTemplate named
`<workspace>-gpu-<hash>`, owned by the Workspace. The template spec is
immutable, so a change of `spec.gpu` makes a new template and rebuilds
the <KubernetesPod />. rc deletes the old template once no Pod uses it. <Kubernetes /> releases the
claim when the Workspace suspends.

`charts/rc/examples/values-sysbox-dra-gpu.yaml` is a complete DRA preset with
Sysbox and <TechDocker>Docker-in-Docker</TechDocker>.

## Match the runtime

Each runtime passes GPUs in its own way. rc reads this from
the runtime's <RcRuntimeDefinition /> ([`pkg/k8s/runtimedef/defaults.go`](../../../../../../pkg/k8s/runtimedef/defaults.go)):

| <KubernetesRuntimeClass /> name starts with | GPU mode | How the GPU arrives |
| --- | --- | --- |
| anything else (`runc`, no RuntimeClass) | `HostDevice` | Host device nodes |
| `sysbox` | `HostDevice` | Host device nodes |
| `gvisor` or `runsc` | `NVProxy` | <TechGvisor />'s `nvproxy` passes CUDA calls through |
| `kata` | `VFIO` | PCIe passthrough into the microVM |

In `Extended` mode, every runtime is accepted. In `DRA` mode, the driver type
must fit the runtime: `driverType: HostDevice` serves `HostDevice` and
`NVProxy` runtimes, and `driverType: VFIO` serves only `VFIO` (<TechKata>Kata</TechKata>). A
mismatch blocks the <RcWorkspace /> with reason `GPUModeUnserved`. A
[RuntimeDefinition](../../../configuration/runtime-definitions.md) can change a
runtime's GPU mode (`capabilities.resources.gpu`).

## GPUs inside Docker-in-Docker

A <RcWorkspace /> with `spec.docker` runs `dockerd` in a sidecar container named
`docker`. Containers you start with `docker run` can use the GPU only when
the sidecar receives it:

| Setup | Nested `docker run` gets the GPU? |
| --- | --- |
| `gpu.mode: DRA`, runtime mode `HostDevice` or `NVProxy` | Yes |
| `gpu.mode: DRA`, runtime mode `VFIO` (<TechKata>Kata</TechKata>) | No. VFIO hands the GPU to the VM, and rc writes no CDI spec. |
| `gpu.mode: Extended` (device plugin or HAMi extended resources) | No. Extended resources reach only the runtime container that requests them. |
| Only `spec.resourceClaims` | The claim reaches the sidecar, but rc writes no CDI spec. |

How it works in `DRA` mode:

1. rc attaches the `rc-gpu` claim to both the runtime container and the
   `docker` sidecar.
2. In the sidecar, `rc-kube` runs the `gpu-cdi` <RcModule /> before `dockerd`
   starts. It checks that `/dev/nvidia[0-9]*` exists and writes a CNCF
   Container Device Interface (CDI) spec to `/etc/cdi/nvidia.yaml`, with
   the device `nvidia.com/gpu=all`
   ([`internal/rckube/gpucdi`](../../../../../../internal/rckube/gpucdi/),
   [`pkg/cdi/dind/nvidia`](../../../../../../pkg/cdi/dind/nvidia/)).
3. The spec lists the NVIDIA device nodes, driver libraries, `nvidia-smi`,
   and graphics ICD files it finds. With HAMi, it also passes
   `/usr/local/vgpu`, `/etc/ld.so.preload`, and the `CUDA_DEVICE_*`
   variables, so HAMi's memory and compute limits apply inside nested
   containers too.
4. Nested containers ask for the device by its CDI name:

   ```sh
   docker run --rm --device nvidia.com/gpu=all ubuntu nvidia-smi
   ```

With `docker.lazy: true`, `dockerd` starts on the first <TechDocker /> socket
connection instead of at <KubernetesPod /> start. The `gpu-cdi` Module still runs when the
sidecar starts, so the spec is in place before the first `dockerd` start. If
the device nodes are missing, the Module fails and Docker does not start.

## Verify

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

With HAMi, `nvidia-smi` inside the <RcWorkspace /> shows the memory limit you asked
for, not the whole card.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `Ready=False`, reason `Unschedulable` | No <KubernetesNode>node</KubernetesNode> has the requested resources, or `gpu.*` names do not match the device plugin. | Compare `Allocatable` in `kubectl describe node GPU_NODE` with the `gpu` section. |
| Reason `GPUModeUnserved` | `gpu.dra.driverType` does not fit the runtime (for example `HostDevice` with <TechKata>Kata</TechKata>). | Use `VFIO` for Kata, `HostDevice` for the others, or change the <RcRuntimeDefinition />. |
| Reason `DRAPlanInvalid`: `neither spec.gpu.deviceClassName nor manager gpu.dra.deviceClassName is set` | `gpu.mode: DRA` without a DeviceClass. | Set `gpu.dra.deviceClassName`. |
| `nvidia-smi: command not found` in the <RcWorkspace /> | The driver did not mount its tools, or the image has none. | Check the device plugin or <KubernetesDRA /> driver configuration, or add the CUDA tools to the image. |
| `docker run --device nvidia.com/gpu=all` fails with an unknown device | No CDI spec in the sidecar: `Extended` mode, Kata VFIO, or only `spec.resourceClaims`. | Use `gpu.mode: DRA` with a `HostDevice` runtime. Check `kubectl exec POD -c docker -- cat /etc/cdi/nvidia.yaml`. |
| <TechDocker /> never starts in a GPU Workspace | The `gpu-cdi` <RcModule /> found no `/dev/nvidia*` in the sidecar. | Check that the DRA claim was allocated: `kubectl get resourceclaims`. |

## Next steps

- [Choose a Runtime](../runtimes/README.md): which runtime to run GPU <RcWorkspace>Workspaces</RcWorkspace> on.
- [`gpu` reference](../../../reference/manager-config.md#gpu): every field.
