<script setup>
import FileTree from '../../../.vitepress/components/developer/FileTree.vue'

const tree = [
  {
    name: 'cmd/',
    desc: '三个二进制的入口',
    open: true,
    children: [
      { name: 'rc-manager/', desc: 'Manager：注册控制器、webhook 和 Sandbox Gateway' },
      { name: 'rc-kube/', desc: 'Pod 内运行时守护进程及其子命令' },
      { name: 'rcctl/', desc: '面向用户的 CLI' },
    ],
  },
  {
    name: 'apis/',
    desc: '公开的 API 类型',
    children: [
      {
        name: 'kubernetes/',
        desc: '按 API 组划分、带 +kubebuilder marker 的 CRD 定义',
        children: [
          { name: 'configs/', desc: 'Credential、AgentCredential、RuntimeDefinition' },
          { name: 'devices/', desc: 'Device、DeviceDefinition、DeviceWarmPool' },
          { name: 'repositories/', desc: 'Repository、Worktree、RepositorySync 及各类 exec' },
          { name: 'workspaces/', desc: 'Workspace、WorkspaceEnvironment、WorkspaceWarmPool、Actor 及各类 exec' },
          { name: 'metadata/', desc: '生成的标签与注解常量' },
        ],
      },
      { name: 'metadata/', desc: '标签与注解注册表（YAML），metadatagen 的输入' },
      { name: 'proto/', desc: 'Protobuf 源文件' },
      { name: 'sdk/', desc: '生成的 Go SDK' },
      { name: 'openapi/', desc: 'OpenAPI 文档' },
    ],
  },
  {
    name: 'internal/',
    desc: '私有包，按进程分区划分',
    open: true,
    children: [
      {
        name: 'controllers/',
        desc: '按 API 组划分的调谐器，基于 reconcilex（package <obj>ctrl）',
        children: [
          { name: 'configs/', desc: 'agentcredential、credential、runtimedefinition、secretsready' },
          { name: 'devices/', desc: 'device、devicedefinition、devicewarmpool' },
          { name: 'needy/', desc: 'actor、daemon' },
          { name: 'repositories/', desc: 'repository、worktree、repositorysync、各类 exec 与共享辅助包' },
          { name: 'workspaces/', desc: 'workspace、environment、exec、warmpool' },
        ],
      },
      {
        name: 'objects/',
        desc: '按 API 组划分的领域逻辑与生命周期辅助（package <group>）',
        children: [
          { name: 'configs/', desc: '导入别名 configobj' },
          { name: 'devices/', desc: '导入别名 deviceobj' },
          { name: 'repositories/', desc: '导入别名 repoobj；volumeaccess、worktree' },
          { name: 'workspaces/', desc: '导入别名 workspaceobj；archive、needy' },
        ],
      },
      { name: 'models/', desc: '无状态的 Kubernetes 数据访问与构建器（复数包名）' },
      { name: 'managerconfig/', desc: 'Manager 配置存储、分层与按工作负载解析' },
      {
        name: 'common/',
        desc: 'rc-manager、rc-kube 与 rcctl 共享的线上契约',
        children: [
          { name: 'podlayout/', desc: '各 GOOS 下 rc-kube 的文件系统与端点布局' },
          { name: 'podmanifest/', desc: '写入 Pod 的端口、路径和子命令名' },
          { name: 'lifecycle/', desc: '生命周期动作的线上格式' },
          { name: 'process/', desc: '进程、Activation、环境与服务的线上类型' },
        ],
      },
      {
        name: 'rckube/',
        desc: 'rc-kube 在 Pod 中运行的全部内容',
        children: [
          { name: 'supervisor/', desc: '进程 Supervisor、控制 socket、历史与服务' },
          { name: 'module/', desc: 'Module 宿主、注册、探针与 claim' },
          { name: 'dockerd/', desc: 'docker Module' },
          { name: 'gpucdi/', desc: 'gpu-cdi Module' },
        ],
      },
      {
        name: 'datad/',
        desc: 'datad（沙箱数据平面）',
        children: [
          { name: 'gateway/', desc: 'Manager 侧的 Sandbox Gateway' },
          { name: 'envdserver/', desc: 'Pod 侧的 E2B envd 服务' },
          { name: 'execdserver/', desc: 'Pod 侧的 OpenSandbox execd 服务' },
          { name: 'sshserver/', desc: 'Pod 侧的 SSH 服务' },
          { name: 'sandbox/', desc: 'Pod 侧的 sandbox 服务' },
          { name: 'dataplane/', desc: 'Pod 侧各服务的组装' },
        ],
      },
      {
        name: 'k8s/',
        desc: '了解 rc 线上契约的 Kubernetes 代码',
        children: [
          { name: 'podspec/', desc: 'Pod 渲染与操作系统调度' },
          { name: 'podexec/', desc: 'rc-kube 进程桥的 Pod exec 客户端' },
        ],
      },
      { name: 'rcctl/', desc: 'rcctl 命令、CLI 共享辅助、客户端、kubeconfig、审计' },
      { name: 'metrics/', desc: '仅 Manager 使用的 OpenTelemetry 指标' },
      { name: 'version/', desc: '构建版本，通过 -ldflags -X 设置' },
      { name: 'testutil/', desc: '共享的单元测试 fixture' },
    ],
  },
  {
    name: 'pkg/',
    desc: '自包含的共享包，不导入 internal/',
    children: [
      { name: 'k8s/', desc: 'reconcilex、conditions、holdset、podspec、volumeclaim 等' },
      { name: 'cfval/', desc: '类型化配置值与 cfvalgen 生成器' },
      { name: 'metadatagen/', desc: '标签与注解注册表生成器' },
      { name: 'refdoc/', desc: '文档参考页渲染器' },
      { name: 'tlsmux/', desc: 'TLS 终止与协议复用' },
      { name: 'syncx/', desc: 'Semaphore、可安全关闭的 Queue、合并请求的 Poller' },
    ],
  },
  { name: 'enva/', desc: '独立的 Go module：检测、规划、构建并激活环境' },
  { name: 'charts/rc/', desc: 'Helm chart' },
  {
    name: 'config/',
    desc: 'Kustomize manifest',
    children: [
      { name: 'crd/bases/', desc: '生成的 CRD（不要手改）' },
      { name: 'rbac/', desc: 'role.yaml 是生成的（不要手改）' },
      { name: 'samples/', desc: '示例 CR（可以修改）' },
      { name: 'manager/', desc: 'Manager Deployment' },
    ],
  },
  {
    name: 'docs/',
    desc: '本 VitePress 站点与设计记录',
    children: [
      { name: 'content/', desc: '发布的页面，en/ 与 zh-Hans/' },
      { name: 'adr/', desc: '架构决策记录' },
      { name: 'design/', desc: '设计说明' },
      { name: 'ai/references/', desc: '进行中的规格、计划、交接与证据' },
    ],
  },
  {
    name: 'test/',
    desc: '跨包的测试套件',
    children: [
      { name: 'e2e/', desc: 'Kind e2e 套件（build tag e2e）' },
      { name: 'e2e/kwok/', desc: 'kwok e2e 套件（build tag e2e_kwok）' },
      { name: 'arch/', desc: '导入边界测试（make lint-arch）' },
      { name: 'utils/', desc: 'e2e 辅助与基准驱动' },
    ],
  },
  {
    name: 'hack/',
    desc: '构建、检查与 CI 脚本',
    children: [
      { name: 'check-test-layout.sh', desc: '测试文件命名检查（make check-test-layout）' },
      { name: 'test-runner-reaping.sh', desc: '检查 runner 镜像的 PID 1 回收' },
      { name: 'refdocs/', desc: '生成 CRD 与 Helm 参考页' },
      { name: 'ci/', desc: 'CI 用的镜像构建辅助' },
    ],
  },
  { name: 'docker/', desc: 'controller、rc-kube 与 runner 镜像的 Dockerfile' },
  { name: '.alint/', desc: 'alint 规则与 fixture' },
  { name: 'Makefile', desc: '构建、测试、lint 与部署 target' },
]
</script>

# 项目结构

rc 仓库的可交互目录地图、分层包命名规范与进程分区导入边界。点击下方目录即可展开；完整带注释清单见 [`AGENTS.md`](../../../../AGENTS.md) 中的 "Project Structure"。

<FileTree :nodes="tree" label="仓库布局" expand-label="全部展开" collapse-label="全部折叠" />

## 改动应该放在哪里？ {#where-does-my-change-go}

| 目标 | 位置 |
| --- | --- |
| 新增或修改 <KubernetesCRD /> 字段 | `apis/kubernetes/<group>/v1alpha1/*_types.go`，随后运行 `make manifests generate` |
| 调整控制器的调谐行为 | `internal/controllers/<group>/<obj>/`（从 `controller.go` 入手；见 [reconcilex](tools/reconcilex.md#add-a-controller)） |
| 编写控制器与 <Rcctl /> 共享的规划逻辑 | `internal/objects/<group>/` |
| 读取或构造 <Kubernetes /> 对象 | `internal/models/<objs>/` |
| 修改 <RcWorkspacePod /> 内运行的逻辑 | `internal/rckube/` 与 `cmd/rc-kube/` |
| 调整 Manager 渲染的 <KubernetesPod /> spec | `internal/k8s/podspec/` |
| 新增 <Rcctl /> 子命令 | `internal/rcctl/commands/<noun>/` |
| 新增标签或注解 | `apis/metadata/*.yaml`（[metadatagen](tools/metadatagen.md)） |
| 新增 Manager 配置字段 | `internal/managerconfig/types.go`（[cfval](tools/cfval.md)） |
| 编写通用辅助包 | 先检索 `pkg/`（`AGENTS.md` 列出了所有共享包） |

切勿随意移动脚手架生成的文件，Kubebuilder 依赖固定目录位置。

## 包命名 {#package-naming}

三层领域代码采用彼此区分的包命名约定，仅看导入路径即可辨别层级：

| 路径 | 包名 | 示例 |
| --- | --- | --- |
| `internal/controllers/<group>/<obj>` | `<obj>ctrl` | `workspacectrl`、`worktreectrl` |
| `internal/objects/<group>` | `<group>`，以规范别名导入 | `configobj`、`deviceobj`、`repoobj`、`workspaceobj` |
| `internal/objects/<group>/<obj>` | 单数 `<obj>` | `workspace`、`runtimedefinition` |
| `internal/models/<objs>` | 复数 `<objs>` | `homepvcs`、`runtimepods` |

配套规则：

- **API 版本止步于 `apis/`：** `internal/objects/` 不设版本子目录。
- **Model 保持无状态与叶子定位：** Model 函数接收带缓存的 `client.Client`，仅在必须绕过缓存时接收实时的 `client.Reader`，且严禁导入 `objects`、`controllers` 或同级 model。
- **禁用泛化名称：** 包名与导入别名不得取为 `runtime` 或 `pod`，应按具体建模对象命名（如 `rckube`、`workspacepod`）。
- **控制器包内布局：** 文件命名遵循[代码风格要点](contributing.md#code-style-essentials)。

## 进程分区 {#process-zones}

每个包按最长匹配路径前缀归入唯一进程分区，并受导入规则约束。分区、规则与例外均以数据形式声明在 `test/arch/boundaries_test.go` 中，`make lint` 通过 `make lint-arch`（`go test -count=1 ./test/arch`）执行校验。

```mermaid
flowchart BT
  common["common<br/>internal/common, internal/version"]
  public["public<br/>pkg, apis"]
  rckube["rckube<br/>internal/rckube"]
  datadpod["Pod 侧 datad<br/>internal/datad"]
  k8s["k8s<br/>internal/k8s"]
  gateway["Manager 侧 datad<br/>internal/datad/gateway"]
  domain["domain<br/>controllers, objects, models,<br/>managerconfig, metrics"]
  rcctl["rcctl<br/>internal/rcctl"]
  common --> public
  rckube --> common
  datadpod --> rckube
  datadpod --> common
  k8s --> common
  gateway --> common
  gateway --> k8s
  domain --> k8s
  domain --> common
  rcctl --> k8s
  rcctl -- "仅 objects" --> domain
  class common,public storage
  class rckube,datadpod workspace
  class gateway gateway
  class domain repo
  class k8s env
  class rcctl client
```

箭头表示“允许导入”；所有分区均可导入 `public`，图中省略相关连线。P1–P4、P6 与 P10 为白名单，P5、P7 与 P8 为黑名单（图中仅绘出主要边）。

| 规则 | 分区 | 约束内容 |
| --- | --- | --- |
| P1、P2 | `common` | 仅可导入 `common` 与 `public`。禁用 `os/exec`、`net`、`net/http`、`client-go`、`controller-runtime` 与 gRPC。 |
| P3 | `rckube` | 仅可导入 `common`、`rckube` 与 `public`。 |
| P4 | Pod 侧 `datad` | 仅可导入 `common`、`rckube`、Pod 侧 `datad` 与 `public`。 |
| P5 | Manager 侧 `datad` | 禁止导入 `rckube` 或 Pod 侧 `datad`。 |
| P6 | `k8s` | 仅可导入 `common`、`k8s` 与 `public`。 |
| P7 | `domain` | 禁止导入 `rckube`、`datad` 或 `rcctl`。`objects` 禁止导入控制器或 Manager 组装代码；`models` 禁止导入控制器、`objects` 或同级 model。 |
| P8 | `rcctl` | 可导入 `objects`，禁止导入控制器、`metrics`、`managerconfig`、`models` 或 Pod 侧代码。 |
| P10 | `public` | `pkg/` 与 `apis/` 禁止导入 `internal/` 下任何包。 |

二进制链接图规则：

| 规则 | 二进制 | 链接约束 |
| --- | --- | --- |
| B1 | `cmd/rc-kube` | 仅链接 `common`、`rckube`、Pod 侧 `datad` 与 `public` |
| B2 | `cmd/rc-manager` | 不含 `rckube`、Pod 侧 `datad` 与 `rcctl` |
| B3 | `cmd/rcctl` | 不含控制器、Pod 侧代码、gateway 与 AWS SDK |
| B4 | `cmd/rc-kube` | 不含 <KubernetesPod /> exec 客户端 |

检查范围：

- **跨平台与 build tag：** `lint-arch` 会在 `linux`、`darwin`、`windows` 以及 `integration`、`e2e`、`e2e_kwok`、`ownershipgc` 等 build tag 下全量检查依赖图，防止条件编译引入越界边。
- **复杂度指标：** `make arch-metrics` 在执行边界校验的同时输出依赖图统计与认知复杂度热点。

> [!IMPORTANT]
> 新增 `internal/` 顶层目录时，必须在 `test/arch/boundaries_test.go` 中为其指定分区；任何例外都须附带理由。若既有例外不再匹配实际导入，测试会直接报错，确保例外清单只减不增。

## enva module {#the-enva-module}

目录 `enva/`（<RcEnva />）是独立的 <TechGo /> module（`github.com/nekomeowww/rc/enva`），规划为后续拆分出的独立项目：

- **单向依赖：** `enva/` 严禁导入 rc 代码；根 module 通过 `go.mod` 中的 `replace` 指令及根目录 `go.work` 引用它。
- **跨 module 执行命令：** 单 module 内的 `./...` 不会跨越到另一 module。请使用 Makefile 目标（`make fmt vet test lint`），由 `GO_MODULES := . enva` 统一覆盖。
