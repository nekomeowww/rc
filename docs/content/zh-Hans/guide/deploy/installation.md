# 安装

使用 <TechHelm>Helm chart</TechHelm>（推荐）或 Kustomize 在 <Kubernetes /> 集群上安装 `rc`，通过冒烟 <RcWorkspace /> 验证部署，并安装 <Rcctl /> 与 Agent Skills。若需先规划运行时、存储模式、<TechS3 /> 归档、<RcSandboxGateway /> 或<RcWorkspaceWarmPool>预热池</RcWorkspaceWarmPool>，见[部署指南](README.md)。

## 前提条件 {#prerequisites}

安装前在本机运行以下只读检查。

<Prerequisites check="kubectl version
kubectl get nodes -o wide
kubectl get storageclass
helm version
kubectl auth can-i create customresourcedefinitions">
<Prerequisite title="Kubernetes 1.35 或更高版本" command="kubectl version">

服务端版本须满足[支持矩阵](support-matrix.md#kubernetes-and-cluster-requirements)。每个 <TechLinux /> <KubernetesNode>节点</KubernetesNode>都必须支持 `ImageVolume`：`rc` 以<KubernetesImageVolume>镜像卷</KubernetesImageVolume>挂载 <RcKube />、`tini` 与 `env-tools`，无回退方案。

</Prerequisite>
<Prerequisite title="每个 Linux 节点使用 containerd 2.1 或更高版本，或支持 ImageVolume 的 CRI-O" command="kubectl get nodes -o wide">

检查 `CONTAINER-RUNTIME` 列。

</Prerequisite>
<Prerequisite title="一个 Immediate 绑定并支持 PVC 克隆的 CSI StorageClass" command="kubectl get storageclass">

`VOLUMEBINDINGMODE` 必须为 `Immediate`。`kubectl` 输出不显示克隆支持，请核对 <KubernetesCSI>CSI 驱动</KubernetesCSI>文档。见 [StorageClass 要求](../operate/storage-volumes.md#storageclass-requirements)。

</Prerequisite>
<Prerequisite title="本机上的 kubectl 和 Helm" command="kubectl version --client
helm version">

仅 <TechHelm /> 安装方式需要 Helm。

</Prerequisite>
<Prerequisite title="安装 CRD 和集群 RBAC 的权限" command="kubectl auth can-i create customresourcedefinitions">

集群管理员将返回 `yes`。

</Prerequisite>
</Prerequisites>

> [!WARNING]
> 不支持 `volumeBindingMode: WaitForFirstConsumer` 的 `StorageClass`。<RcWorkspace /> 制备会失败并报告 `StorageReady=False`（`WaitForFirstConsumerUnsupported`）。Kind 默认的 `standard`（`local-path`）使用 `WaitForFirstConsumer` 且不支持 <KubernetesPVC /> 克隆。本地测试请见[使用 Kind 在本地试用](#try-locally-with-kind)。

在 <TechLinux /> 上，`rc` 通过 <RcNode /> 节点插件将 <RcWorktree /> 热挂载至运行中的 Workspace，无需重启 Pod；Workspace 命名空间无需为此放行特权 Pod 或 `hostPath` 卷（[隔离](../operate/security/isolation.md#hot-mount-node-plugin)）。

## 使用 Helm 安装 {#install-with-helm}

`charts/rc` <TechHelm /> chart 会安装 <KubernetesCRD />、RBAC、`rc-controller-manager` <KubernetesDeployment />、`rc-manager-config` <KubernetesConfigMap />，以及可选的 <RcSandboxGateway /> 和社区子 chart。完整说明见 [Helm Chart](../../configuration/helm.md)。

### 1. 选择 values 文件 {#_1-choose-a-values-file}

编写自定义 values 文件（见[部署指南](README.md)），或以 `charts/rc/examples/` 中的 [Helm 预设](README.md#start-from-a-helm-preset)为起点。

### 2. 安装或升级 release {#_2-install-or-upgrade-the-release}

从已发布的 OCI chart 安装：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml
```

使用本地仓库中的预设文件安装：

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f charts/rc/examples/values-kind.yaml
```

> [!NOTE]
> 已发布的 OCI chart 已打包可选子 chart。若从本地 <TechGit /> 检出安装并启用了子 chart，须先运行 `make sync-helm-deps`（`helm dependency build charts/rc`）与 `make sync-helm-crds`。

等待控制器 <KubernetesDeployment /> 就绪：

```sh
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

### 3. 决定由谁管理 CRD {#_3-decide-who-manages-the-crds}

默认情况下，chart 负责安装并升级 <KubernetesCRD />，`helm uninstall` 保留 CRD（[CRD 生命周期](../../configuration/helm.md#crd-lifecycle)）。若通过 GitOps 或 `kubectl` 独立管理 CRD，传入 `--set crds.enabled=false`，并在安装或升级控制器前通过 server-side apply 应用 CRD：

```sh
kubectl apply --server-side -f config/crd/bases/
```

升级细节见 [Helm CRD 生命周期](../operate/registries-and-upgrades.md#helm-crd-lifecycle)。

## 使用 Kustomize 安装 {#install-with-kustomize}

不使用 <TechHelm /> 时，可通过发布清单或 Kustomize overlay 部署。

<details>
<summary>安装发布清单或 Kustomize overlay</summary>

### 发布清单（`install.yaml`） {#release-manifest-install-yaml}

每个版本均发布包含 <KubernetesCRD />、RBAC 与控制器的单文件 `install.yaml`：

```sh
kubectl apply --server-side -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

如需固定版本，将 `latest/download` 替换为 `download/v<version>`。

### Kustomize overlay 与 `rc-manager-config` {#kustomize-overlay-and-rc-manager-config}

在 `rc-system` 中应用 `config/default` 与 `rc-manager-config` <KubernetesConfigMap />。完整的 `config.rc.ayaka.io/v1alpha1` schema 示例见 [`config/manager/manager_config.example.yaml`](../../../../../config/manager/manager_config.example.yaml)：

```sh
kubectl apply --server-side -k config/default
kubectl apply -f config/manager/manager_config.example.yaml
kubectl rollout status deployment/rc-controller-manager -n rc-system
```

> [!IMPORTANT]
> Kustomize 的 <KubernetesDeployment /> 传入了 `--runner-image` 等 manager 参数，优先级高于 ConfigMap。如需在 `rc-manager-config` 中管理对应项，须移除相应参数。见[以哪个值为准](../../configuration/manager-config.md#which-value-wins)。

</details>

## 验证安装 {#verify-the-install}

创建冒烟 <RcWorkspace />，确认 <RcKube /> 已通过 <KubernetesImageVolume /> 挂载运行，验证后清理资源。将 `<version>` 替换为已部署的控制器版本（本地快速测试可使用 `latest`）；若已配置 `defaults.workspace.storage`，可省略 `--storage-class`。

```sh
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -

rcctl -n development workspace create smoke \
  --image ghcr.io/nekomeowww/rc/runner:<version> \
  --storage-class csi-hostpath-sc

# rc-kube comes from the ImageVolume at /opt/rc/bin
rcctl -n development exec smoke -- sh -c 'uname -a && /opt/rc/bin/rc-kube --version'

rcctl -n development workspace delete smoke
```

若 Workspace 未就绪，运行 `rcctl -n development doctor` 排查（见 [Doctor](../operate/doctor.md)）。

## 已发布的容器镜像 {#published-container-images}

每个稳定版本均在 `ghcr.io/nekomeowww/rc/` 下发布镜像，标签包括 `<version>`（如 `0.64.0`）、`<major>.<minor>` 与 `latest`。生产环境应固定精确的 `<version>`，确保控制器与 <RcRunnerImage>runner 镜像</RcRunnerImage>同步升级。

<details>
<summary><code>ghcr.io/nekomeowww/rc/</code> 下的所有镜像</summary>

| 镜像 | 平台 | 用途 |
| --- | --- | --- |
| `controller` | `linux/amd64`, `linux/arm64` | 控制器 manager 与 `data-plane-gateway` 二进制文件 |
| `rc-kube` | `linux/amd64`, `linux/arm64` | <TechLinux /> 进程监管程序与 `tini`，通过 `ImageVolume` 挂载 |
| `env-tools` | `linux/amd64`, `linux/arm64` | 只读构建工具（`pixi`、`proto`、`mise`、CA 证书包），通过 `ImageVolume` 挂载至 `/opt/rc/env-tools` |
| `block-archive` | `linux/amd64`, `linux/arm64` | 裸 `Block` <KubernetesPVC /> 的 `partclone.ext4` 与 `zstd` 归档镜像（`ext4-block` 格式） |
| `runner` | `linux/amd64`, `linux/arm64` | 默认 Linux <RcWorkspace /> runner |
| `runner-wayland` | `linux/amd64` | 无头 Wayland GUI 与 Computer Use runner |
| `device-x86sim` | `linux/amd64` | <RcDevice /> <KubernetesPod /> 使用的无 root `x86sim` Apple 模拟器运行时 |
| `runner-windows` | `windows/amd64` | 实验性 <TechWindows /> Workspace runner（通过 `spec.image` 或 `runtime.windowsRunnerImage` 配置） |

各版本同时发布 CLI 镜像：Linux `amd64`/`arm64` 下的 `openai-codex-cli`、`claude-code`、`agy`，以及 Windows `amd64` 下的 `openai-codex-cli-windows`，均提供 `rc-<rc-version>`、`<tool-version>-rc.<rc-version>` 与 `latest` 标签。

</details>

私有镜像仓库或离线环境同步方法见[把镜像同步到私有镜像仓库](../operate/registries-and-upgrades.md#mirror-images-to-a-private-registry)。

## 安装 `rcctl` {#install-rcctl}

通过 Homebrew、已签名发布包或 `go install` 安装 <Rcctl />（见[命令行界面](../cli/README.md#install)），并保持客户端版本与集群所运行版本一致。

## 安装 Agent Skills {#install-agent-skills}

通过 [Skills CLI](https://www.skills.sh/docs) 为编码 Agent 安装 skill（交互式选择所需项）：

```sh
pnpm dlx skills add nekomeowww/rc
```

或使用 `npx`：

```sh
npx skills add nekomeowww/rc
```

账号映射、私有端点与凭据缓存应保留在本地访问设备上，切勿写入共享 skill。见[本地访问与迁移](../../../../../skills/use-rc/references/local-access.md)。

## 使用 Kind 在本地试用 {#try-locally-with-kind}

在 <TechMacOS /> 或 <TechLinux /> 上借助 <TechDocker /> 与 [Kind](https://kind.sigs.k8s.io/) 搭建可随时销毁的本地测试集群。

<details>
<summary>创建带有 <code>csi-driver-host-path</code> 的 Kind 集群</summary>

```sh
git clone https://github.com/nekomeowww/rc.git
cd rc
make setup-kind KIND_CLUSTER=rc-dev
kubectl config use-context kind-rc-dev
kubectl create namespace development --dry-run=client -o yaml | kubectl apply -f -
```

`make setup-kind` 会部署固定版本的 SIG Storage `csi-driver-host-path` 驱动，并创建 `csi-hostpath-sc` <KubernetesStorageClass />。

> [!WARNING]
> 卷数据存放在 Kind <KubernetesNode>节点</KubernetesNode>内部，卷克隆会执行完整文件拷贝。重建集群或驱动 <KubernetesPod /> 会导致所有数据丢失，仅适用于临时测试。

随后按[使用 Helm 安装](#install-with-helm)中的步骤，指定 `charts/rc/examples/values-kind.yaml` 安装。

</details>

## 部署开发构建 {#deploy-a-development-build}

从本地代码检出构建并部署开发镜像。

<details>
<summary>构建镜像并部署到 Kind</summary>

`make docker-build` 会同时构建控制器、`rc-kube` 与 `env-tools` 三个配套镜像，部署时须保持版本一致。

```sh
make docker-build IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev
make docker-build-runner RUNNER_IMG=rc-runner:dev
kind load docker-image rc-controller:dev rc-kube:dev rc-env-tools:dev rc-runner:dev --name rc-dev
make deploy IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
```

推送至集群可访问的镜像仓库：

```sh
make docker-build docker-push \
  IMG=registry.example.com/rc/controller:TAG \
  RC_KUBE_IMG=registry.example.com/rc/rc-kube:TAG \
  ENV_TOOLS_IMG=registry.example.com/rc/env-tools:TAG
make docker-build-runner docker-push-runner RUNNER_IMG=registry.example.com/rc/runner:TAG
```

生成单文件清单 `dist/install.yaml`：

```sh
make build-installer IMG=rc-controller:dev RC_KUBE_IMG=rc-kube:dev ENV_TOOLS_IMG=rc-env-tools:dev RUNNER_IMG=rc-runner:dev
kubectl apply --server-side -f dist/install.yaml
```

</details>

## 卸载 {#uninstall}

> [!WARNING]
> 删除 <KubernetesCRD /> 会级联删除集群中所有 `rc` 自定义资源。卸载生产环境前，先核对 <KubernetesStorageClass /> 回收策略及 <TechS3 /> 归档保留策略。

<details>
<summary>删除控制器和 CRD</summary>

若不再需要持久卷，先删除所有 `rc` 自定义资源，再移除控制器与 CRD。

使用 <TechHelm /> 安装时（`crds.keep: true` 时 `helm uninstall` 会保留 CRD）：

```sh
helm uninstall rc -n rc-system
kubectl delete -f config/crd/bases/
```

Kustomize 或发布清单安装：

```sh
kubectl delete -f https://github.com/nekomeowww/rc/releases/latest/download/install.yaml
```

</details>

## 后续步骤 {#next-steps}

- [快速开始](../get-started/quick-start.md)：创建首个 <RcWorkspace />。
- [支持矩阵](support-matrix.md)：核对操作系统、运行时与存储组合。
- [运维](../operate/README.md)：升级、渐进式发布、指标与诊断。
