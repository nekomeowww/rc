# `rcctl worktree` {#create-and-use-a-worktree}

Worktree 是从 <RcRepository /> 的 <KubernetesPVC /> 克隆出的独立检出（[参考](../../reference/cli/rcctl.md#rcctl-worktree)）：

```sh
rcctl -n development worktree add --repo rc --name rc-docs --branch docs/readme
rcctl -n development worktree list
rcctl -n development worktree exec rc-docs -- git status --short
```

- `worktree add` 还支持 `--ref`、`--detach`、`--orphan`、`--no-checkout`、`--lock` 和 `--reason`。
- `repo clone`、`worktree add`、`env create` 和 `workspace create` 接受 `--label key=value`（或 `-l`，可重复）为创建的对象打标签。`rc.ayaka.io` 下的键是保留的。
- `worktree exec` 在一个独立的 <KubernetesJob /> 中用基础 <RcRunnerImage>runner 镜像</RcRunnerImage>运行短命令，不使用 <RcWorkspace /> 的 home PVC。需要环境状态、缓存、凭据、持久化或交互式终端时，请改用 `rcctl run --rm --worktree <name> -- <cmd>`。
- 新的 <RcWorktree /> 继承源 PVC 的 <KubernetesStorageClass /> 和访问模式。它的大小默认同时覆盖源 PVC 请求的容量和报告的容量。见 [Worktree 存储规划](../../../../design/worktree-storage.md)。
- `worktree adopt` 和 `worktree detach` 把 Worktree 的所有权转给某个 Workspace 或从中收回，从而决定它随该 Workspace 一起删除还是在之后保留。
- 要删除一个未挂载的 Worktree 及其 PVC，运行 `rcctl -n development worktree rm rc-docs`。

## 下一步 {#next-steps}

- [`rcctl worktree` 参考](../../reference/cli/rcctl.md#rcctl-worktree)：所有子命令和参数。
- [挂载 Worktree](workspace.md#mount-worktrees)：在 <RcWorkspace /> 中使用 <RcWorktree />。
