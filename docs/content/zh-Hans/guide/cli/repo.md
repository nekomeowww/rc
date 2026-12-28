# `rcctl repo` {#mirror-and-sync-a-repository}

Repository 是 <TechGit /> 远程仓库在 <KubernetesPVC /> 上的镜像。克隆一个，列出它，并在其中运行命令（[参考](../../reference/cli/rcctl.md#rcctl-repo)）：

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc

rcctl -n development repo list
rcctl -n development repo exec rc -- git status --short
```

`repo clone` 还接受 `--ref`（要跟踪的完整 <RcGitRef /> 或提交）、`--size`（默认 `20Gi`）、`--with-submodules`、`--recursive-submodules` 和 `--continue-on-submodule-failure`。

在基于最新的上游提交创建 <RcWorktree /> 之前，先同步镜像：

```sh
rcctl -n development repo sync rc
```

同步会做这些事：

- 使用 <RcRepository /> 的<RcCredential>凭据</RcCredential>和子模块策略，删除父目录中未跟踪的文件，并输出解析出的提交。
- 已有的 Worktree 保留它们的提交和本地修改。
- 默认情况下，子模块更新失败会让同步失败。要让父目录保持就绪，并在 `SubmodulesReady` 条件上报告失败的路径，请设置 `spec.submodules.failurePolicy: Continue`，或在克隆时传入 `--continue-on-submodule-failure`。
- 完成的 <RcRepositorySync /> 请求默认 3 天后过期（`spec.ttlSecondsAfterFinished`）。传入 `--wait=false` 可立即返回。
- 同步会等待父目录的其他写入者、待完成的克隆和直接挂载的 Repository。见 [Repository 同步](../../../../design/repository-sync.md)。

## 下一步 {#next-steps}

- [`rcctl repo` 参考](../../reference/cli/rcctl.md#rcctl-repo)：所有子命令和参数。
- [`rcctl worktree`](worktree.md)：从镜像检出一个分支。
- [`rcctl credentials`](credentials.md)：私有仓库的<RcCredential>凭据</RcCredential>。
