# 创建与构建环境

把 <RcEnvSpec /> 放进 <TechGit /> 之后，只需两步就能把它变成团队共享的 <RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>：先用 `rcctl env create` 创建资源，再用 `rcctl env build` 构建出可直接克隆的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>。

下面以一套共享的 <TechPython /> 数据科学工具链为例，带你走完创建、构建、重试与日志排查流程，并说明在系统层安装软件包时如何通过镜像捕获保留变更。

## 前提条件 {#prerequisites}

<Prerequisites check="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io
rcctl -n <namespace> env list
kubectl get storageclass
kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">
<Prerequisite title="rc 已安装" command="kubectl get crd workspaceenvironments.workspaces.rc.ayaka.io">

Environment <KubernetesCRD /> 随 rc 一起安装。见[安装](../deploy/installation.md)。

</Prerequisite>
<Prerequisite title="rcctl 能访问命名空间" command="rcctl -n <namespace> env list">

已安装 `rcctl`，且 kubeconfig 指向该集群。见[命令行界面](../cli/README.md#install)。

</Prerequisite>
<Prerequisite title="支持卷克隆的 StorageClass" command="kubectl get storageclass">

必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或设为默认 StorageClass。Kind 的 `standard` 类不支持卷克隆。见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="你有权创建环境" command="kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">

命令输出 `yes`。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

Build 会在集群内下载 EnvSpec 中列出的内容，例如 conda-forge 软件包或工具发行版。

</Prerequisite>
</Prerequisites>

## 创建环境 {#create-an-environment}

`rcctl env create` 会初始化一个环境并生成空白的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 1，之后你可以用 `rcctl env build` 声明式构建，或用 `rcctl env edit` 交互式填充：

```sh
# A Home environment
rcctl -n development env create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# A Prefix environment
rcctl -n development env create py --scope Prefix
```

未指定的选项会使用以下默认值：

| 标志 | 默认值 | 含义 |
| --- | --- | --- |
| `--scope` | `Home` | `Home` 或 `Prefix`。使用 <RcPrefixEnvironment /> 时，写入内容保存在 `/opt/rc/envs/NAME` 下。 |
| `--image` | 控制器针对该环境 OS 的 <RcRunnerImage>runner 镜像</RcRunnerImage> | 编辑器 <KubernetesPod /> 和 Build Pod 的 runner 镜像，新 <RcWorkspace /> 会复制它 |
| `--storage-class` | 集群的默认 <KubernetesStorageClass />（当它由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供时） | 必须支持卷克隆。没有可用的默认值时，命令会失败并列出由 CSI 驱动提供的 StorageClass。 |
| `--size` | `20Gi` | 环境卷的大小 |
| `--os` | `linux` | `linux`、`windows` 或 `darwin` |
| `--volume-mode` | 集群策略 | `Filesystem` 或 `Block` |
| `--editor-idle-timeout` | `10m` | 编辑器 Pod 空闲超过该时间后挂起。设为 0 则禁用。 |
| `--path-prepend` | 无 | <RcActivation /> 时放到 `PATH` 前面的目录。可重复。 |
| `--shell-hook NAME=FILE` | 无 | 从 `FILE` 读取、在激活时 source 的 shell 脚本。可重复。 |

传入 `--path-prepend` 和 `--shell-hook` 可以为后续每个新 Revision 追加额外的 Activation 配置：

```sh
rcctl -n development env create py --scope Prefix \
  --path-prepend /opt/rc/envs/py/bin \
  --shell-hook greet=./greet.sh
```

在 GitOps 工作流中，也可以直接通过 YAML 清单创建：

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: WorkspaceEnvironment
metadata:
  name: py
  namespace: development
spec:
  scope: Prefix
  image: ghcr.io/nekomeowww/rc/runner:<version>
  storage:
    storageClassName: csi-hostpath-sc
    size: 10Gi
```

## 从 EnvSpec 构建环境 {#build-an-environment-from-an-envspec}

假设你想给团队准备一套共享的 <TechPython /> 3.12 工具链（带 NumPy 和 pandas），放进 <TechGit /> 维护，供任意 <RcWorkspace /> 按需挂载。因为 overlay 安装在 `/opt/rc/envs` 下，这里需要创建 <RcPrefixEnvironment />（<RcHomeEnvironment /> 会以 `OverlaysNeedPrefix` 拒绝 overlay，参见 [overlays](../../reference/envspec.md#overlays)）。

1. 创建 Prefix 环境：

   ```sh
   rcctl -n development env create py --scope Prefix \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc \
     --size 10Gi
   ```

2. 编写 <RcEnvSpec />：

   ```yaml
   # py.envspec.yaml
   schemaVersion: envspec/v1
   platform:
     arch: amd64
   base:
     image: ghcr.io/nekomeowww/rc/runner:<version>
   overlays:
     - name: python
       kind: pixi
       files:
         pixi.toml: |
           [workspace]
           name = "py"
           channels = ["conda-forge"]
           platforms = ["linux-64", "linux-aarch64"]

           [dependencies]
           python = "3.12.*"
           numpy = "*"
           pandas = "*"
   ```

   这份文件未包含 `pixi.lock`，因此每次 Build 都会解析最新的匹配版本。如需每次构建得到完全一致的版本，先在本地执行 `pixi lock`，把生成的锁文件作为 `pixi.lock` 放进 `files`，Build 便会自动以 `--locked` 安装。

3. 触发 Build 并等待完成：

   ```sh
   rcctl -n development env build py --file py.envspec.yaml --wait
   ```

   - `env build` 会把文件写入 <KubernetesConfigMap /> `py-envspec`，令 `spec.envSpec` 指向它，并实时输出各步骤进度，最后打印类似 `Built revision 2 of py`（带上 `--wait` 时，Build 失败会让命令返回非零退出码）。
   - Build 会把 overlay 安装到 `/opt/rc/envs/py/python`，并在 <RcActivation /> 中自动记录 pixi 环境的 `bin` 目录和 `CONDA_PREFIX` 等变量。

4. 在 Workspace 中将其设为默认环境并验证：

   ```sh
   rcctl -n development workspace create ds \
     --env py --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec ds -- python -c 'import sys, numpy, pandas; print(sys.version)'
   ```

### Build 的行为 {#how-builds-behave}

- **`Ready` 会等待首次 Build 完成。** 一旦设置了 `spec.envSpec`，环境在首次 Build 成功前都保持 `Ready: False`（运行中为 `AwaitingBuild`，失败时显示失败原因），避免 <RcWorkspace /> 误克隆空白 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>。
- **只构建变更过的 EnvSpec。** 若提交的 EnvSpec 与当前 Revision 一致，不会重复构建；修改 `py.envspec.yaml` 后再次运行 `env build` 才会触发新构建。
- **重建失败保留上一个可用 Revision。** 后续 Build 失败时，旧 Revision 继续生效，环境保持 `Ready: True`，新 Workspace 仍可正常创建，仅 `Built` 条件会上报错误；`ds` 等已有 Workspace 也继续留在各自固定的 Revision 上。
- **自动重试与手动重试。** 下载中断、连接重置、DNS 解析异常等暂时性故障会自动重试，最多三次，间隔先 30 秒再 2 分钟（可在 `Built` 条件中查看下次重试时间）。你也可以用同一份文件重新运行 `env build`，或直接执行 `rcctl env build py --retry` 手动重试。
- **日志保留至下一次 Build。** 可随时查看或实时跟踪 Build <KubernetesPod /> 的输出：

  ```sh
  rcctl -n development env logs py
  rcctl -n development env logs py --follow
  ```

- **每次 Build 都从空白存储开始。** 仅存在于此前已提交 <RcEnvironmentDraft>Draft</RcEnvironmentDraft> 中的零散文件不会被带入（`Built` 条件也会提示这一点）。

你也可以通过交互方式搭出同样的 pixi 环境：运行 `rcctl env edit py`，用你安装的 pixi 在 `$RC_ENV_PREFIX` 下执行 `pixi init` 和 `pixi add python=3.12 numpy pandas`，Commit 时会自动根据 `pixi.toml` 和 `pixi.lock` 声明对应的 pixi overlay。

## 添加系统软件包 {#add-system-packages}

通过 `sudo apt-get install -y jq` 等方式装进根文件系统的软件包既不会被交互式 Commit 追踪，也不会保存在 home 卷中。要在 <TechLinux /> 的 <RcHomeEnvironment /> 里保留系统软件包：

1. 在环境上配置 `spec.distribution.image`，为 `rc` 指定用于捕获系统变更的目标镜像（参见[将系统修改捕获到镜像](../../reference/envspec.md#capture-system-changes-into-an-image)）。
2. 在 <RcEnvSpec /> 文件中，或通过 `rcctl env commit --edit` 将软件包加入 `system.packages`：

   ```yaml
   system:
       packageManager: apt
       packages:
           - jq
   ```

当 <RcEnvironmentCommit>Commit</RcEnvironmentCommit> 或 <RcEnvironmentBuild>Build</RcEnvironmentBuild> 修改了 `system` 区块时，`rc` 会先把系统变更捕获为新镜像，再将该镜像记录到新的 <RcEnvironmentRevision>Revision</RcEnvironmentRevision> 上。

> [!IMPORTANT]
> 若未配置 `spec.distribution.image`，审阅时会发出警告，环境的 `SystemChangesNeedImage` 条件变为 `True`，Linux <RcWorkspace /> 也会以 `SystemReplayUnavailable` 拒绝使用该 Revision。另外，Prefix 环境从不应用 `system` 区块。

## 下一步 {#next-steps}

- [交互式配置](capture.md)：手动制作 Revision，而不是从文件构建。
- [把环境挂接到 Workspace](use.md#attach-environments-to-a-workspace)：使用这个环境。
- [示例](examples/README.md)：可以直接参考的完整 EnvSpec。
- [EnvSpec 参考](../../reference/envspec.md)：文件的每个字段。
- [`rcctl env build`](../../reference/cli/rcctl.md#rcctl-env-build) 和 [`rcctl env create`](../../reference/cli/rcctl.md#rcctl-env-create)：所有参数。
