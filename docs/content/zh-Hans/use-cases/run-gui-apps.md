# 运行 GUI 应用

在 <TechLinux /> <RcWorkspace /> 中，你可以直接运行 Electron 桌面应用或无头浏览器，并用 [AUV](https://github.com/moeru-ai/auv) 实时捕获屏幕画面——非常适合桌面自动化、浏览器测试，以及需要观察界面的 Computer Use Agent。

这类 Workspace 运行无头 Wayland 会话：不需要物理显示器，也不会启动完整的 GNOME 或 KDE 桌面。如果你的目标是原生 <TechWindows /> GUI 工作负载，请改用 [Windows 11](../guide/deploy/targets/for-windows-11-cluster.md)。

## 工作原理 {#how-it-works}

Wayland <RcRunnerImage>runner 镜像</RcRunnerImage>会在 <RcWorkspacePod /> 内自动拉起以下组件：

| 组件 | 作用 |
| --- | --- |
| `rc-kube` | 托管应用进程 |
| Sway | 提供虚拟 Wayland 显示 |
| PipeWire 与 WirePlumber | 传输捕获到的画面帧 |
| `xdg-desktop-portal` | 暴露屏幕录制接口 |
| [AUV](https://github.com/moeru-ai/auv) | 捕获屏幕并保存截图 |

所有由 `rc-kube` 启动的 GUI 应用共享同一个 Wayland、D-Bus 和 PipeWire 会话，直接接入即可，无需自行拉起桌面会话。

## 前提条件 {#prerequisites}

<Prerequisites>
<Prerequisite title="rc 能创建 Workspace 和 WorkspaceExec" command="kubectl get crd workspaces.workspaces.rc.ayaka.io workspaceexecs.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io
kubectl -n <namespace> auth can-i create workspaceexecs.workspaces.rc.ayaka.io" />
<Prerequisite title="节点提供 nvidia.com/gpu" command="kubectl get nodes -o custom-columns=NAME:.metadata.name,GPU:.status.allocatable.nvidia\.com/gpu">

集群已配置 GPU 驱动并上报该资源（见 [GPU](../guide/deploy/features/gpu.md)）。若改用软件渲染，可跳过此项并在 Workspace 资源中去掉 `nvidia.com/gpu`，无 GPU 场景下的性能与兼容性需单独评估。

</Prerequisite>
<Prerequisite title="带有 Wayland 和 AUV 的 runner 镜像" command="docker manifest inspect ghcr.io/nekomeowww/rc/runner-wayland:<version>">

可使用如 `ghcr.io/nekomeowww/rc/runner-wayland:<version>`（`linux/amd64`）的镜像，同时确保 <RcManager>控制器</RcManager> 也能正常拉取其 `rc-kube` 镜像。

</Prerequisite>
<Prerequisite title="私有镜像：拉取凭据" command="kubectl -n <namespace> get serviceaccount <serviceaccount> -o jsonpath='{.imagePullSecrets}'">

节点信任你的镜像仓库证书，且 <RcWorkspace /> 使用的 <KubernetesServiceAccount /> 已配置有效的拉取凭据。

</Prerequisite>
<Prerequisite title="应用能在 Wayland 上运行">

应用支持原生 Wayland，或可通过 Electron、GTK、Qt 提供的 Wayland 后端运行。

</Prerequisite>
</Prerequisites>

## 创建 Workspace {#create-a-workspace}

将下面的清单保存为 `gui-workspace.yaml`，并把 `<wayland-runner-image>` 替换为实际使用的 Wayland runner 镜像：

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

应用清单，并等待 <RcWorkspace /> 进入 `Ready` 状态：

```sh
kubectl apply -f gui-workspace.yaml

kubectl -n development wait \
  --for=condition=Ready \
  workspace/gui-workspace \
  --timeout=5m
```

## 检查 GUI 运行时 {#check-the-gui-runtime}

目前 <RcWorkspace /> 的就绪探针还不涵盖图形栈，Workspace 变为 `Ready` 后，建议手动验证一次 Wayland 运行时：

```sh
kubectl -n development exec gui-workspace -c rc-kube -- rc-wayland-health
```

检查通过即说明以下四项均已就绪：

- `rc-kube` 控制 socket
- Wayland 显示 socket
- PipeWire 服务
- Wayland 屏幕录制 portal

如果为 Workspace 申请了 GPU，顺手确认下设备分配情况：

```sh
kubectl -n development exec gui-workspace -c rc-kube -- \
  nvidia-smi --query-gpu=name,memory.total,driver_version --format=csv,noheader
```

## 安装应用 {#install-the-application}

用户态依赖可以直接装进持久化的主目录，系统级依赖则打包进派生镜像。

### 用户级依赖 {#user-level-dependencies}

不需要 root 权限的依赖（例如 <TechNodejs /> 包与 Electron）都可以安装到 `/home/agent` 下。该目录位于 <RcWorkspace /> 卷中，即使 <RcWorkspacePod /> 重建也会保留。以安装 Electron 为例：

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

应用源码也可以放在挂载到 Workspace 的 <RcWorktree /> 中。

### 系统依赖 {#system-dependencies}

Workspace 以非 root 用户运行，无法在运行期间通过 `apt` 安装系统软件包；需要的底层库请提前打包到派生镜像里：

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
> 构建派生镜像时务必保留 runner 镜像原有的 `RC_KUBE_INIT` 程序、s6 服务与 Wayland 环境变量。<RcManager>控制器</RcManager> 会自动注入 `rc-kube`，并由 `RC_KUBE_INIT` 在 s6 监管树中拉起它。启动 GUI 应用时请使用 <RcWorkspaceExec />（`rcctl exec`），不要替换 Workspace 容器的主进程。

## 启动应用 {#start-the-application}

在后台直接启动原生 Wayland 应用：

```sh
rcctl -n development exec --detach gui-workspace -- \
  /opt/gui-app/bin/my-app
```

如果是 Electron 应用，使用该运行时下验证通过的渲染参数启动：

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

以分离模式启动后，即使本地终端关闭，应用仍会在 <RcWorkspace /> 内持续运行。你可以随时查看进程、拉取日志或停止它：

```sh
rcctl -n development ps --workspace gui-workspace
rcctl -n development logs <process-id>
rcctl -n development stop <process-id>
```

`rc` 会保留每次 <RcWorkspaceExec /> 的执行历史，复用同一个进程标识不会重新运行应用；更新版本后如需重启，请创建新的 WorkspaceExec。

## 用 AUV 捕获画面 {#capture-the-display-with-auv}

先列出 Workspace 内可用的虚拟显示器：

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.list --json
```

运行时默认提供一个 `1280x720` 的虚拟显示。执行截屏：

```sh
rcctl -n development exec gui-workspace -- \
  auv invoke display.capture \
    --store-root /home/agent/auv-runs \
    --json
```

成功返回的 JSON 包含以下字段：

- 显示器名称与分辨率
- 捕获后端（Wayland portal 与 PipeWire）
- 图片格式
- 截图在 <RcWorkspace /> 内的保存路径

`rcctl exec` 只返回元数据与路径，不含图片字节本身。按 AUV 返回的路径把截图复制到本地：

```sh
rcctl -n development cp gui-workspace:/home/agent/auv-runs/<artifact-path>.png ./capture.png

# 或者使用 kubectl：
kubectl -n development cp -c rc-kube \
  gui-workspace:/home/agent/auv-runs/<artifact-path>.png \
  ./capture.png
```

如果是在 Agent 集成中使用，也可以直接在 Workspace 内读取截图文件并返回，无需先拉到本地。

## 停止应用或 Workspace {#stop-the-application-or-the-workspace}

只想结束单个应用时，按[启动应用](#start-the-application)中的方式执行 `rcctl stop <process-id>` 即可。不再需要 GPU 时，可以停掉整个 <RcWorkspace />：

```sh
rcctl -n development workspace stop gui-workspace
```

停止后会自动释放 <KubernetesPod /> 与 GPU，同时完整保留 `/home/agent` 卷。下次重新启动时会拉起一个全新的 Wayland 会话：

```sh
rcctl -n development workspace start gui-workspace
```

## 故障排查 {#troubleshooting}

| 现象 | 排查建议 |
| --- | --- |
| Workspace 已处于 `Ready`，但应用无法连接 Wayland | 运行 `rc-wayland-health`（见[检查 GUI 运行时](#check-the-gui-runtime)）。如果失败，请查看 Workspace 容器日志，确认 Sway、PipeWire、WirePlumber 和屏幕录制 portal 均正常运行。 |
| Electron 只显示纯色背景或黑屏 | 确认 Electron 启用了原生 Wayland 与已验证的渲染后端：`--ozone-platform=wayland`、`--use-gl=angle`、`--use-angle=gl`。仅在 `nvidia-smi` 中看到进程并不足以说明渲染正常，请直接检查截取到的图片中是否包含应用窗口。 |
| AUV 创建了录屏会话，但收不到画面帧 | 确认 WirePlumber 正在运行。PipeWire 负责媒体图，WirePlumber 负责将 portal 输出连接到 AUV 的捕获流。 |
| 无法拉取私有镜像 | 分别确认节点信任镜像仓库证书，且 Workspace 的 <KubernetesServiceAccount /> 关联了有效的 `imagePullSecrets`。当禁用 ServiceAccount token 挂载时，`rc` 会省略 `serviceAccountName`，因此在两项配置拆解前，拉取私有镜像请保持 token 挂载开启。 |
| Electron 报 sandbox 错误 | 示例使用 `--no-sandbox` 启动 Electron。<Kubernetes /> 容器安全策略依然有效，但 Electron 内置的 Chromium sandbox 已关闭；在加载不可信网页内容前，请规划额外的隔离层。 |

## 下一步 {#next-steps}

- [命令行界面](../guide/cli/README.md)：管理后台进程与传输文件。
- [支持矩阵](../guide/deploy/support-matrix.md)：对比各平台对 GUI 与 Computer Use 的支持。
- [隔离](../guide/operate/security/isolation.md)：为不可信工作负载选择合适的运行时。
