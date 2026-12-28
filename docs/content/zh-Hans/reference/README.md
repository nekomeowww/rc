# 参考

本节以表格形式列出 rc 的 API 对象、命令行参数、Helm values 和元数据键。字段、参数和 values 页面由源码生成，因此会列出当前版本接受的全部内容。

可以用这些页面查找某个字段、条件或标签。如何使用这些对象，请从[指南](../guide/get-started/README.md)开始。集群级设置见[配置](../configuration/README.md)。

<Cards>

<Card icon="i-lucide-file-code" title="自定义资源" link="crds/README.md">

rc 的每种自定义资源类型：API 组、作用域、用途、主要 spec 字段、状态条件、示例清单以及 Go 类型文件，并为每种类型提供自动生成的字段参考页面。

</Card>

<Card icon="i-lucide-square-terminal" title="命令行" link="cli/README.md">

`rcctl`、`rc-manager` 和 `rc-kube` 的每个命令和参数，由它们的命令树生成。

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Values" link="helm-values.md">

Helm chart 的 `values.yaml` 中的每个键，以及它的类型、默认值和说明，由 `charts/rc/values.yaml` 生成。

</Card>

<Card icon="i-lucide-sliders-horizontal" title="Manager 配置" link="manager-config.md">

`rc-manager-config` 文档的每个字段，以及它的类型、默认值、对应的命令行参数或环境变量和说明。

</Card>

<Card icon="i-lucide-tags" title="标签与注解" link="labels-and-annotations.md">

rc 读取或写入的每个标签和注解，由 `apis/metadata/` 生成。

</Card>

<Card icon="i-lucide-layers" title="EnvSpec" link="envspec.md">

描述 Environment 的 EnvSpec 文件的每个字段：平台、基础镜像、系统软件包、overlay、用户空间、运行时和值。

</Card>

</Cards>

> [!NOTE]
> 所有 rc API 都是 `v1alpha1`，可能在不同版本之间发生变化。

## 另请参阅 {#see-also}

- [安全](../guide/operate/security/README.md)
- [术语与概念](../../../TERMS_AND_CONCEPTS.md)
