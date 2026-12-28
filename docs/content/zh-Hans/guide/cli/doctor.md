# `rcctl doctor` {#rcctl-doctor}

`rcctl doctor` 只读审计存储、运行时故障、引用、删除阻塞项和 <RcRuntimeDefinition />（并列、冲突、叠加）。在升级之前，或者 <RcWorkspace /> 迟迟不就绪时运行它（[参考](../../reference/cli/rcctl.md#rcctl-doctor)）：

```sh
rcctl -n development doctor
rcctl doctor -A -o wide
```

## 下一步 {#next-steps}

- [`rcctl doctor` 参考](../../reference/cli/rcctl.md#rcctl-doctor)：所有子命令和参数。
- [Doctor](../operate/doctor.md)：每项检查报告什么，以及如何修复。
