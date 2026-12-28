<script setup>
import DevLoop from '../../../.vitepress/components/developer/DevLoop.vue'

const loop = [
  { icon: 'i-lucide-git-fork', title: '克隆并构建', command: 'make build', desc: '把 manager、rcctl 和 rc-kube 构建到 bin/。' },
  { icon: 'i-lucide-container', title: '在 Kind 上运行', command: 'make setup-kind', desc: '一个支持 CSI 卷克隆的本地集群。' },
  { icon: 'i-lucide-flask-conical', title: '测试', command: 'make test', desc: '再用 make test-integration 跑 envtest。' },
  { icon: 'i-lucide-scan-search', title: 'Lint', command: 'make lint', desc: 'golangci-lint、测试布局和导入边界。' },
  { icon: 'i-lucide-wand-sparkles', title: '生成代码', command: 'make manifests generate', desc: 'API 类型、marker、标签或配置字段变化之后。' },
  { icon: 'i-lucide-git-pull-request', title: '提交 PR', command: 'make test-e2e', desc: '改动控制器、RBAC 或部署时运行 E2E。' },
]
</script>

# 开发者指南

这个标签页面向修改 rc 本身的人：manager、`rc-kube`、`rcctl`、CRD、Helm chart 以及这些文档。如果你只想运行 rc，请从[指南](../guide/get-started/README.md)开始。

这里的页面总结了 [`CONTRIBUTING.md`](../../../../CONTRIBUTING.md) 和 [`AGENTS.md`](../../../../AGENTS.md) 中的规则。这两个文件才是事实来源。本页与它们不一致时，以这两个文件为准。

## 开发循环 {#the-development-loop}

<DevLoop :steps="loop" label="开发循环" />

每一步的详细说明见[贡献指南](contributing.md)。

运行 `make help` 可以列出所有 target 及其说明。某个 target 需要时，Makefile 会把项目固定版本的 Kustomize、controller-gen、setup-envtest 和 golangci-lint 下载到 `bin/`。

## 准备工作 {#what-you-need}

- Go 1.26 或更高版本，与 `go.mod` 一致
- 支持 BuildKit 的 Docker
- `kubectl`
- [Kind](https://kind.sigs.k8s.io/)

## 本标签页的内容 {#pages-in-this-tab}

<Cards min="15rem">

<Card icon="i-lucide-hand-heart" title="贡献指南" link="contributing.md">

从分支到 Pull Request 的流程、代码风格、范围规则，以及不能手改的文件。

</Card>

<Card icon="i-lucide-folder-tree" title="项目结构" link="project-structure.md">

可展开的仓库地图、包命名规则，以及限制导入的进程分区。

</Card>

<Card icon="i-lucide-flask-conical" title="单元与集成测试" link="testing/README.md">

`make test`、用 `make test-integration` 运行 envtest、测试文件布局与回归测试。

</Card>

<Card icon="i-lucide-container" title="端到端测试" link="testing/e2e.md">

两套 Kind 测试套件、它们的 make target 和变量，以及运行它们的 CI 工作流。

</Card>

<Card icon="i-lucide-gauge" title="基准测试" link="testing/benchmarks.md">

Go 微基准、Workspace 生命周期基准，以及性能结论的规则。

</Card>

<Card icon="i-lucide-sparkles" title="alint" link="tools/alint.md">

基于模型的 lint 规则，覆盖设计、安全、控制器、测试和文档。

</Card>

<Card icon="i-lucide-layers" title="cfval" link="tools/cfval.md">

记得每个值来自哪一层的类型化配置分层。

</Card>

<Card icon="i-lucide-tags" title="metadatagen" link="tools/metadatagen.md">

所有标签和注解的唯一 YAML 注册表，生成 Go 代码和文档。

</Card>

<Card icon="i-lucide-table-properties" title="reconcilex" link="tools/reconcilex.md">

所有 rc 控制器都基于的阶段表调谐器。

</Card>

</Cards>
