# 镜像仓库与升级

本页帮助你从私有镜像仓库拉取 `rc` 镜像，用 <TechHelm /> 管理 <KubernetesCRD />，并安全地升级或回滚 `rc`。

当集群无法从公共镜像仓库拉取镜像、自动扩容的<KubernetesNode>节点</KubernetesNode>触发镜像仓库限流时，以及每次升级 `rc` 之前，都可以参考本页。

## 前提条件 {#prerequisites}

<Prerequisites>
<Prerequisite title="每个 Linux 节点都支持 ImageVolume" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,KUBELET:.status.nodeInfo.kubeletVersion,RUNTIME:.status.nodeInfo.containerRuntimeVersion">

Kubernetes `1.35` 和 `containerd` `2.1`，或支持 `ImageVolume` 的 CRI-O。见[支持矩阵](../deploy/support-matrix.md#kubernetes-and-cluster-requirements)。

</Prerequisite>
<Prerequisite title="你知道当前安装的 release" command="helm -n rc-system history rc">

用于 Helm 升级或回滚。release 名为 `rc`，位于 `rc-system`，与[安装](../deploy/installation.md)一致。

</Prerequisite>
<Prerequisite title="目标版本的 rcctl" command="rcctl doctor -A">

升级前运行。见[用新版 `rcctl` 检查集群](#_2-check-the-cluster-with-the-new-rcctl)。

</Prerequisite>
<Prerequisite title="私有镜像仓库：镜像已同步" command="docker manifest inspect registry.example.com/rc/controller:<version>">

你有推送权限，并且每个节点都能从中拉取。

</Prerequisite>
</Prerequisites>

> [!WARNING]
> `rc` `v0.52.2` 及之后的版本通过 `ImageVolume` 把 `rc-kube` 和 `tini` 挂载到每个 <TechLinux /> <RcWorkspacePod /> 中，并把 `env-tools` 挂载到 `WorkspaceEnvironment` Build（构建）Pod 中。旧的 `rc-kube-install` init 容器已经移除。把 `rc` 升级到该版本或更高版本之前，请先升级每个 Linux 节点上的 kubelet 和 `containerd`。在旧<KubernetesNode>节点</KubernetesNode>上，<KubernetesPod /> 会停留在 `ContainerCreating`，kubelet 报错称不支持 `image` 卷来源，或不支持在镜像卷上使用 `subPath`。

## 把镜像同步到私有镜像仓库 {#mirror-images-to-a-private-registry}

在生产集群或离线集群中，把下面 9 个镜像同步到你的镜像仓库，这样新<KubernetesNode>节点</KubernetesNode>在扩容时不会从公共镜像仓库拉取。每一行都列出了让 `rc` 指向你的副本的配置项。

| # | 镜像 | 用途 | 配置项 |
| --- | --- | --- | --- |
| 1 | `ghcr.io/nekomeowww/rc/controller:<version>` | <RcManager>控制器 manager</RcManager> 和 <RcSandboxGateway /> | `image.repository` 和 `image.tag` |
| 2 | `ghcr.io/nekomeowww/rc/rc-kube:<version>` | `rc-kube` 和 `tini`，通过 `ImageVolume` 挂载 | `managerConfig.config.runtime.rcKubeImage` |
| 3 | `ghcr.io/nekomeowww/rc/env-tools:<version>` | `WorkspaceEnvironment` 构建工具，通过 `ImageVolume` 挂载 | `managerConfig.config.runtime.envToolsImage` |
| 4 | `ghcr.io/nekomeowww/rc/block-archive:<version>` | `ext4-block` 归档工具（`partclone.ext4` 和 `zstd`） | `managerConfig.config.storageArchive.blockArchiveImage` |
| 5 | `ghcr.io/nekomeowww/rc/runner:<version>` | 默认的 <TechLinux /> <RcWorkspace /> runner | `managerConfig.config.runtime.runnerImage` |
| 6 | `ghcr.io/nekomeowww/rc/runner-wayland:<version>` | 可选的无头 Wayland GUI 和 Computer Use runner | `Workspace.spec.image` |
| 7 | `docker.io/library/docker:<tag>-dind` | <TechDocker>Docker-in-Docker</TechDocker> sidecar。chart 设置为 `docker:29-dind`；内置默认值为 `docker:28-dind`。 | `managerConfig.config.docker.dindImage` |
| 8 | `docker.io/kopia/kopia:0.22.3` | Kopia 归档和恢复 <KubernetesJob /> | `managerConfig.config.storageArchive.kopia.image` |
| 9 | `registry.k8s.io/pause:3.10` | 在归档 Job 运行期间占用节点本地 <KubernetesPVC /> | `managerConfig.config.storageArchive.holdImage` |

标签和平台见[已发布的容器镜像](../deploy/installation.md#published-container-images)。

<details>
<summary>私有镜像仓库和 <code>docker.registryMirror</code> 的 Helm values</summary>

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

`charts/rc` OCI chart（`oci://ghcr.io/nekomeowww/rc/charts/rc`）遵循 cert-manager 的 <KubernetesCRD /> 模式。发布 CI 会把 `config/crd/bases/` 中生成的 CRD 打包进 chart。<TechGit /> 中只在 `config/crd/bases/` 保留一份唯一来源。

```yaml
crds:
  # Install and upgrade rc CRDs on `helm upgrade --install`.
  # Set to false when you manage CRDs another way (for example GitOps or kubectl apply).
  enabled: true
  # Annotate CRDs with `helm.sh/resource-policy: keep`, so `helm uninstall` does not
  # delete the CRDs and, with them, every Workspace, Repository, and Worktree.
  keep: true
```

| 部署方式 | 配置值 | 你需要做的 |
| --- | --- | --- |
| 标准 <TechHelm /> 安装（推荐） | `crds.enabled: true`、`crds.keep: true`（默认值） | `helm upgrade --install` 会升级 CRD，并在 `helm uninstall` 时保留它们。 |
| GitOps 或外部管理 CRD | `crds.enabled: false` | 在升级控制器之前运行 `kubectl apply --server-side -f config/crd/bases/`。 |

## 升级 `rc` {#upgrade-rc}

### 1. 备份当前状态 {#_1-back-up-the-current-state}

```sh
kubectl -n rc-system get configmap rc-manager-config -o yaml > rc-manager-config.backup.yaml
kubectl -n rc-system get deployment rc-controller-manager \
  -o jsonpath='{.spec.template.spec.containers[0].image}{"\n"}' > rc-controller-image.backup.txt
```

### 2. 用新版 `rcctl` 检查集群 {#_2-check-the-cluster-with-the-new-rcctl}

对集群运行目标版本的 `rcctl`。它会按新规则检查当前的 <RcRuntimeDefinition />、<RcWorkspace />、<RcDevice /> 和 manager 配置，报告并列、冲突、依赖叠加的定义以及已移除的 manager 配置字段。请在升级前修复这些问题。见 [Doctor](doctor.md#check-runtimedefinitions-before-an-upgrade)。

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

确认 `rc-manager-config` 已重新加载，且没有 `ConfigReloadFailed` 警告：

```sh
kubectl -n rc-system get events \
  --field-selector involvedObject.name=rc-manager-config \
  --sort-by=.lastTimestamp | tail -n 5
```

### 4. 对每种运行时做冒烟测试 {#_4-smoke-test-every-runtime}

在集群中的每种运行时上运行一个冒烟测试 <RcWorkspace />（例如 `runc`、`kata-clh-runtime-rs` 和 `gvisor`；每种都加上对应的 `--runtime-class`）：

```sh
kubectl create namespace smoke-test --dry-run=client -o yaml | kubectl apply -f -

rcctl -n smoke-test workspace create upgrade-smoke
rcctl -n smoke-test exec upgrade-smoke -- /opt/rc/bin/rc-kube --version
rcctl -n smoke-test doctor
rcctl -n smoke-test workspace delete upgrade-smoke
```

在新版本承接流量期间，关注[关键指标](observability.md#key-metrics)。

## 回滚 {#roll-back}

> [!WARNING]
> 回滚时绝不要删除 <KubernetesCRD />。CRD schema 在各个次版本之间只会新增字段。删除一个 CRD 会删除该类型的所有 `Workspace`、`Repository`、`Worktree` 和 `WorkspaceEnvironment` 对象。

<details>
<summary>回滚命令（Helm 和 Kustomize）</summary>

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

- [渐进式发布](../../configuration/rollouts.md)：先把镜像版本切换到一个群组。
- [可观测性](observability.md)：升级期间需要关注的指标。
- [Doctor](doctor.md)：升级后诊断问题。
