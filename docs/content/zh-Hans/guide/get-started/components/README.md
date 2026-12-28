<script setup>
import ComponentGrid from '../../../../../.vitepress/components/components-list/ComponentGrid.vue'
import { componentNodeDetails } from '../../../../../.vitepress/components/components-list/nodeDetails'
import { provideMermaidDetails } from '../../../../../.vitepress/components/shared/mermaidDetails'

const sourceBase = 'https://github.com/nekomeowww/rc/tree/main'

const labels = {
  kinds: {
    binary: '二进制',
    package: '包',
    module: 'Go 模块',
    integration: '集成',
  },
  does: '它做什么',
  talks: '与谁通信',
  readMore: '延伸阅读',
  source: '源码',
  close: '关闭',
  open: '查看详情：',
}

const groups = [
  {
    id: 'control-plane',
    title: '控制面',
    hint: '运行在 manager 命名空间中，紧挨着 Kubernetes API server。',
    icon: 'i-lucide-server-cog',
    items: [
      {
        icon: 'i-lucide-server-cog',
        name: 'rc-manager',
        role: '把 rc 资源变成 Pod、PVC、Job 和 Secret 的控制器。',
        kind: 'binary',
        path: 'cmd/rc-manager',
        does: '运行 `configs`、`workspaces`、`repositories` 和 `devices` 四个 API 组的控制器。从 `rc-manager-config` ConfigMap 读取集群级默认值，manager 参数优先于它。它不注册准入 webhook：由 CRD schema 和控制器做校验，问题以 status condition 的形式呈现。',
        talks: 'Kubernetes API server。通过 Pod exec 和 `rc-kube` 进程桥访问 Workspace Pod。用管理员 token 调用 needy 守护进程。开启归档时访问 S3 和 STS。',
        links: [
          { text: '组件：rc-manager', link: '../../../configuration/components.md#rc-manager' },
          { text: 'Manager 配置', link: '../../../configuration/manager-config.md' },
          { text: 'rc-manager 参考', link: '../../../reference/cli/rc-manager.md' },
        ],
      },
      {
        icon: 'i-lucide-shield-check',
        name: 'Sandbox Gateway',
        role: 'E2B、OpenSandbox 和 SSH 客户端的公共入口。可选。',
        kind: 'package',
        path: 'internal/datad/gateway',
        does: '校验 Workspace 访问令牌（或签名的 `/files` URL），找到 Workspace Pod，再通过 mTLS 转发请求。它是独立的 Deployment `<release>-data-plane-gateway`，以 `/manager data-plane-gateway` 运行 manager 镜像。',
        talks: '通过 HTTP、SSH 或单个 TLS 端口连接的客户端。只读访问 Kubernetes API server。Workspace Pod 中的 `datad` 服务器，它们只接受网关的 SPIFFE ID。',
        links: [
          { text: 'datad', link: '../../connect/data-plane.md' },
          { text: 'Sandbox Gateway 与 mTLS', link: '../../operate/security/sandbox-gateway.md' },
          { text: '组件：Sandbox Gateway', link: '../../../configuration/components.md#data-plane-gateway' },
        ],
      },
      {
        icon: 'i-lucide-bot',
        name: 'Actor',
        role: '把 needy 放到 Kubernetes 上：每个命名空间一个守护进程，每个 Actor 一个 runner Pod。',
        kind: 'package',
        path: 'internal/objects/workspaces/needy',
        does: 'needy 在没有网络接口的 Firecracker VM 中运行驱动程序，例如编码 Agent。rc 负责构建守护进程、bridge 和 runner 的 Pod。控制器在 `internal/controllers/needy`，`pkg/needy` 是 rc 调用守护进程 API 的客户端。`needy.image` 为空时关闭。',
        talks: 'runner 主动连接守护进程。manager 调用守护进程。Actor 的命令发往执行器 Workspace。',
        links: [
          { text: '组件：needy Actor', link: '../../../configuration/components.md#needy-actors' },
          { text: 'Actor 参考', link: '../../../reference/crds/workspaces/actor.md' },
        ],
      },
      {
        icon: 'i-lucide-archive',
        name: '存储归档',
        role: '保存已停止 Workspace 的 home，并在需要时恢复。',
        kind: 'package',
        path: 'internal/objects/workspaces/archive',
        does: '按三种格式规划归档：`kopia`（S3 中的文件级快照）、`ext4-block`（压缩后存入 S3 的已分配 ext4 块）和 `volume-snapshot`（CSI VolumeSnapshot）。`s3archive` 是唯一链接 AWS SDK 的包。',
        talks: 'manager 创建归档和恢复 Job。Job 使用按前缀限定的 STS 凭据写入 S3。`volume-snapshot` 使用你的 CSI 驱动。',
        links: [
          { text: '存储归档', link: '../../operate/storage-archive.md' },
        ],
      },
      {
        icon: 'i-lucide-microchip',
        name: '资源与 GPU',
        role: '决定 GPU 请求以什么方式到达 Workspace Pod。',
        kind: 'package',
        path: 'internal/objects/workspaces/gpu.go',
        does: '`gpu.mode: Extended` 时，Pod 请求 `nvidia.com/gpu` 这类扩展资源，配合 NVIDIA device plugin 或 HAMi 使用。`DRA` 时，Workspace 拥有一个 ResourceClaimTemplate（`pkg/k8s/resourceclaim`）。',
        talks: '你的 GPU device plugin 或 DRA 驱动。Docker sidecar 分到 GPU 时的 `gpu-cdi` Module。',
        links: [
          { text: 'GPU', link: '../../deploy/features/gpu.md' },
        ],
      },
    ],
  },
  {
    id: 'in-the-pod',
    title: 'Pod 内',
    hint: '运行在用户命名空间里的每个 Workspace 或 Device Pod 中。',
    icon: 'i-lucide-box',
    items: [
      {
        icon: 'i-lucide-gauge',
        name: 'Pod 监管进程',
        code: 'rc-kube',
        role: 'Pod 内的守护进程：进程、Module、健康检查和生命周期。',
        kind: 'binary',
        path: 'cmd/rc-kube',
        does: '每个 Linux Workspace Pod 和 Device Pod 的入口进程。它读取 Pod Manifest，运行所在容器的 Module：进程监管、生命周期动作、shell Activation（激活）、编辑会话和健康检查监听器。在 Docker sidecar 中它运行 `docker` 和 `gpu-cdi` Module。`rc-kube modules --probe` 会报告 Pod 实际提供了什么。',
        talks: '本地控制 socket。manager 和 `rcctl` 通过 Pod exec（`rc-kube process ...`）访问它。它以 ImageVolume 的形式来自 `runtime.rcKubeImage`，runner 镜像无需改动。',
        links: [
          { text: '组件：rc-kube', link: '../../../configuration/components.md#rc-kube' },
          { text: 'rc-kube 参考', link: '../../../reference/cli/rc-kube.md' },
        ],
      },
      {
        icon: 'i-lucide-layers',
        name: '环境构建器',
        code: 'enva',
        role: '检测、规划、构建并激活 EnvSpec。',
        kind: 'module',
        path: 'enva',
        does: '独立的 Go 模块，不引用 rc 的任何代码。它检测仓库中的工具链，规划要安装的内容，执行步骤，把变更的文件捕获为 OCI 层，并在 shell 中激活环境。它在 `rc-kube` 内运行：`rc-kube env build`（在 Build Pod 中分 prepare、run、publish 三个阶段）、`rc-kube env propose`，以及 `enva` 命令（`enva shell`、`enva run`）。',
        talks: '`rcctl env build`、`edit` 和 `commit` 经由 manager 启动它。它把层推送到 OCI registry，并写出供控制器读取的 BuildResult。',
        links: [
          { text: '环境', link: '../../environments/README.md' },
        ],
      },
      {
        icon: 'i-lucide-radio-tower',
        name: '沙箱服务器',
        code: 'datad',
        role: 'datad 的 Pod 侧：E2B envd、OpenSandbox execd、SSH 和设备服务器。',
        kind: 'package',
        path: 'internal/datad',
        does: '以 `rc-kube` Module 运行的 Pod 侧服务器：`envdserver`（E2B `envd`）、`execdserver`（OpenSandbox `execd`）、`sshserver`（shell、exec、PTY、SFTP、端口转发）和 `deviceserver`（Device 生命周期与硬件）。`dataplane` 负责装配它们的 SPIFFE 身份和监听器。manager 侧的另一半是 Sandbox Gateway。',
        talks: '网关，通过 mTLS 访问端口 `49983`（envd）、`44772`（execd）和 `2222`（SSH）。命令经由 `rc-kube` 监管进程执行。只有 Workspace 设置了 `spec.dataPlane.enabled` 时才运行。',
        links: [
          { text: '连接 Workspace', link: '../../connect/README.md' },
          { text: 'E2B SDK', link: '../../connect/e2b.md' },
          { text: 'OpenSandbox SDK', link: '../../connect/opensandbox.md' },
          { text: 'SSH', link: '../../connect/ssh.md' },
        ],
      },
      {
        icon: 'i-lucide-hard-drive',
        name: '块文件系统',
        code: 'blockdev',
        role: '在原始 Block PVC 上格式化、挂载并扩容 ext4。',
        kind: 'package',
        path: 'pkg/blockdev',
        does: '为原始 Block 设备（例如 Kata microVM 中的 virtio-blk）提供 ext4 格式化、挂载、扩容和卸载。`rc-kube mount-block`（`internal/rckube/blockmount`）在原生 sidecar 中运行：格式化空白设备，扩展文件系统，挂载它，并在 Pod 停止前一直保持挂载。',
        talks: 'kubelet 挂接原始设备。其他容器通过挂载传播看到挂载点。该 sidecar 是特权容器。',
        links: [
          { text: 'Block 卷如何挂载', link: '../../operate/storage-volumes.md#how-a-block-volume-is-mounted' },
        ],
      },
      {
        icon: 'i-lucide-container',
        name: 'Docker（DinD）',
        role: '在 Workspace 旁运行 dockerd，懒启动模式下首次使用时才启动。',
        kind: 'package',
        path: 'internal/rckube/dockerd',
        does: 'Docker sidecar 的 `docker` Module。它确认 Pod 提供了选定的 Docker 模式，运行 `dockerd`，并在它退出时重启。懒启动模式下，它立即绑定 Docker socket，在第一个客户端连接时再启动 `dockerd`。',
        talks: '通过 Docker socket 访问的 Workspace 进程。sidecar 分到 GPU 时的 `gpu-cdi` Module。',
        links: [
          { text: 'Docker', link: '../../deploy/features/docker.md' },
        ],
      },
      {
        icon: 'i-lucide-cpu',
        name: '带 GPU 的 Docker',
        role: '让嵌套的 Docker 容器使用 Pod 的 GPU。',
        kind: 'package',
        path: 'internal/rckube/gpucdi',
        does: 'Docker sidecar 的 `gpu-cdi` Module。它确认 NVIDIA 设备节点，并用 `pkg/cdi/dind/nvidia` 写入 CNCF CDI spec。只有 Pod Manifest 给 sidecar 分配了 GPU 时才运行。',
        talks: '读取 CDI spec 的 `dockerd`。',
        links: [
          { text: 'GPU', link: '../../deploy/features/gpu.md' },
        ],
      },
      {
        icon: 'i-lucide-memory-stick',
        name: 'LXCFS',
        role: '让 runc Workspace 看到自己的内存、CPU、运行时间和负载。',
        kind: 'integration',
        path: 'internal/k8s/podspec/volumes_lxcfs.go',
        does: 'rc 不安装 LXCFS。设置 `runtime.lxcfsDir` 后，manager 用 `hostPath` 卷把 LXCFS 提供的 `/proc` 和 `/sys` 文件挂进 Linux `runc` Workspace Pod。',
        talks: '你在每个 `runc` 节点上运行的 LXCFS 守护进程。',
        links: [
          { text: 'LXCFS', link: '../../deploy/features/lxcfs.md' },
        ],
      },
      {
        icon: 'i-lucide-smartphone',
        name: 'x86sim',
        role: '在 Device Pod 中驱动 rootless 的 x86sim Apple 模拟器。',
        kind: 'package',
        path: 'pkg/x86sim',
        does: '为 `x86sim` CLI 提供类型化的命令构建器、状态与缓存辅助函数，以及进程边界客户端。`device` Module（`internal/datad/deviceserver`）用它启动 guest，并提供生命周期和硬件服务。',
        talks: 'Device Pod 中的 `x86sim` 二进制。manager 调用生命周期服务。',
        links: [
          { text: 'Device 参考', link: '../../../reference/crds/devices/device.md' },
          { text: 'DeviceDefinition 参考', link: '../../../reference/crds/devices/device-definition.md' },
        ],
      },
    ],
  },
  {
    id: 'client',
    title: '客户端',
    hint: '运行在用户或 CI 机器上，不部署到集群。',
    icon: 'i-lucide-laptop',
    items: [
      {
        icon: 'i-lucide-terminal',
        name: 'rcctl',
        role: '面向用户、Agent 和运维人员的命令行工具。',
        kind: 'binary',
        path: 'cmd/rcctl',
        does: '创建和管理 Workspace、Environment、Repository、Worktree、Credential、Device 和执行记录。`rcctl doctor` 以只读方式检查集群。',
        talks: '使用你的 kubeconfig 访问 Kubernetes API server。通过 Pod exec 和 `rc-kube` 进程桥访问 Workspace Pod，因此不需要网关。',
        links: [
          { text: 'rcctl', link: '../../cli/README.md' },
          { text: 'rcctl 参考', link: '../../../reference/cli/rcctl.md' },
          { text: 'Doctor', link: '../../operate/doctor.md' },
        ],
      },
    ],
  },
  {
    id: 'libraries',
    title: '库',
    hint: '贡献者经常接触的 `pkg/` 下的包。',
    icon: 'i-lucide-library',
    items: [
      {
        icon: 'i-lucide-workflow',
        name: 'reconcilex',
        role: '把每个 rc 控制器写成一张阶段表来运行。',
        kind: 'package',
        path: 'pkg/k8s/reconcilex',
        does: '控制器声明一组 condition 和一张阶段表。每一轮从缓存读取，执行每个阶段的 Observe，只有依赖健康时才执行 Act，推导出 Ready，最后只写一次 status。',
        talks: 'controller-runtime。`internal/controllers` 下的每个控制器都使用它。',
        links: [
          { text: 'reconcilex README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/k8s/reconcilex/README.md' },
          { text: 'reconcilex', link: '../../../developer/tools/reconcilex.md' },
        ],
      },
      {
        icon: 'i-lucide-sliders-horizontal',
        name: 'cfval',
        role: '记住来源的类型化配置值。',
        kind: 'package',
        path: 'pkg/cfval',
        does: '从多层（默认值、显式值、观测值）中选出一个值，并记住它来自哪里。`cfvalgen` 生成器负责生成字段代码。',
        talks: 'Manager 配置（`internal/managerconfig`）和 manager 参数。',
        links: [
          { text: 'cfval README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/cfval/README.md' },
          { text: 'Manager 配置', link: '../../../configuration/manager-config.md' },
        ],
      },
      {
        icon: 'i-lucide-tags',
        name: 'metadatagen',
        role: '从同一份注册表生成 label 和 annotation 的代码与文档。',
        kind: 'package',
        path: 'pkg/metadatagen',
        does: '加载 `apis/metadata` 中的 YAML 注册表，生成 Go 常量、元数据目录和 Markdown 参考页。在 `make generate` 中运行。',
        talks: '`apis/kubernetes/metadata`，rc 的其他部分都引用它。',
        links: [
          { text: 'Label 与 annotation', link: '../../../reference/labels-and-annotations.md' },
        ],
      },
      {
        icon: 'i-lucide-book-text',
        name: 'refdoc',
        role: '渲染本站的参考页面。',
        kind: 'package',
        path: 'pkg/refdoc',
        does: '对 VitePress 安全的 Markdown 辅助函数，以及 `crddoc`（CRD schema）、`clidoc`（cobra 命令树）和 `helmdoc`（`values.yaml` 注释）。在 `make docs-reference` 中运行。',
        talks: 'CRD、三个二进制的命令，以及 Helm chart。',
        links: [
          { text: '参考', link: '../../../reference/README.md' },
        ],
      },
      {
        icon: 'i-lucide-package',
        name: 'cdi/dind/nvidia',
        role: '为 Docker-in-Docker 中的 NVIDIA GPU 生成 CDI spec。',
        kind: 'package',
        path: 'pkg/cdi/dind/nvidia',
        does: '在 Docker sidecar 中查找 NVIDIA 设备、驱动库和 HAMi vGPU 文件，并写出 CNCF CDI spec（默认 `/etc/cdi/nvidia.yaml`）。不依赖 CGo。',
        talks: '由 `gpu-cdi` Module 调用。',
        links: [
          { text: 'GPU', link: '../../deploy/features/gpu.md' },
        ],
      },
    ],
  },
]

// Diagram nodes open the same details as the cards: node id -> component title.
provideMermaidDetails({
  components: componentNodeDetails({
    groups,
    labels,
    sourceBase,
    nodes: {
      rcctl: 'rcctl',
      manager: 'rc-manager',
      gateway: 'Sandbox Gateway',
      needy: 'Actor',
      jobs: '存储归档',
      datad: '沙箱服务器 datad',
      rckube: 'Pod 监管进程 rc-kube',
      enva: '环境构建器 enva',
      docker: 'Docker（DinD）',
      block: '块文件系统 blockdev',
    },
  }),
})
</script>

# 组件

rc 由几个程序和一组库组成。本页列出每一个，说明它运行在哪里、与谁通信。要安装和配置已部署的部分，见[组件](../../../configuration/components.md)。各部分在典型流程中如何协同，见[概览](../README.md#how-the-pieces-fit)。

## 每个组件运行在哪里 {#where-each-component-runs}

```mermaid details=components
flowchart TB
  subgraph client["客户端机器"]
    rcctl["rcctl"]
    sdk["E2B / OpenSandbox SDK<br/>SSH 客户端"]
  end
  subgraph cluster["Kubernetes 集群"]
    api["kube-apiserver"]
    manager["rc-manager<br/>（控制面）"]
    gateway["Sandbox Gateway<br/>（控制面）"]
    needy["Actor<br/>needy 守护进程、runner Pod"]
    jobs["归档 Job<br/>kopia / ext4-block"]
    subgraph pod["Workspace Pod"]
      datad["datad<br/>envd、execd、SSH"]
      rckube["rc-kube<br/>监管进程、Module"]
      enva["enva<br/>环境 Activation"]
      docker["Docker（DinD）<br/>dockerd、gpu-cdi"]
      block["mount-block sidecar<br/>blockdev"]
    end
  end
  s3["S3 或 CSI 快照"]

  rcctl -- "Kubernetes API、Pod exec" --> api
  sdk -- "HTTPS / SSH" --> gateway
  manager -- "watch、写入、Pod exec" --> api
  manager --> needy
  manager --> jobs
  jobs --> s3
  gateway -- "mTLS" --> datad
  api -. "Pod exec" .-> rckube
  datad --> rckube
  rckube --> enva
  block -- "ext4 挂载" --> rckube

  class rcctl,sdk client
  class api external
  class gateway,datad gateway
  class rckube,docker workspace
  class enva env
  class block,jobs,s3 storage
```

## 所有组件 {#all-components}

点击卡片或上方图中的节点，查看组件做什么、与谁通信，以及去哪里了解更多。

<ComponentGrid :groups="groups" :labels="labels" :source-base="sourceBase" />

E2B、<TechOpenSandbox /> SDK 和 <TechSSH /> 客户端不属于 rc，它们通过 <RcSandboxGateway /> 访问 <RcWorkspace />。`pkg/` 下的其他包列在 [`AGENTS.md`](../../../../../../AGENTS.md) 中。
