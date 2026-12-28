<script setup>
import DevLoop from '../../../.vitepress/components/developer/DevLoop.vue'

const loop = [
  { icon: 'i-lucide-git-fork', title: '克隆并构建', command: 'make build', desc: '在 bin/ 下构建 manager、rcctl 与 rc-kube。' },
  { icon: 'i-lucide-container', title: '在 Kind 上运行', command: 'make setup-kind', desc: '创建支持 CSI 卷克隆的本地 Kind 集群。' },
  { icon: 'i-lucide-flask-conical', title: '测试', command: 'make test', desc: '运行单元测试，再以 make test-integration 运行 envtest。' },
  { icon: 'i-lucide-scan-search', title: 'Lint', command: 'make lint', desc: '运行 golangci-lint、测试布局与导入边界检查。' },
  { icon: 'i-lucide-wand-sparkles', title: '生成代码', command: 'make manifests generate', desc: '重新生成 CRD、RBAC、元数据、cfval 与参考文档。' },
  { icon: 'i-lucide-git-pull-request', title: '提交 PR', command: 'make test-e2e', desc: '改动控制器、RBAC 或部署清单时必须运行。' },
]
</script>

# 开发者指南

面向 rc 贡献者的开发参考，涵盖 <RcManager />、<RcKube />、<Rcctl />、<KubernetesCRD>CRD</KubernetesCRD>、<TechHelm /> Chart 及文档站点。如需部署和使用 rc，请参阅[指南](../guide/get-started/README.md)。

仓库规范以 [`CONTRIBUTING.md`](../../../../CONTRIBUTING.md) 和 [`AGENTS.md`](../../../../AGENTS.md) 为准；若此处说明与两者存在出入，以这两个文件为准。

## 开发循环 {#the-development-loop}

<DevLoop :steps="loop" label="开发循环" />

- **完整流程：** [贡献指南](contributing.md)逐一说明从克隆仓库到提交 Pull Request 的各步骤。
- **Makefile 目标：** 运行 `make help` 查看全部 target 及用途。
- **工具链版本：** 各 target 首次运行时会自动将项目固定版本的 Kustomize、`controller-gen`、`setup-envtest` 和 `golangci-lint` 下载至 `bin/`。

## 准备工作 {#what-you-need}

- **<TechGo />：** 1.26 或更高版本（与 `go.mod` 一致）
- **<TechDocker />：** 启用 BuildKit 的容器引擎
- **<KubernetesKubectl />**
- **[Kind](https://kind.sigs.k8s.io/)**

## 本标签页的内容 {#pages-in-this-tab}

<Cards min="15rem">

<Card icon="i-lucide-hand-heart" title="贡献指南" link="contributing.md">

从分支到 Pull Request 的开发流程、代码风格、范围纪律与禁止手改的生成文件。

</Card>

<Card icon="i-lucide-folder-tree" title="项目结构" link="project-structure.md">

可展开的仓库目录地图、分层包命名规范与进程分区导入边界。

</Card>

<Card icon="i-lucide-flask-conical" title="单元与集成测试" link="testing/README.md">

`make test`、`make test-integration`（envtest）、测试文件配对规则与回归测试规范。

</Card>

<Card icon="i-lucide-container" title="端到端测试" link="testing/e2e.md">

运行时与 kwok 两套 Kind 测试套件、Make target、环境变量及 CI 任务。

</Card>

<Card icon="i-lucide-gauge" title="基准测试" link="testing/benchmarks.md">

Go 微基准、Workspace 生命周期基准与性能结论汇报规则。

</Card>

<Card icon="i-lucide-sparkles" title="alint" link="tools/alint.md">

覆盖设计、安全、控制器、测试与文档的模型驱动 lint 规则。

</Card>

<Card icon="i-lucide-layers" title="cfval" link="tools/cfval.md">

带字段来源追踪、零运行时反射的类型化配置分层方案。

</Card>

<Card icon="i-lucide-tags" title="metadatagen" link="tools/metadatagen.md">

统一管理所有 rc 标签与注解的 YAML 注册表，自动生成 Go 常量与参考文档。

</Card>

<Card icon="i-lucide-table-properties" title="reconcilex" link="tools/reconcilex.md">

驱动所有 rc 控制器的阶段表调谐框架。

</Card>

</Cards>
