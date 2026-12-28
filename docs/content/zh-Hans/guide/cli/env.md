# `rcctl env` {#rcctl-env}

创建、交互编辑并版本化可复用的工具卷（<RcWorkspaceEnvironment />），让多个 <RcWorkspace /> 开箱即用地挂载同一套工具链。

```sh
rcctl -n development env create prepared \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development env edit prepared     # 针对 Draft 打开交互式 shell
rcctl -n development env commit prepared   # 审阅改动并把 Draft 提升为当前版本
```

- 使用 `env build` 根据 <RcEnvSpec /> 文件声明式构建环境。
- 使用 `env get`、`env show` 和 `env logs` 查看 <RcEnvironmentRevision />、当前 EnvSpec 以及最近一次 <RcEnvironmentBuild /> 的构建日志。

## 下一步 {#next-steps}

- [`rcctl env` 参考](../../reference/cli/rcctl.md#rcctl-env)：所有子命令和参数。
- [Workspace 环境](../environments/README.md)：构建与激活环境的完整流程。
- [`rcctl workspace`](workspace.md)：通过 `--env` 为 Workspace 挂载环境。
