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
  does: '职责',
  talks: '通信对象',
  readMore: '延伸阅读',
  source: '源码',
  close: '关闭',
  open: '查看详情：',
}

const groups = [
  {
    id: 'control-plane',
    title: '控制面',
    hint: '运行在 manager 命名空间中，与 Kubernetes API server 协同工作。',
    icon: 'i-lucide-server-cog',
    items: [
      {
        icon: 'i-lucide-server-cog',
        name: 'rc-manager',
        role: '将 rc 资源调谐为 Pod、PVC、Job 与 Secret 的控制面控制器。',
        kind: 'binary',
        path: 'cmd/rc-manager',
        does: '运行 `configs`、`workspaces`、`repositories` 和 `devices` 四个 API 组的控制器。从 `rc-manager-config` ConfigMap 加载集群级默认值，启动参数优先级更高。不注册准入 webhook，校验由 CRD schema 与控制器共同完成，异常通过 status condition 报告。',
        talks: 'Kubernetes API server；经由 Pod exec 与 `rc-kube` 进程桥访问 Workspace Pod；使用管理员 token 调用 needy 守护进程；启用存储归档时访问 S3 与 STS。',
        links: [
          { text: '组件：rc-manager', link: '../../../configuration/components.md#rc-manager' },
          { text: 'Manager 配置', link: '../../../configuration/manager-config.md' },
          { text: 'rc-manager 参考', link: '../../../reference/cli/rc-manager.md' },
        ],
      },
      {
        icon: 'i-lucide-shield-check',
        name: 'Sandbox Gateway',
        role: '面向 E2B、OpenSandbox 与 SSH 客户端的统一入口（可选组件）。',
        kind: 'package',
        path: 'internal/datad/gateway',
        does: '校验 Workspace 访问令牌（或签名 `/files` URL），定位目标 Workspace Pod，并通过 mTLS 转发请求。作为独立 Deployment（`<release>-data-plane-gateway`）部署，使用 manager 镜像以 `/manager data-plane-gateway` 启动。',
        talks: '通过 HTTP、SSH 或单复用 TLS 端口接入的外部客户端；只读访问 Kubernetes API server；以及 Workspace Pod 内的 `datad` 服务（仅信任网关的 SPIFFE ID）。',
        links: [
          { text: 'datad', link: '../../connect/data-plane.md' },
          { text: 'Sandbox Gateway 与 mTLS', link: '../../operate/security/sandbox-gateway.md' },
          { text: '组件：Sandbox Gateway', link: '../../../configuration/components.md#data-plane-gateway' },
        ],
      },
      {
        icon: 'i-lucide-bot',
        name: 'Actor',
        role: '在 Kubernetes 上编排 needy：每命名空间一个守护进程，每 Actor 一个 runner Pod。',
        kind: 'package',
        path: 'internal/objects/workspaces/needy',
        does: 'needy 在无网络接口的 Firecracker VM 内运行驱动程序（如编码 Agent）。rc 负责构建守护进程、bridge 与 runner Pod，控制器位于 `internal/controllers/needy`，守护进程客户端位于 `pkg/needy`。`needy.image` 为空时关闭。',
        talks: 'runner Pod 连接守护进程，manager 调用守护进程 API，Actor 下发的命令路由至执行器 Workspace。',
        links: [
          { text: '组件：needy Actor', link: '../../../configuration/components.md#needy-actors' },
          { text: 'Actor 参考', link: '../../../reference/crds/workspaces/actor.md' },
        ],
      },
      {
        icon: 'i-lucide-archive',
        name: '存储归档',
        role: '归档已停止 Workspace 的主目录卷，并在重启时恢复。',
        kind: 'package',
        path: 'internal/objects/workspaces/archive',
        does: '支持三种归档格式：`kopia`（S3 文件级快照）、`ext4-block`（压缩后的已分配 ext4 数据块，存入 S3）与 `volume-snapshot`（CSI VolumeSnapshot）。`s3archive` 是仓库中唯一链接 AWS SDK 的包。',
        talks: '由 manager 创建归档与恢复 Job。S3 Job 使用按前缀限定的 STS 凭据读写对象存储；`volume-snapshot` 调用集群的 CSI 驱动。',
        links: [
          { text: '存储归档', link: '../../operate/storage-archive.md' },
        ],
      },
      {
        icon: 'i-lucide-microchip',
        name: '资源与 GPU',
        role: '将 Workspace 的 GPU 请求映射为具体的 Pod 资源或 DRA 配置。',
        kind: 'package',
        path: 'internal/objects/workspaces/gpu.go',
        does: '当 `gpu.mode: Extended` 时，向 Pod 注入 `nvidia.com/gpu` 等扩展资源请求，配合 NVIDIA device plugin 或 HAMi 使用；当选择 `DRA` 时，通过 `pkg/k8s/resourceclaim` 为 Workspace 创建归属的 ResourceClaimTemplate。',
        talks: '集群的 GPU device plugin 或 DRA 驱动；在 Docker sidecar 分配到 GPU 时，与 `gpu-cdi` Module 协同工作。',
        links: [
          { text: 'GPU', link: '../../deploy/features/gpu.md' },
        ],
      },
    ],
  },
  {
    id: 'in-the-pod',
    title: 'Pod 内',
    hint: '运行在用户命名空间的每个 Workspace 或 Device Pod 内部。',
    icon: 'i-lucide-box',
    items: [
      {
        icon: 'i-lucide-gauge',
        name: 'Pod 监管进程',
        code: 'rc-kube',
        role: 'Pod 内运行时守护进程，负责进程托管、Module、健康检查与生命周期。',
        kind: 'binary',
        path: 'cmd/rc-kube',
        does: '所有 Linux Workspace Pod 与 Device Pod 的入口进程。读取 Pod Manifest 并运行所在容器的 Module，包括进程监管、生命周期钩子、shell 激活、编辑会话与健康检查监听。在 Docker sidecar 中负责运行 `docker` 与 `gpu-cdi` Module。执行 `rc-kube modules --probe` 可探测 Pod 实际就绪的能力。',
        talks: '监听本地控制 socket，manager 与 `rcctl` 通过 Pod exec（`rc-kube process ...`）与其交互。通过 ImageVolume 从 `runtime.rcKubeImage` 只读挂载，无需改动 runner 镜像。',
        links: [
          { text: '组件：rc-kube', link: '../../../configuration/components.md#rc-kube' },
          { text: 'rc-kube 参考', link: '../../../reference/cli/rc-kube.md' },
        ],
      },
      {
        icon: 'i-lucide-layers',
        name: '环境构建器',
        code: 'enva',
        role: '负责 EnvSpec 的检测、规划、构建与激活。',
        kind: 'module',
        path: 'enva',
        does: '独立 Go 模块，不依赖 rc 仓库内的任何代码。负责检测仓库工具链、规划安装项、执行构建步骤、将文件差异打包为 OCI 层，以及在 shell 中激活环境。在 `rc-kube` 内通过 `rc-kube env build`（在构建 Pod 中分 prepare、run、publish 三阶段执行）、`rc-kube env propose` 与 `enva` 子命令（`enva shell`、`enva run`）运行。',
        talks: '由 `rcctl env build`、`edit` 与 `commit` 经 manager 触发，向 OCI registry 推送镜像层，并写出供控制器读取的 BuildResult。',
        links: [
          { text: '环境', link: '../../environments/README.md' },
        ],
      },
      {
        icon: 'i-lucide-radio-tower',
        name: '沙箱服务器',
        code: 'datad',
        role: 'datad 的 Pod 侧服务：提供 E2B envd、OpenSandbox execd、SSH 与设备接口。',
        kind: 'package',
        path: 'internal/datad',
        does: '作为 `rc-kube` Module 运行的 Pod 侧服务端，包含 `envdserver`（E2B `envd`）、`execdserver`（OpenSandbox `execd`）、`sshserver`（shell、exec、PTY、SFTP 与端口转发）及 `deviceserver`（Device 生命周期与硬件）。`dataplane` 负责装配 SPIFFE 工作负载身份与监听端口，manager 侧对应组件为 Sandbox Gateway。',
        talks: '通过 mTLS 接收来自 Sandbox Gateway 的流量，监听 `49983`（envd）、`44772`（execd）与 `2222`（SSH）端口，命令经由 `rc-kube` 监管进程执行。仅在 Workspace 启用 `spec.dataPlane.enabled` 时运行。',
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
        role: '在原始 Block PVC 上执行 ext4 格式化、挂载与在线扩容。',
        kind: 'package',
        path: 'pkg/blockdev',
        does: '针对原始 Block 设备（如 Kata 微虚拟机内的 `virtio-blk` 磁盘）提供 ext4 格式化、挂载、扩容与卸载能力。`rc-kube mount-block`（`internal/rckube/blockmount`）以原生 sidecar 运行，负责初始化空白卷、扩展文件系统并在 Pod 终止前维持挂载。',
        talks: '挂载 kubelet 附加的原始块设备，通过挂载传播将文件系统暴露给同 Pod 其他容器。该 sidecar 需以特权模式运行。',
        links: [
          { text: 'Block 卷如何挂载', link: '../../operate/storage-volumes.md#how-a-block-volume-is-mounted' },
        ],
      },
      {
        icon: 'i-lucide-container',
        name: 'Docker（DinD）',
        role: '在 sidecar 中托管 dockerd，支持懒启动模式下按首次连接拉起。',
        kind: 'package',
        path: 'internal/rckube/dockerd',
        does: 'Docker sidecar 内的 `docker` Module。校验 Pod 实际提供的 Docker 模式、拉起 `dockerd` 并在异常退出时自动重启。懒启动模式下会立即绑定 Docker socket，在首个客户端连接到达时再启动 `dockerd`。',
        talks: '通过 Docker socket 服务 Workspace 进程；当 sidecar 分配到 GPU 时，与 `gpu-cdi` Module 配合工作。',
        links: [
          { text: 'Docker', link: '../../deploy/features/docker.md' },
        ],
      },
      {
        icon: 'i-lucide-cpu',
        name: '带 GPU 的 Docker',
        role: '通过 CDI 将 Pod 的 GPU 透传给嵌套 Docker 容器。',
        kind: 'package',
        path: 'internal/rckube/gpucdi',
        does: 'Docker sidecar 内的 `gpu-cdi` Module。检查 NVIDIA 设备节点，并调用 `pkg/cdi/dind/nvidia` 生成 CNCF CDI 规范文件。仅在 Pod Manifest 为 sidecar 分配了 GPU 时运行。',
        talks: '生成供 `dockerd` 读取的 CDI 规范。',
        links: [
          { text: 'GPU', link: '../../deploy/features/gpu.md' },
        ],
      },
      {
        icon: 'i-lucide-memory-stick',
        name: 'LXCFS',
        role: '让 runc Workspace 看到容器隔离后的内存、CPU、运行时间与负载视图。',
        kind: 'integration',
        path: 'internal/k8s/podspec/volumes_lxcfs.go',
        does: 'rc 本身不负责安装 LXCFS。配置 `runtime.lxcfsDir` 后，manager 通过 `hostPath` 卷将 LXCFS 虚拟化的 `/proc` 与 `/sys` 文件挂载到 Linux `runc` Workspace Pod 中。',
        talks: '对接你在各 `runc` 节点上维护的 LXCFS 守护进程。',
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
        does: '为 `x86sim` CLI 提供类型化命令构建器、状态与缓存工具以及进程边界客户端。`device` Module（`internal/datad/deviceserver`）基于它启动 guest 并提供生命周期与硬件服务。',
        talks: '调用 Device Pod 内的 `x86sim` 二进制文件；manager 访问其生命周期服务。',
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
    hint: '运行在开发机或 CI 环境中，无需部署到集群。',
    icon: 'i-lucide-laptop',
    items: [
      {
        icon: 'i-lucide-terminal',
        name: 'rcctl',
        role: '面向开发者、编码 Agent 与集群运维人员的命令行工具。',
        kind: 'binary',
        path: 'cmd/rcctl',
        does: '创建并管理 Workspace、Environment、Repository、Worktree、Credential、Device 与执行记录，内置 `rcctl doctor` 用于只读巡检集群状态。',
        talks: '使用本地 kubeconfig 连接 Kubernetes API server，经由 Pod exec 与 `rc-kube` 进程桥访问 Workspace Pod，不依赖 Sandbox Gateway。',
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
    hint: '位于 `pkg/` 下的核心共享包，贡献者经常会接触到。',
    icon: 'i-lucide-library',
    items: [
      {
        icon: 'i-lucide-workflow',
        name: 'reconcilex',
        role: '以阶段表模型驱动所有 rc 控制器的调谐框架。',
        kind: 'package',
        path: 'pkg/k8s/reconcilex',
        does: '控制器声明一组 condition 与一张阶段表。每轮调谐从缓存读取状态，依次执行各阶段的 Observe，仅在依赖健康时执行 Act，自动推导 Ready 并在末尾统一写回一次 status。',
        talks: '基于 `controller-runtime` 构建，`internal/controllers` 下的全部控制器均使用它。',
        links: [
          { text: 'reconcilex README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/k8s/reconcilex/README.md' },
          { text: 'reconcilex', link: '../../../developer/tools/reconcilex.md' },
        ],
      },
      {
        icon: 'i-lucide-sliders-horizontal',
        name: 'cfval',
        role: '可追踪值来源的类型化配置原语。',
        kind: 'package',
        path: 'pkg/cfval',
        does: '在多层配置（默认值、显式配置、观测值）中按优先级解析取值并保留来源信息，配合 `cfvalgen` 代码生成器生成字段样板代码。',
        talks: '用于 Manager 配置（`internal/managerconfig`）及命令行参数解析。',
        links: [
          { text: 'cfval README', link: 'https://github.com/nekomeowww/rc/blob/main/pkg/cfval/README.md' },
          { text: 'Manager 配置', link: '../../../configuration/manager-config.md' },
        ],
      },
      {
        icon: 'i-lucide-tags',
        name: 'metadatagen',
        role: '基于单一注册表生成 label 与 annotation 的代码和文档。',
        kind: 'package',
        path: 'pkg/metadatagen',
        does: '加载 `apis/metadata` 中的 YAML 注册表，在 `make generate` 阶段自动生成 Go 常量、元数据目录及 Markdown 参考页。',
        talks: '生成 `apis/kubernetes/metadata` 供 rc 其余模块引用。',
        links: [
          { text: 'Label 与 annotation', link: '../../../reference/labels-and-annotations.md' },
        ],
      },
      {
        icon: 'i-lucide-book-text',
        name: 'refdoc',
        role: '生成本站参考文档页面的渲染工具包。',
        kind: 'package',
        path: 'pkg/refdoc',
        does: '提供 VitePress 安全的 Markdown 辅助函数，以及 `crddoc`（CRD schema）、`clidoc`（cobra 命令树）与 `helmdoc`（`values.yaml` 注释）渲染器，由 `make docs-reference` 调用。',
        talks: '读取 CRD 定义、三个二进制的命令树以及 Helm chart。',
        links: [
          { text: '参考', link: '../../../reference/README.md' },
        ],
      },
      {
        icon: 'i-lucide-package',
        name: 'cdi/dind/nvidia',
        role: '无 CGo 依赖的 DinD NVIDIA GPU CDI 规范生成器。',
        kind: 'package',
        path: 'pkg/cdi/dind/nvidia',
        does: '在 Docker sidecar 中扫描 NVIDIA 设备节点、驱动库及 HAMi vGPU 文件，生成 CNCF CDI 规范（默认输出到 `/etc/cdi/nvidia.yaml`），不依赖 CGo。',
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

`rc` 由三个核心二进制（`rc-manager`、`rc-kube` 与 `rcctl`）以及一组职责清晰的 Go 包构成，分布在控制面、用户 Pod 与客户端三个层级。若需了解已部署组件的安装与参数配置，请参阅[组件](../../../configuration/components.md)；各资源在典型工作流中的协作方式见[概览](../README.md#how-the-pieces-fit)。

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
      enva["enva<br/>环境激活"]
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

点击下方卡片或架构图中的任意节点，可展开查看该组件的职责、通信路径与相关文档。

<ComponentGrid :groups="groups" :labels="labels" :source-base="sourceBase" />

外部客户端（如 <TechE2B />、<TechOpenSandbox /> SDK 与 <TechSSH /> 工具）不属于 `rc`，它们通过 <RcSandboxGateway /> 访问 <RcWorkspace />。`pkg/` 目录下的其余共享包索引见 [`AGENTS.md`](../../../../../../AGENTS.md)。
