# 手动填充 Prefix 环境 {#fill-a-prefix-environment-by-hand}

## 前提条件 {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="一个待填充的 Prefix 环境" command="kubectl -n <namespace> get workspaceenvironments">

`Scope` 列为 `Prefix`。用 `rcctl env create NAME --scope Prefix` 创建，见[创建与构建环境](../../environments/build.md#create-an-environment)。

</Prerequisite>
<Prerequisite title="你有权编辑环境" command="kubectl -n <namespace> auth can-i patch workspaceenvironments.workspaces.rc.ayaka.io">

命令输出 `yes`。最后一步会修改 `spec.pathPrepend`。

</Prerequisite>
</Prerequisites>

## 步骤 {#steps}

你也可以自己把文件安装到 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>中。再创建一个 Prefix 环境，例如 `node-manual`，打开 `rcctl env edit node-manual`，然后安装到 `$RC_ENV_PREFIX`：

```sh
curl -fsSL https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-x64.tar.xz | tar -xJ -C "$RC_ENV_PREFIX" --strip-components=1
```

没有清单文件声明这些文件，所以 `rcctl env commit node-manual` 会把它们列为仅存在于快照中。<RcWorkspace /> 从 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）的卷中获得它们，但它们不会为 <RcActivation>Activation</RcActivation>（激活）添加任何内容。请自己添加它们的目录：

```sh
kubectl -n development patch workspaceenvironment node-manual --type merge \
  -p '{"spec":{"pathPrepend":["/opt/rc/envs/node-manual/bin"]}}'
```

这会生成一个卷相同、Activation 更新的新 Revision。写入 `$RC_ENV_PREFIX` 的清单文件，例如 `.prototools` 或 pixi 项目，则会被声明为 overlay（参见[Commit 如何提议 EnvSpec](../capture.md#how-a-commit-proposes-an-envspec)）。

## 下一步 {#next-steps}

- [示例](README.md)：其他示例。
- [把环境挂接到 Workspace](../use.md#attach-environments-to-a-workspace)：Workspace 如何使用环境。
- [EnvSpec 参考](../../../reference/envspec.md)：文件的每个字段。
