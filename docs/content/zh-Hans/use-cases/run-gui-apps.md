# 运行 GUI 应用

本页介绍如何在 <TechLinux /> <RcWorkspace /> 中运行 GUI 应用（例如 Electron 应用），并用 AUV 捕获它的画面。

它适用于桌面应用、无头浏览器，以及需要看到屏幕的 Computer Use Agent。Workspace 运行一个无头 Wayland 会话：它不需要物理显示器，也不提供完整的 GNOME 或 KDE 桌面。对于原生 <TechWindows /> GUI 工作负载，请改用 [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md)。

## 工作原理 {#how-it-works}

Wayland <RcRunnerImage>runner 镜像</RcRunnerImage>会在 <RcWorkspacePod /> 中启动这些组件：

| 组件 | 作用 |
| --- | --- |
| `rc-kube` | 托管应用进程 |
| Sway | 提供虚拟 Wayland 显示 |
| PipeWire 和 WirePlumber | 传输捕获的画面帧 |
| `xdg-desktop-portal` | 提供屏幕录制（screencast）接口 |
| [AUV](https://github.com/moeru-ai/auv) | 捕获画面并保存图片 |

由 `rc-kube` 启动的 GUI 应用共享同一个 Wayland、D-Bus 和 PipeWire 会话。应用不应启动自己的桌面会话。

## 前提条件 {#prerequisites}

<Prerequisites>
<Prerequisite title="rc 能创建 Workspace 和 WorkspaceExec" command="kubectl get crd workspaces.workspaces.rc.ayaka.io workspaceexecs.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaceexecs.workspaces.rc.ayaka.io" />
<Prerequisite title="节点提供 nvidia.com/gpu" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu">

集群提供 GPU 驱动和该资源。见 [GPU](../guide/deploy/features/gpu.md)。使用软件渲染时跳过此项，并从 Workspace 资源中移除 `nvidia.com/gpu`。没有 GPU 时的性能和兼容性需要单独评估。

</Prerequisite>
<Prerequisite title="带有 Wayland 和 AUV 的 runner 镜像" command="docker manifest inspect ghcr.io/nekomeowww/rc/runner-wayland:<version>">

例如 `ghcr.io/nekomeowww/rc/runner-wayland:<version>`（`linux/amd64`）。<RcManager>控制器</RcManager>还必须能拉取它的 `rc-kube` 镜像。

</Prerequisite>
<Prerequisite title="私有镜像：拉取凭据" command="kubectl -n <namespace> get serviceaccount <serviceaccount> -o jsonpath='{.imagePullSecrets}'">

节点信任 registry 证书，并且 <RcWorkspace /> 的 <KubernetesServiceAccount /> 有拉取凭据。

</Prerequisite>
<Prerequisite title="应用能在 Wayland 上运行">

应用支持原生 Wayland，或者使用 Electron、GTK 或 Qt 提供的 Wayland 后端。

</Prerequisite>
</Prerequisites>

## 创建 Workspace {#create-a-workspace}

把这个资源保存为 `gui-workspace.yaml`。把镜像占位符替换为 Wayland runner 镜像：

```yaml
apiVersion: workspaces.rc.ayaka.io/v1alpha1
kind: Workspace
metadata:
  name: gui-workspace
  namespace: development
spec:
  desiredState: Running
  image: "<wayland-runner-image>"
  storage:
    size: 20Gi
  resources:
    requests:
      cpu: 250m
      memory: 512Mi
      nvidia.com/gpu: "1"
    limits:
      cpu: "4"
      memory: 8Gi
      nvidia.com/gpu: "1"
```

应用它，并等待 <RcWorkspace /> 就绪：

```sh
kubectl apply -f gui-workspace.yaml

kubectl -n development wait \
  --for=condition=Ready \
  workspace/gui-workspace \
  --timeout=5m
```

## 检查 GUI 运行时 {#check-the-gui-runtime}

Workspace 的就绪检查目前还不覆盖 GUI。<RcWorkspace /> 变为 `Ready` 之后，请自己检查运行时：

```sh
kubectl -n development exec gui-workspace -c rc-kube -- rc-wayland-health
```

检查成功表示以下各项可用：

- `rc-kube` socket；
- Wayland 显示 socket；
- PipeWire；以及
- Wayland 屏幕录制 portal。

如果 Workspace 请求了 GPU，检查分配到的设备：

```sh
kubectl -n development exec gui-workspace -c rc-kube -- \
  nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader
```

## 安装应用 {#install-the-application}

把应用的依赖放在持久化的 home 目录中，或者放进派生镜像。

### 用户级依赖 {#user-level-dependencies}

把 <TechNodejs /> 包、Electron 以及其他不需要 root 的依赖安装到 `/home/agent` 下。这个目录位于 <RcWorkspace /> 卷上，<RcWorkspacePod /> 重启后依然保留。例如，安装 Electron：

```sh
rcctl -n development exec gui-workspace -- \
  bash -lc '
    set -eu
    mkdir -p /home/agent/apps/my-electron-app
    cd /home/agent/apps/my-electron-app
    if ! test -f package.json; then npm init -y; fi
    npm install --save-exact electron@44.0.0
  '
```

应用的源代码也可以放在挂载到 Workspace 的 <RcWorktree /> 中。

### 系统依赖 {#system-dependencies}

需要 `apt` 安装的库，请加到派生镜像中。Workspace 以非 root 用户运行，无法在运行时安装系统软件包。

```dockerfile
FROM <wayland-runner-image>

USER root
RUN apt-get update \
    && apt-get install -y --no-install-recommends <application-packages> \
    && rm -rf /var/lib/apt/lists/*

COPY --chown=1000:1000 . /opt/gui-app

USER 1000:1000
```

> [!IMPORTANT]
> 派生镜像必须保留 runner 的 `RC_KUBE_INIT` 程序、s6 服务和 Wayland 环境。<RcManager>控制器</RcManager>注入 `rc-kube`，再由 `RC_KUBE_INIT` 程序在 s6 监管树中启动它。请用 <RcWorkspaceExec />（`rcctl exec`）启动 GUI 应用，不要把它作为 Workspace 容器的主进程。

## 启动应用 {#start-the-application}

直接启动原生 Wayland 应用：

```sh
rcctl -n development exec --detach gui-workspace -- \
  /opt/gui-app/bin/my-app
```

对于 Electron，请使用已在此运行时上验证过的渲染参数：

```sh
rcctl -n development exec --detach gui-workspace -- \
  bash -lc '
    cd /home/agent/apps/my-electron-app
    exec ./node_modules/.bin/electron \
      --no-sandbox \
      --ozone-platform=wayland \
      --use-gl=angle \
      --use-angle=gl \
      --ignore-gpu-blocklist \
      --enable-gpu-rasterization \
      .
  '
```

`--detach` 让应用在 <RcWorkspace /> 中持续运行。用以下命令查看和管理它：

```sh
rcctl -n development ps --workspace gui-workspace
rcctl -n development logs <process-id>
rcctl -n development stop <process-id>
```

rc 会保留每个 <RcWorkspaceExec /> 的执行历史。复用相同的进程标识不会再次运行应用。要启动更新后的应用，请创建一个新的 WorkspaceExec。

## 用 AUV 捕获画面 {#capture-the-display-with-auv}

列出虚拟显示：

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.list --json
```

默认运行时有一个 1280x720 的虚拟显示。捕获它：

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.capture \
    --store-root /home/agent/auv-runs \
    --json
```

成功的结果包含：

- 显示的名称和尺寸；
- 捕获后端（Wayland portal 和 PipeWire）；
- 图片格式；以及
- 图片在 <RcWorkspace /> 中的路径。

`rcctl exec` 返回的是图片的元数据和路径，而不是图片本身。用 AUV 返回的路径把图片复制出来：

```sh
rcctl -n development cp gui-workspace:/home/agent/auv-runs/<artifact-path>.png ./capture.png

# 或者使用 kubectl：
kubectl -n development cp -c rc-kube \
  gui-workspace:/home/agent/auv-runs/<artifact-path>.png \
  ./capture.png
```

Agent 集成也可以在 Workspace 中读取图片并直接返回。

## 停止应用或 Workspace {#stop-the-application-or-the-workspace}

停止单个应用用 `rcctl stop <process-id>`，见[启动应用](#start-the-application)。不再需要 GPU 时，停止 <RcWorkspace />：

```sh
rcctl -n development workspace stop gui-workspace
```

停止 Workspace 会释放它的 <KubernetesPod /> 和 GPU，并保留 `/home/agent` 卷。再次启动时会创建一个全新的 Wayland 会话：

```sh
rcctl -n development workspace start gui-workspace
```

## 故障排查 {#troubleshooting}

| 现象 | 检查什么 |
| --- | --- |
| <RcWorkspace /> 处于 `Ready`，但应用无法连接 Wayland | 运行 `rc-wayland-health`（参见 [检查 GUI 运行时](#check-the-gui-runtime)）。如果检查失败，请阅读 Workspace 容器日志，确认 Sway、PipeWire、WirePlumber 和屏幕录制 portal 都在运行。 |
| Electron 只显示背景或黑屏 | 确认 Electron 使用原生 Wayland 和已验证的渲染后端：`--ozone-platform=wayland`、`--use-gl=angle`、`--use-angle=gl`。进程出现在 `nvidia-smi` 中并不足以证明正常；请检查捕获的图片中是否包含应用窗口。 |
| AUV 创建了屏幕录制会话，但收不到画面帧 | 确认 WirePlumber 正在运行。PipeWire 提供媒体图，WirePlumber 把 portal 的输出连接到 AUV 的捕获流。 |
| 无法拉取私有镜像 | 分别检查节点是否信任 registry 证书，以及 Workspace <KubernetesServiceAccount /> 是否引用了有效的镜像拉取凭据。禁用 ServiceAccount token 挂载时，rc 会省略 `serviceAccountName`，所以在这两项设置分开之前，使用私有镜像时请保持 token 挂载开启。 |
| Electron 报告 sandbox 错误 | 示例用 `--no-sandbox` 启动 Electron。<Kubernetes /> 容器安全策略依然生效，但 Electron 的 Chromium sandbox 已关闭。加载不可信的网页内容之前，请规划另一层隔离。 |

## 下一步 {#next-steps}

- [命令行界面](../guide/cli/README.md)：管理进程和复制文件。
- [支持矩阵](../guide/deploy/support-matrix.md)：各平台对 GUI 和 Computer Use 的支持。
- [隔离](../guide/operate/security/isolation.md)：为不可信的工作负载选择运行时。
