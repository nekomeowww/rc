# `rcctl env` {#rcctl-env}

WorkspaceEnvironment 是一个可复用、带版本的工具卷，供 <RcWorkspace /> 挂载（[参考](../../reference/cli/rcctl.md#rcctl-env)）：

```sh
rcctl -n development env create prepared \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

rcctl -n development env edit prepared     # 针对 Draft 打开交互式 shell
rcctl -n development env commit prepared   # 审阅改动并把 Draft 提升为当前版本
```

`env build` 根据 <RcEnvSpec /> 文件构建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>。`env get`、`env show` 和 `env logs` 显示它的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）、EnvSpec 和最近一次 Build（构建）。

## 下一步 {#next-steps}

- [`rcctl env` 参考](../../reference/cli/rcctl.md#rcctl-env)：所有子命令和参数。
- [Workspace 环境](../environments/README.md)：完整流程。
- [`rcctl workspace`](workspace.md)：用 `--env` 挂接<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>。
