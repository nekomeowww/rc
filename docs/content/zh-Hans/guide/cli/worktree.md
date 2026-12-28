# `rcctl worktree` {#create-and-use-a-worktree}

基于 <RcRepository /> 镜像的 <KubernetesPVC />，通过 <KubernetesCSIVolumeClone /> 秒级分出一份独立的 <TechGit /> 工作副本（<RcWorktree />）。

```sh
rcctl -n development worktree add --repo rc --name rc-docs --branch docs/readme
rcctl -n development worktree list
rcctl -n development worktree exec rc-docs -- git status --short
```

- **检出选项**：`worktree add` 还支持 `--ref`、`--detach`、`--orphan`、`--no-checkout`、`--lock` 和 `--reason`。
- **自定义标签**：`repo clone`、`worktree add`、`env create` 和 `workspace create` 均支持重复传入 `--label key=value`（或 `-l`）；`rc.ayaka.io` 前缀下的键由系统保留。
- **一次性命令**：`worktree exec` 在独立的 <KubernetesJob /> 中使用基础 <RcRunnerImage>runner 镜像</RcRunnerImage>运行短命令，不挂载 <RcWorkspace /> 的 home PVC。如需环境状态、缓存、凭据、持久化或交互式终端，请改用 `rcctl run --rm --worktree <name> -- <cmd>`。
- **存储继承**：新建 Worktree 会继承源 PVC 的 <KubernetesStorageClass /> 与访问模式，默认容量同时覆盖源卷的请求容量与实际报告容量（见[Worktree 存储规划](../../../../design/worktree-storage.md)）。
- **所有权与清理**：用 `worktree adopt` 和 `worktree detach` 将 Worktree 的生命周期绑定到某个 Workspace 或解除绑定；删除未挂载的 Worktree 及其 PVC 可执行 `rcctl -n development worktree rm rc-docs`。

## 下一步 {#next-steps}

- [`rcctl worktree` 参考](../../reference/cli/rcctl.md#rcctl-worktree)：所有子命令和参数。
- [挂载 Worktree](workspace.md#mount-worktrees)：把 <RcWorktree /> 挂载到 <RcWorkspace /> 中使用。
