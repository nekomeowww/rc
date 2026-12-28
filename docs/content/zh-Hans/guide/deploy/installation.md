# 安装

本页帮助你在 <Kubernetes /> 集群上安装 `rc`，并确认它能正常工作。

首次部署 `rc` 时使用本页。它介绍 <TechHelm>Helm chart</TechHelm>（推荐）、Kustomize 清单、冒烟测试、`rcctl` CLI、Agent Skills、本地 Kind 集群、开发构建以及卸载。如果想先选择运行时、存储、<TechS3 /> 归档、<RcSandboxGateway /> 或<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>，请阅读[部署指南](README.md)。

## 前提条件 {#prerequisites}

安装之前，在本机运行下面这些只读检查。

<Prerequisites check="kubectl version
kubectl get nodes -o wide
kubectl get storageclass
helm version
kubectl auth can-i create customresourcedefinitions">
<Prerequisite title="Kubernetes 1.35 或更高版本" command="kubectl version">

服务端版本必须满足[支持矩阵](support-matrix.md#kubernetes-and-cluster-requirements)。<TechLinux /> <KubernetesNode>节点</KubernetesNode>必须支持 `ImageVolume`，因为 `rc` 以<KubernetesImageVolume>镜像卷</KubernetesImageVolume>的形式把 `rc-kube`、`tini` 和 `env-tools` 挂载进 <KubernetesPod />。没有回退方案。

</Prerequisite>
<Prerequisite title="每个 Linux 节点使用 containerd 2.1 或更高版本，或支持 ImageVolume 的 CRI-O" command="kubectl get nodes -o wide">

查看 `CONTAINER-RUNTIME` 列。

</Prerequisite>
<Prerequisite title="一个 Immediate 绑定并支持 PVC 克隆的 CSI StorageClass" command="kubectl get storageclass">

`VOLUMEBINDINGMODE` 必须是 `Immediate`。这里看不到是否支持克隆，请查阅 <KubernetesCSI>CSI 驱动</KubernetesCSI>的文档。见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="本机上的 kubectl 和 Helm" command="kubectl version --client
helm version">

只有 <TechHelm /> 安装需要 Helm。

</Prerequisite>
<Prerequisite title="安装 CRD 和集群 RBAC 的权限" command="kubectl auth can-i create customresourcedefinitions">

集群管理员会得到 `yes`。

</Prerequisite>
</Prerequisites>

> [!WARNING]
> 设置了 `volumeBindingMode: WaitForFirstConsumer` 的 `StorageClass` 无法使用。<RcWorkspace /> 创建会失败，报告 `StorageReady=False`，原因为 `WaitForFirstConsumerUnsupported`。Kind 默认的 `standard`（`local-path`）类使用 `WaitForFirstConsumer`，也不支持 <KubernetesPVC /> 克隆。本地测试请参考[使用 Kind 在本地试用](#try-locally-with-kind)。

在 Linux 上，`rc` 可以把 <RcWorktree /> 挂到正在运行的 Workspace 上，而无需重启 Pod（Worktree 热挂载）。它通过一个特权挂载辅助程序和 `hostPath` 绑定挂载实现。

## 使用 Helm 安装 {#install-with-helm}

推荐使用 `charts/rc` <TechHelm /> chart 安装。它会安装 `rc` 的 <KubernetesCRD />、RBAC、`rc-controller-manager` <KubernetesDeployment />、`rc-manager-config` <KubernetesConfigMap />，以及可选的 <RcSandboxGateway /> 和社区子 chart。[Helm Chart](../../configuration/helm.md) 说明了每个部分和配置值。

### 1. 选择 values 文件 {#_1-choose-a-values-file}

编写自己的 values 文件（见[部署指南](README.md)），或者从 `charts/rc/examples/` 中的某个 [Helm 预设](README.md#start-from-a-helm-preset)开始。

### 2. 安装或升级 release {#_2-install-or-upgrade-the-release}

chart 发布在 `oci://ghcr.io/nekomeowww/rc/charts/rc`：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
```

要使用本地检出中的预设，用 `-f` 传入：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
```

> [!NOTE]
> 发布的 OCI chart 已包含可选子 chart。如果从本地 <TechGit /> 检出安装并启用了子 chart，请先运行 `make sync-helm-deps`（`helm dependency build charts/rc`）和 `make sync-helm-crds`。

等待控制器 Deployment 就绪：

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 3. 决定由谁管理 CRD {#_3-decide-who-manages-the-crds}

默认情况下，chart 会安装并升级 CRD，`helm uninstall` 会保留它们（[CRD 生命周期](../../configuration/helm.md#crd-lifecycle)）。标准的 Helm 安装请保留默认值。如果使用 GitOps 或 `kubectl` 管理 CRD，请设置 `--set crds.enabled=false`，并在安装或升级控制器之前用服务端应用（server-side apply）应用 CRD：

```sh
kubectl apply --server-side -f config/crd/bases/
```

详情见 [Helm CRD 生命周期](../operate/registries-and-upgrades.md#helm-crd-lifecycle)。

## 使用 Kustomize 安装 {#install-with-kustomize}

如果不使用 <TechHelm />，请走这条路径。

<details>
<summary>安装发布清单或 Kustomize overlay</summary>

### 发布清单（`install.yaml`） {#release-manifest-install-yaml}

每个版本都会发布一个 `install.yaml`，其中包含 <KubernetesCRD />、RBAC 和控制器：

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

要固定某个版本，把 `latest/download` 替换为 `download/v<version>`。

### Kustomize overlay 与 `rc-manager-config` {#kustomize-overlay-and-rc-manager-config}

在 `rc-system` 中应用 `config/default` 和一个 `rc-manager-config` <KubernetesConfigMap />。[`config/manager/manager_config.example.yaml`](../../../../../config/manager/manager_config.example.yaml) 是 `config.rc.ayaka.io/v1alpha1` schema 的完整示例：

```sh
kubectl apply --server-side -k config/default
kubectl apply -f config/manager/manager_config.example.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!IMPORTANT]
> Kustomize 的 <KubernetesDeployment /> 传入了 `--runner-image` 等管理器参数，它们优先于 ConfigMap。要在 `rc-manager-config` 中管理某项设置，请删除对应的参数。见[以哪个值为准](../../configuration/manager-config.md#which-value-wins)。

</details>

## 验证安装 {#verify-the-install}

创建一个冒烟测试用的 <RcWorkspace />，在其中运行 `rc-kube`，然后删除它。把 `<version>` 替换为控制器的版本（本地快速测试可以用 `latest`）。如果 values 中设置了 `defaults.workspace.storage`，可以省略 `--storage-class`。

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

rcctl -n development workspace create smoke \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# rc-kube comes from the ImageVolume at /opt/rc/bin
rcctl -n development exec smoke -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

rcctl -n development workspace delete smoke
```

如果 Workspace 迟迟没有就绪，运行 `rcctl -n development doctor`。见 [Doctor](../operate/doctor.md)。

## 已发布的容器镜像 {#published-container-images}

每个稳定版本都会在 `ghcr.io/nekomeowww/rc/` 下发布镜像。标签有 `<version>`（例如 `0.64.0`）、`<major>.<minor>` 和 `latest`。生产环境请固定一个 `<version>`，让控制器镜像和 runner 镜像一起升级。`latest` 始终指向最新版本。

<details>
<summary><code>ghcr.io/nekomeowww/rc/</code> 下的所有镜像</summary>

| 镜像 | 平台 | 用途 |
| --- | --- | --- |
| `controller` | `linux/amd64`, `linux/arm64` | 控制器管理器和 `data-plane-gateway` 二进制文件 |
| `rc-kube` | `linux/amd64`, `linux/arm64` | <TechLinux /> 进程监管程序和 `tini`，通过 `ImageVolume` 挂载 |
| `env-tools` | `linux/amd64`, `linux/arm64` | 只读构建工具（`pixi`、`proto`、`mise`、CA 证书包），通过 `ImageVolume` 挂载到 `/opt/rc/env-tools` |
| `block-archive` | `linux/amd64`, `linux/arm64` | 用于裸 `Block` <KubernetesPVC /> 的 `partclone.ext4` 和 `zstd` 归档工具（`ext4-block` 格式） |
| `runner` | `linux/amd64`, `linux/arm64` | 默认的 Linux <RcWorkspace /> runner |
| `runner-wayland` | `linux/amd64` | 无头 Wayland GUI 和 Computer Use runner |
| `device-x86sim` | `linux/amd64` | 用于 <RcDevice /> <KubernetesPod /> 的无 root `x86sim` Apple 模拟器运行时 |
| `runner-windows` | `windows/amd64` | 实验性的 <TechWindows /> Workspace runner（通过 `spec.image` 或 `runtime.windowsRunnerImage` 设置） |

各版本还会发布 CLI 镜像：适用于 Linux `amd64` 和 `arm64` 的 `openai-codex-cli`、`claude-code` 和 `agy`，以及适用于 Windows `amd64` 的 `openai-codex-cli-windows`。每个镜像都有 `rc-<rc-version>`、`<tool-version>-rc.<rc-version>` 和 `latest` 标签。

</details>

如果集群通过私有镜像仓库或离线镜像拉取镜像，见[把镜像同步到私有镜像仓库](../operate/registries-and-upgrades.md#mirror-images-to-a-private-registry)。

## 安装 `rcctl` {#install-rcctl}

`rcctl` 是 `rc` 的命令行客户端。按[命令行界面](../cli/README.md#install)中的说明，用 Homebrew、已签名的发布压缩包或 `go install` 安装它，并使用与集群所运行版本一致的 `rcctl`。

## 安装 Agent Skills {#install-agent-skills}

`rc` 通过 [Skills CLI](https://www.skills.sh/docs) 为编码 Agent 提供 skill。CLI 会询问你要安装哪些 skill：

```sh
pnpm dlx skills add nekomeowww/rc
```

或者使用 `npx`：

```sh
npx skills add nekomeowww/rc
```

账号映射、私有端点和凭据缓存应保存在访问设备上，不要放进共享的 skill。见[本地访问与迁移](../../../../../skills/use-rc/references/local-access.md)。

## 使用 Kind 在本地试用 {#try-locally-with-kind}

用这种方式在 <TechMacOS /> 或 <TechLinux /> 上获得一个用完即弃的本地集群。你需要 <TechDocker /> 和 [Kind](https://kind.sigs.k8s.io/)。

<details>
<summary>创建带有 <code>csi-driver-host-path</code> 的 Kind 集群</summary>

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` 会安装固定版本的 SIG Storage `csi-driver-host-path` 驱动，并创建 `csi-hostpath-sc` <KubernetesStorageClass />。

> [!WARNING]
> 卷存放在 Kind <KubernetesNode>节点</KubernetesNode>内部。克隆是完整的文件复制。如果重建集群或驱动 <KubernetesPod />，所有数据都会丢失。不要把需要保留的数据放在这套环境中。

然后按[使用 Helm 安装](#install-with-helm)中的说明，使用 `charts/rc/examples/values-kind.yaml` 安装。

</details>

## 部署开发构建 {#deploy-a-development-build}

用这种方式运行你从本地检出构建的镜像。

<details>
<summary>构建镜像并部署到 Kind</summary>

`make docker-build` 构建三个镜像：控制器、控制器注入的 `rc-kube` 镜像，以及构建时挂载的 `env-tools` 镜像。请一起部署相互匹配的版本。

```sh
make docker-build IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev
make docker-build-runner RUNNER_IMG=rc-runner:dev
kind load docker-image rc-controller:dev rc-kube:dev rc-env-tools:dev rc-runner:dev --name rc-dev
make deploy IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
```

把镜像推送到集群能访问的镜像仓库：

```sh
make docker-build docker-push \
  IMG=registry.example.com/rc/controller:TAG \
  RC_KUBE_IMG=registry.example.com/rc/rc-kube:TAG \
  ENV_TOOLS_IMG=registry.example.com/rc/env-tools:TAG
make docker-build-runner docker-push-runner RUNNER_IMG=registry.example.com/rc/runner:TAG
```

在 `dist/install.yaml` 生成单个清单：

```sh
make build-installer IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
kubectl apply --server-side -f dist/install.yaml
```

</details>

## 卸载 {#uninstall}

> [!WARNING]
> 删除 <KubernetesCRD /> 会删除集群中所有 `rc` 自定义资源。卸载生产部署之前，请检查 <KubernetesStorageClass /> 的回收策略和 <TechS3 /> 归档的保留策略。

<details>
<summary>删除控制器和 CRD</summary>

如果不再需要这些持久卷，请先删除 `rc` 自定义资源，然后删除控制器和 CRD。

如果使用 <TechHelm /> 安装（`crds.keep: true` 时 `helm uninstall` 会保留 CRD）：

```sh
helm uninstall rc -n rc-system
kubectl delete -f config/crd/bases/
```

如果使用 Kustomize 或发布清单安装：

```sh
kubectl delete -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
```

</details>

## 后续步骤 {#next-steps}

- [快速开始](../get-started/quick-start.md)：创建你的第一个 <RcWorkspace />。
- [支持矩阵](support-matrix.md)：检查操作系统、运行时和存储的组合。
- [运维](../operate/README.md)：升级、渐进式发布、指标和诊断。
