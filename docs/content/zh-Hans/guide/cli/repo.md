# `rcctl repo` {#mirror-and-sync-a-repository}

将 <TechGit /> 远程仓库镜像到集群的 <KubernetesPVC /> 上（即 <RcRepository />），并在分出 <RcWorktree /> 之前随时查看或同步最新代码。

```sh
rcctl -n development repo clone https://github.com/nekomeowww/rc.git \
  --name rc \
  --storage-class csi-hostpath-sc

rcctl -n development repo list
rcctl -n development repo exec rc -- git status --short
```

- 使用 `--ref` 指定要跟踪的完整 <RcGitRef /> 或提交哈希，使用 `--size` 调整卷容量（默认 `20Gi`）。
- 需要拉取子模块时，可配合 `--with-submodules`、`--recursive-submodules` 和 `--continue-on-submodule-failure`。

## 同步镜像 {#sync-the-mirror}

在基于最新上游提交创建 <RcWorktree /> 之前，先刷新镜像：

```sh
rcctl -n development repo sync rc
```

- **镜像更新**：沿用 Repository 配置的<RcCredential>凭据</RcCredential>与子模块策略，清理父卷中未跟踪的文件，并输出解析后的提交哈希。
- **Worktree 隔离**：已有的 Worktree 保持独立，原有提交和本地改动不受影响。
- **子模块失败策略**：子模块更新失败默认会导致同步失败。若希望父卷保持就绪并在 `SubmodulesReady` 条件中报告失败路径，可设置 `spec.submodules.failurePolicy: Continue`，或在克隆时加上 `--continue-on-submodule-failure`。
- **同步保留与异步返回**：已完成的 <RcRepositorySync /> 默认保留 3 天后过期（`spec.ttlSecondsAfterFinished`）；传入 `--wait=false` 可立即返回而不等待完成。
- **并发协调**：同步会自动等待父卷上的其他写入操作、进行中的克隆以及直接挂载该 Repository 的任务（见[Repository 同步](../../../../design/repository-sync.md)）。

## 下一步 {#next-steps}

- [`rcctl repo` 参考](../../reference/cli/rcctl.md#rcctl-repo)：所有子命令和参数。
- [`rcctl worktree`](worktree.md)：从镜像检出独立分支。
- [`rcctl credentials`](credentials.md)：导入私有仓库所需的<RcCredential>凭据</RcCredential>。
