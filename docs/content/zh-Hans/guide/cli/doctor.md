# `rcctl doctor` {#rcctl-doctor}

在升级 `rc` 之前，或遇到 <RcWorkspace /> 迟迟无法就绪时，用 `rcctl doctor` 对单个<KubernetesNamespace>命名空间</KubernetesNamespace>或整个集群执行只读健康审计。

检查覆盖存储状态、运行时故障、异常引用、删除阻塞项，以及 <RcRuntimeDefinition /> 的优先级并列、冲突与叠加问题：

```sh
rcctl -n development doctor
rcctl doctor -A -o wide
```

## 下一步 {#next-steps}

- [`rcctl doctor` 参考](../../reference/cli/rcctl.md#rcctl-doctor)：所有子命令和参数。
- [Doctor](../operate/doctor.md)：查看各项检查的报告含义与修复方法。
