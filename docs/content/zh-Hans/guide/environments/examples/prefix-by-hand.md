# 手动填充 Prefix 环境 {#fill-a-prefix-environment-by-hand}

当所需工具只提供预编译压缩包、无法通过 `proto`、`mise` 或 `pixi` 安装时，可以在交互式编辑会话中直接将其解压到 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>，再手动注册 `PATH`。

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

确认已安装 <Rcctl />，且 kubeconfig 指向目标集群（安装见[命令行界面](../../cli/README.md#install)）。

</Prerequisite>
<Prerequisite title="待填充的 Prefix 环境" command="kubectl -n <namespace> get workspaceenvironments">

确认 `Scope` 列为 `Prefix`；尚未创建可用 `rcctl env create NAME --scope Prefix`（见[创建与构建环境](../../environments/build.md#create-an-environment)）。

</Prerequisite>
<Prerequisite title="具备编辑环境的权限" command="kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">

正常应输出 `yes`，最后一步需要 patch `spec.pathPrepend`。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

1. 创建 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>（如 `node-manual`），用 `rcctl env edit node-manual` 打开 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>，并将压缩包解压到 `$RC_ENV_PREFIX`：

   ```sh
   curl -fsSL https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-x64.tar.xz | tar -xJ -C "$RC_ENV_PREFIX" --strip-components=1
   ```

2. 运行 `rcctl env commit node-manual` 提交变更，再通过 `spec.pathPrepend` 手动注册 `bin` 目录：

   ```sh
   kubectl -n development patch workspaceenvironment node-manual --type merge \
     -p '{"spec":{"pathPrepend":["/opt/rc/envs/node-manual/bin"]}}'
   ```

   - 由于没有任何清单文件声明这些解压出来的文件，`rcctl env commit` 会将它们标记为仅存于快照：<RcWorkspace /> 能从 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 卷中读到文件，但 <RcActivation>Activation</RcActivation> 不会自动将其加入 `PATH`。
   - patch `spec.pathPrepend` 会生成一个复用同一卷、但更新了 Activation 的新 Revision。
   - 若写入 `$RC_ENV_PREFIX` 的是清单文件（例如 `.prototools` 或 pixi 项目），提交时则会被自动识别并提议为 overlay（详见[Commit 如何提议 EnvSpec](../capture.md#how-a-commit-proposes-an-envspec)）。

## 下一步 {#next-steps}

- [示例](README.md)：浏览其他环境示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：了解 Workspace 挂载与激活环境的机制。
- [EnvSpec 参考](../../../reference/envspec.md)：查看完整字段说明。
