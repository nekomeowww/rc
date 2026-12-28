# 创建与构建环境

用 `rcctl env create` 创建<RcWorkspaceEnvironment>环境</RcWorkspaceEnvironment>，再用 `rcctl env build` 从 <RcEnvSpec /> 文件填充它。本页还说明 Build（构建）的行为，以及如何保留系统软件包。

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
<Prerequisite title="能克隆卷的 StorageClass" command="kubectl get storageclass">

它必须由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供。用 `--storage-class` 指定，或把它设为默认。Kind 的 `standard` 类不能克隆卷。见[StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="你有权创建环境" command="kubectl -n <namespace> auth can-i create workspaceenvironments.workspaces.rc.ayaka.io">

命令输出 `yes`。

</Prerequisite>
<Prerequisite title="Build Pod 能访问软件包来源">

Build 会在集群内下载 EnvSpec 中列出的内容，例如 conda-forge 软件包或工具发行版。

</Prerequisite>
</Prerequisites>

## 创建环境 {#create-an-environment}

`rcctl env create` 创建一个环境，其 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）1 为空白。没有 <RcEnvSpec /> 时，用 `rcctl env edit` 或 `rcctl env build` 填充它。

```sh
# A Home environment
rcctl -n development env create dev \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# A Prefix environment
rcctl -n development env create py --scope Prefix
```

`env create` 会为能推断的选项提供默认值：

| 标志 | 默认值 | 含义 |
| --- | --- | --- |
| `--scope` | `Home` | `Home` 或 `Prefix`。<RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>把写入保存在 `/opt/rc/envs/NAME` 下。 |
| `--image` | 控制器针对该环境 OS 的 <RcRunnerImage>runner 镜像</RcRunnerImage> | 编辑器 <KubernetesPod /> 和 Build Pod 的 runner 镜像，新 <RcWorkspace /> 会复制它 |
| `--storage-class` | 集群的默认 <KubernetesStorageClass />（当它由 <KubernetesCSI>CSI 驱动</KubernetesCSI>提供时） | 必须能克隆卷。没有可用的默认值时，命令会失败，并列出由 CSI 驱动提供的 StorageClass。 |
| `--size` | `20Gi` | 环境卷的大小 |
| `--os` | `linux` | `linux`、`windows` 或 `darwin` |
| `--volume-mode` | 集群策略 | `Filesystem` 或 `Block` |
| `--editor-idle-timeout` | `10m` | 编辑器 Pod 空闲超过该时间后挂起。设为 0 则禁用。 |
| `--path-prepend` | 无 | <RcActivation>Activation</RcActivation>（激活）时放在 `PATH` 前面的目录。可重复。 |
| `--shell-hook NAME=FILE` | 无 | 从 `FILE` 读取、在激活时 source 的 shell 脚本。可重复。 |

`--path-prepend` 和 `--shell-hook` 会添加到每个新 Revision（修订版本）的 Activation 中：

```sh
rcctl -n development env create py --scope Prefix \
  --path-prepend /opt/rc/envs/py/bin \
  --shell-hook greet=./greet.sh
```

你也可以从清单创建环境，例如通过 GitOps：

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

目标：一个包含 <TechPython /> 3.12、NumPy 和 pandas、任何 <RcWorkspace /> 都能使用的环境，由一个可以保存在 <TechGit /> 中的文件定义。

这个环境使用 pixi overlay。overlay 安装在 `/opt/rc/envs` 下，所以这个环境必须是 <RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>。<RcHomeEnvironment>Home 环境</RcHomeEnvironment>会以原因 `OverlaysNeedPrefix` 拒绝 overlay（参见 [overlays](../../reference/envspec.md#overlays)）。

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

   这个文件没有 `pixi.lock`，所以每次 Build（构建）都会解析出最新的匹配版本。若要每次 Build 得到相同的版本，请在本地运行 `pixi lock`，并把锁文件作为 `pixi.lock` 加入 `files`。之后 Build 会以 `--locked` 安装。

3. 构建并等待：

   ```sh
   rcctl -n development env build py --file py.envspec.yaml --wait
   ```

   `env build` 把文件存入 <KubernetesConfigMap /> `py-envspec`，让 `spec.envSpec` 指向它，并在每个步骤完成时打印出来，最后输出类似 `Built revision 2 of py` 的一行。使用 `--wait` 时，Build 失败则命令失败。Build 会把 overlay 安装到 `/opt/rc/envs/py/python`，并记录其 <RcActivation>Activation</RcActivation>（激活）：pixi 环境的 `bin` 目录加入 `PATH`，以及 `CONDA_PREFIX` 等变量。

4. 在 Workspace 中把它用作默认环境：

   ```sh
   rcctl -n development workspace create ds \
     --env py --default-env py \
     --image ghcr.io/nekomeowww/rc/runner:<version> \
     --storage-class csi-hostpath-sc

   rcctl -n development exec ds -- python -c 'import sys, numpy, pandas; print(sys.version)'
   ```

### Build 的行为 {#how-builds-behave}

- **Ready 会等待首次 Build（构建）。** 一旦设置了 `spec.envSpec`，环境在首次 Build 成功之前都不是 `Ready`。由 EnvSpec 定义的环境在 Build 运行期间显示 `Ready` `False`、原因 `AwaitingBuild`，或者显示 Build 失败的原因，这样就不会有 <RcWorkspace /> 误用空白 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）。
- **只构建新内容。** 当前 Revision 已有的 EnvSpec 不会再次构建。要修改环境，请编辑 `py.envspec.yaml` 并再次运行 `env build`。
- **重新构建失败时保留上一个正常的 Revision。** 如果重新构建失败，之前的 Revision 仍是当前版本，环境保持 `Ready`，新 Workspace 继续获得它。只有 `Built` 条件会报告失败。已有的 Workspace（例如 `ds`）停留在它们固定的 Revision 上。
- **重试。** Build 失败后，用同一个文件再次运行 `env build` 会重新构建，`rcctl env build py --retry` 则无需文件即可重新构建。看起来是暂时性的失败，例如下载中断、连接被重置或名称无法解析，会自动重试，最多三次尝试，间隔先是 30 秒，然后是 2 分钟。`Built` 条件会说明何时重试。
- **日志。** Build <KubernetesPod /> 会保留到下一次 Build。读取它的日志，或跟踪正在运行的 Build：

  ```sh
  rcctl -n development env logs py
  rcctl -n development env logs py --follow
  ```

- **空白存储。** Build 会重放到空白存储中，所以只存在于已提交 <RcEnvironmentDraft>Draft</RcEnvironmentDraft>（草稿）中的文件不会被带过来。`Built` 条件会说明这一点。

你也可以手动制作同样的环境。在 `rcctl env edit py` 中，用你自己安装的 pixi 在 `$RC_ENV_PREFIX` 中运行 `pixi init` 和 `pixi add python=3.12 numpy pandas`。Commit（提交）时会根据你生成的 `pixi.toml` 和 `pixi.lock` 声明一个 pixi overlay。

## 添加系统软件包 {#add-system-packages}

安装到根文件系统的软件包，例如通过 `sudo apt-get install -y jq` 安装的，不会被跟踪，所以 <RcEnvironmentCommit>Commit</RcEnvironmentCommit>（提交）不会提议它们。卷也不包含根文件系统。要在 <TechLinux /> 上的 <RcHomeEnvironment>Home 环境</RcHomeEnvironment>中保留系统软件包：

1. 在环境上设置 `spec.distribution.image`，让 rc 能把系统部分捕获到镜像中（参见[将系统修改捕获到镜像](../../reference/envspec.md#capture-system-changes-into-an-image)）。
2. 用 `rcctl env commit --edit`，或在你要构建的 <RcEnvSpec /> 文件中，把软件包加入 `system.packages`：

   ```yaml
   system:
       packageManager: apt
       packages:
           - jq
   ```

之后，EnvSpec 修改了系统的 Commit 或 Build 会先把系统部分捕获到镜像中，新 <RcEnvironmentRevision>Revision</RcEnvironmentRevision>（修订版本）会记录该镜像。

> [!IMPORTANT]
> 没有 `spec.distribution.image` 时，审阅会给出警告，环境的 `SystemChangesNeedImage` 条件为 `True`，Linux <RcWorkspace /> 会以原因 `SystemReplayUnavailable` 拒绝该 Revision。<RcPrefixEnvironment>Prefix 环境</RcPrefixEnvironment>从不应用 `system` 部分。

## 下一步 {#next-steps}

- [交互式配置](capture.md)：手动制作 Revision，而不是从文件构建。
- [把环境挂接到 Workspace](use.md#attach-environments-to-a-workspace)：使用这个环境。
- [示例](examples/README.md)：可以直接参考的完整 EnvSpec。
- [EnvSpec 参考](../../reference/envspec.md)：文件的每个字段。
- [`rcctl env build`](../../reference/cli/rcctl.md#rcctl-env-build) 和 [`rcctl env create`](../../reference/cli/rcctl.md#rcctl-env-create)：所有参数。
