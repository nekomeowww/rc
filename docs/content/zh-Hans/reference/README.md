# 参考

当前 rc 版本的 API schema、命令行参数、Helm values 与元数据规范。字段、CLI、Helm values 与元数据表格均直接由源码生成。

操作流程见[指南](../guide/get-started/README.md)，集群级配置见[配置](../configuration/README.md)。

<Cards>

<Card icon="i-lucide-file-code" title="自定义资源" link="crds/README.md">

全部 16 种 rc 自定义资源：API 组、作用域、spec/status 字段、状态条件、示例清单与 Go 类型。

</Card>

<Card icon="i-lucide-square-terminal" title="命令行" link="cli/README.md">

从命令树生成的 `rcctl`、`rc-manager` 与 `rc-kube` 完整子命令及参数。

</Card>

<Card icon="i-lucide-ship-wheel" title="Helm Values" link="helm-values.md">

由 `charts/rc/values.yaml` 生成的全部配置键、类型、默认值与说明。

</Card>

<Card icon="i-lucide-sliders-horizontal" title="Manager 配置" link="manager-config.md">

`rc-manager-config` 全部字段的类型、默认值、对应 CLI 参数或环境变量与行为。

</Card>

<Card icon="i-lucide-tags" title="标签与注解" link="labels-and-annotations.md">

由 `apis/metadata/` 生成的 rc 读写标签与注解清单。

</Card>

<Card icon="i-lucide-layers" title="EnvSpec" link="envspec.md">

完整的 `envspec/v1` schema：platform、base、system、overlays、userSpace、runtime 与值定义。

</Card>

</Cards>

> [!NOTE]
> 所有 rc API 均为 `v1alpha1`，版本迭代间可能存在变更。

## 另请参阅 {#see-also}

- [安全](../guide/operate/security/README.md)
- [术语与概念](../../../TERMS_AND_CONCEPTS.md)
