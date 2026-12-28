# 镜像仓库与升级

将 `rc` 容器镜像同步至私有仓库，借助 <TechHelm /> 安全管理 <KubernetesCRD />，并在扩容或版本演进期间平稳完成升级与回滚，避免<KubernetesNode>节点</KubernetesNode>拉取公网镜像触发限流。

## 前提条件 {#prerequisites}

<Prerequisites>
<Prerequisite title="每个 Linux 节点都支持 ImageVolume" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,KUBELET:.status.nodeInfo.kubeletVersion,RUNTIME:.status.nodeInfo.containerRuntimeVersion">

Kubernetes `1.35` 和 `containerd` `2.1`，或支持 `ImageVolume` 的 CRI-O。见[支持矩阵](../deploy/support-matrix.md#kubernetes-and-cluster-requirements)。

</Prerequisite>
<Prerequisite title="确认当前安装的 release" command="helm -n rc-system history rc">

用于 Helm 升级或回滚。默认 release 名为 `rc`、位于 `rc-system`，与[安装](../deploy/installation.md)一致。

</Prerequisite>
<Prerequisite title="准备好目标版本的 rcctl" command="rcctl doctor -A">

升级前运行。见[用新版 `rcctl` 检查集群](#_2-check-the-cluster-with-the-new-rcctl)。

</Prerequisite>
<Prerequisite title="私有镜像仓库：镜像已完成同步" command="docker manifest inspect registry.example.com/rc/controller:<version>">

具备仓库推送权限，且所有节点均可正常拉取。

</Prerequisite>
</Prerequisites>

> [!WARNING]
> `rc` `v0.52.2` 及之后版本通过 <KubernetesImageVolume /> 向每个 <TechLinux /> <RcWorkspacePod /> 挂载 <RcKube /> 和 `tini`，并向 <RcWorkspaceEnvironment /> 构建 Pod 挂载 `env-tools`；旧版 `rc-kube-install` init 容器已彻底移除。升级 `rc` 前请先升级所有 Linux <KubernetesNode>节点</KubernetesNode>的 kubelet 与 <TechContainerd />，否则 <KubernetesPod /> 会卡在 `ContainerCreating`，并报不支持 `image` 卷来源或镜像卷 `subPath`。

## 把镜像同步到私有镜像仓库 {#mirror-images-to-a-private-registry}

在生产或离线集群中，同步以下 9 个镜像至私有仓库，确保新扩容<KubernetesNode>节点</KubernetesNode>不再访问公网仓库。下表给出对应的 Helm 配置项。

| # | 镜像 | 用途 | Helm 配置项 |
| --- | --- | --- | --- |
| 1 | `ghcr.io/nekomeowww/rc/controller:<version>` | <RcManager>控制器 manager</RcManager> 与 <RcSandboxGateway /> | `image.repository` 与 `image.tag` |
| 2 | `ghcr.io/nekomeowww/rc/rc-kube:<version>` | 通过 `ImageVolume` 挂载的 `rc-kube` 与 `tini` | `managerConfig.config.runtime.rcKubeImage` |
| 3 | `ghcr.io/nekomeowww/rc/env-tools:<version>` | 通过 `ImageVolume` 挂载的 `WorkspaceEnvironment` 构建工具 | `managerConfig.config.runtime.envToolsImage` |
| 4 | `ghcr.io/nekomeowww/rc/block-archive:<version>` | `ext4-block` 归档镜像（`partclone.ext4` 与 `zstd`） | `managerConfig.config.storageArchive.blockArchiveImage` |
| 5 | `ghcr.io/nekomeowww/rc/runner:<version>` | 默认 <TechLinux /> <RcWorkspace /> runner | `managerConfig.config.runtime.runnerImage` |
| 6 | `ghcr.io/nekomeowww/rc/runner-wayland:<version>` | 可选无头 Wayland GUI 与 Computer Use runner | `Workspace.spec.image` |
| 7 | `docker.io/library/docker:<tag>-dind` | <TechDocker>Docker-in-Docker</TechDocker> sidecar（chart 默认 `docker:29-dind`，程序内置默认 `docker:28-dind`） | `managerConfig.config.docker.dindImage` |
| 8 | `docker.io/kopia/kopia:0.22.3` | Kopia 归档与恢复 <KubernetesJob /> | `managerConfig.config.storageArchive.kopia.image` |
| 9 | `registry.k8s.io/pause:3.10` | 归档期间固定节点本地 <KubernetesPVC /> 的占位 Pod | `managerConfig.config.storageArchive.holdImage` |

完整标签与支持架构见[已发布的容器镜像](../deploy/installation.md#published-container-images)。

<details>
<summary>私有镜像仓库与 <code>docker.registryMirror</code> 的 Helm values</summary>

```yaml
image:
  repository: registry.example.com/rc/controller
  tag: "<version>"

managerConfig:
  config:
    runtime:
      runnerImage: registry.example.com/rc/runner:<version>
      rcKubeImage: registry.example.com/rc/rc-kube:<version>
      envToolsImage: registry.example.com/rc/env-tools:<version>
    docker:
      dindImage: registry.example.com/rc/docker:28-dind
      # Optional: a pull-through registry mirror passed to dockerd inside Docker-in-Docker sidecars.
      registryMirror: http://registry-mirror.rc-system.svc.cluster.local:5000
    storageArchive:
      blockArchiveImage: registry.example.com/rc/block-archive:<version>
      holdImage: registry.example.com/rc/pause:3.10
      kopia:
        image: registry.example.com/rc/kopia:0.22.3
```

</details>

## Helm CRD 生命周期 {#helm-crd-lifecycle}

`charts/rc` OCI chart（`oci://ghcr.io/nekomeowww/rc/charts/rc`）采用 cert-manager 风格的 <KubernetesCRD /> 管理模式：发布 CI 将 `config/crd/bases/` 下生成的 CRD 打包进 chart，<TechGit /> 仓库内仅维护 `config/crd/bases/` 这一份唯一来源。

```yaml
crds:
  # Install and upgrade rc CRDs on `helm upgrade --install`.
  # Set to false when you manage CRDs another way (for example GitOps or kubectl apply).
  enabled: true
  # Annotate CRDs with `helm.sh/resource-policy: keep`, so `helm uninstall` does not
  # delete the CRDs and, with them, every Workspace, Repository, and Worktree.
  keep: true
```

| 部署方式 | 配置值 | 运维操作 |
| --- | --- | --- |
| 标准 <TechHelm /> 安装（推荐） | `crds.enabled: true`、`crds.keep: true`（默认值） | `helm upgrade --install` 自动升级 CRD，且 `helm uninstall` 时保留 CRD。 |
| GitOps 或外部 CRD 管理 | `crds.enabled: false` | 升级控制器前先执行 `kubectl apply --server-side -f config/crd/bases/`。 |

## 升级 `rc` {#upgrade-rc}

### 1. 备份当前状态 {#_1-back-up-the-current-state}

```sh
kubectl -n rc-system get configmap rc-manager-config -o yaml > rc-manager-config.backup.yaml
kubectl -n rc-system get deployment rc-controller-manager \
  -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}' > rc-controller-image.backup.txt
```

### 2. 用新版 `rcctl` 检查集群 {#_2-check-the-cluster-with-the-new-rcctl}

升级前，先使用目标版本的 <Rcctl /> 扫描集群。它会按新版规则校验线上 <RcRuntimeDefinition />、<RcWorkspace />、<RcDevice /> 及 `rc-manager-config`，检出优先级并列、调度冲突、历史叠加依赖与已移除配置项（[Doctor](doctor.md#check-runtimedefinitions-before-an-upgrade)）。请先修复阻塞项再继续。

```sh
rcctl doctor -A
```

### 3. 升级 Helm release {#_3-upgrade-the-helm-release}

```sh
helm upgrade --install rc oci://ghcr.io/nekomeowww/rc/charts/rc \
  --namespace rc-system --create-namespace \
  -f my-cluster-values.yaml

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

检查 `rc-manager-config` 事件，确认未触发 `ConfigReloadFailed`：

```sh
kubectl -n rc-system get events \
  --field-selector involvedObject.name=rc-manager-config \
  --sort-by=.lastTimestamp | tail -n 5
```

### 4. 对每种运行时做冒烟测试 {#_4-smoke-test-every-runtime}

针对集群启用的每种运行时（如 `runc`、`kata-clh-runtime-rs`、`gvisor`，分别传入 `--runtime-class`）创建冒烟 <RcWorkspace />：

```sh
kubectl create namespace smoke-test --dry-run=client -o yaml | kubectl apply -f -

rcctl -n smoke-test workspace create upgrade-smoke
rcctl -n smoke-test exec upgrade-smoke -- /opt/rc/bin/rc-kube --version
rcctl -n smoke-test doctor
rcctl -n smoke-test workspace delete upgrade-smoke
```

新版本承接流量期间持续观察[关键指标](observability.md#key-metrics)。

## 回滚 {#roll-back}

> [!WARNING]
> 回滚时严禁删除 <KubernetesCRD />。次版本升级仅对 CRD schema 做增量扩展；删除 CRD 会连带清除该类型的全部 `Workspace`、`Repository`、`Worktree` 与 `WorkspaceEnvironment` 对象。

<details>
<summary>回滚命令（Helm 与 Kustomize）</summary>

```sh
# 1. Restore the previous ConfigMap
kubectl apply -f rc-manager-config.backup.yaml

# 2. Roll back the Helm release
helm rollback rc -n rc-system
# Kustomize alternative:
# kubectl -n rc-system rollout undo deployment/rc-controller-manager

kubectl rollout status deployment/rc-controller-manager -n rc-system
```

</details>

## 后续步骤 {#next-steps}

- [渐进式发布](../../configuration/rollouts.md)：先面向灰度群组切换 runner 镜像。
- [可观测性](observability.md)：升级期间重点关注的指标与告警。
- [Doctor](doctor.md)：升级后的异常排查。
