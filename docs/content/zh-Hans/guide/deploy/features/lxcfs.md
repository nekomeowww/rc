# LXCFS

启用 <TechLXCFS /> 后，<TechLinux /> <TechRunc /> <RcWorkspace /> 会挂载容器感知的 `/proc` 与 `/sys` 视图，使 `free`、`top`、`nproc` 与 `uptime` 显示 Workspace 自身配额而非宿主机<KubernetesNode>节点</KubernetesNode>信息。[LXCFS](https://github.com/lxc/lxcfs) 是节点级 FUSE 文件系统；运维在 `runc` 节点安装并在 manager 中设置一次 `runtime.lxcfsDir`，该批节点上的 Linux Workspace 即自动生效，无需修改单个 Workspace。

> [!NOTE]
> LXCFS 为可选特性，仅面向 `runc`。<TechKata>Kata</TechKata> CLH microVM 与 <TechGvisor /> 沙箱本身已隔离 `/proc` 和 `/sys`。纯 Kata 或纯 gVisor 集群切勿设置 `runtime.lxcfsDir`，宿主机缺失 `/var/lib/lxcfs` 会触发 `FailedMount`。混合集群见[混合 `runc`、Kata 和 gVisor 的集群](#mixed-runc-kata-and-gvisor-clusters)。

启用后各 Linux Workspace 挂载的视图：

| 指标 | 文件 |
| --- | --- |
| 自身内存上限 | `/proc/meminfo`、`/proc/swaps` |
| 按 CFS 配额计算的 CPU 数 | `/proc/cpuinfo`、`/proc/stat`、`/sys/devices/system/cpu/online` |
| 自身运行时长 | `/proc/uptime` |
| 自身平均负载 | `/proc/loadavg` |
| 自身 I/O 计数 | `/proc/diskstats` |

## 前提条件 {#prerequisites}

`rc` 不负责安装或拉起 LXCFS。请在每个运行 <TechLinux /> `runc` <RcWorkspacePod /> 的<KubernetesNode>节点</KubernetesNode>上自行部署，并逐节点验证（若目录非 `/var/lib/lxcfs` 请替换路径）：

<Prerequisites check="findmnt /var/lib/lxcfs
ps -o args= -C lxcfs
ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">
<Prerequisite title="每个 runc 节点在同一目录挂载 LXCFS" command="findmnt /var/lib/lxcfs">

在节点执行，确认文件系统类型为 `fuse.lxcfs`。`rc` 读取 `<dir>/proc/<file>` 与 `<dir>/sys/devices/system/cpu/online`。

</Prerequisite>
<Prerequisite title="LXCFS 启用了 --enable-cfs 与 --enable-loadavg" command="ps -o args= -C lxcfs">

在节点执行。缺少 `--enable-cfs` 时 CPU 数仍反映宿主机；缺少 `--enable-loadavg` 时 `/proc/loadavg` 仍反映节点负载。

</Prerequisite>
<Prerequisite title="LXCFS 暴露了 rc 挂载所需的全部文件" command="ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">

在节点执行，确认 `proc` 目录包含 `meminfo`、`cpuinfo`、`stat`、`uptime`、`loadavg`、`diskstats` 与 `swaps`。

</Prerequisite>
</Prerequisites>

LXCFS 会向 Linux 运行时 <KubernetesPod /> 挂载 `hostPath` 卷，因此 Workspace <KubernetesNamespace>命名空间</KubernetesNamespace>必须允许 `hostPath` 卷：`baseline` 与 `restricted` 级别的 Pod 安全准入会拒绝它们。<RcWorktree /> 热挂载不需要 `hostPath`。

> [!WARNING]
> - **宿主机缺失文件会触发 `FailedMount`。** `rc` 以 `File` 类型 `hostPath` 逐个挂载文件；若节点未提供任一文件，kubelet 会拒绝启动 Pod 并上报 `FailedMount`，不会以空文件降级启动。
> - **重启 LXCFS 会令运行中的挂载失效。** 节点上的 LXCFS 进程重启后，该节点运行中容器的挂载将断开；挂起并重启受影响的 Workspace 即可恢复。

## 启用 LXCFS {#turn-on-lxcfs}

在 <TechHelm /> 中设置 `managerConfig.config.runtime.lxcfsDir`（默认留空，即禁用）：

```yaml
managerConfig:
  config:
    runtime:
      lxcfsDir: /var/lib/lxcfs
```

### 混合 `runc`、Kata 和 gVisor 的集群 {#mixed-runc-kata-and-gvisor-clusters}

通过 `rollouts.lxcfsDir` 为 microVM 与沙箱运行时清空 `lxcfsDir`：

```diff
 managerConfig:
   config:
     runtime:
       lxcfsDir: /var/lib/lxcfs
+    rollouts:
+      lxcfsDir:
+        rules:
+          - name: disable-lxcfs-on-microvm-and-sandbox
+            matchRuntimeClasses: ["kata-*", "gvisor"]
+            value: ""
```

<details>
<summary>Kustomize 或 manager 参数（<code>RC_LXCFS_DIR</code> / <code>--lxcfs-dir</code>）</summary>

将 <RcManager>manager</RcManager> 参数 `--lxcfs-dir` 设为 LXCFS 目录。使用 Kustomize 清单时，在 manager 容器配置 `RC_LXCFS_DIR` 环境变量：

```yaml
env:
  - name: RC_LXCFS_DIR
    value: /var/lib/lxcfs
```

留空表示关闭 LXCFS（默认）。

</details>

### 影响范围 {#what-changes}

- **生效对象：** 仅作用于 <TechLinux /> <RcWorkspace /> 运行时 <KubernetesPod />。<TechWindows /> 与 Darwin Workspace、`WorkspaceEnvironment` 编辑器 Pod 以及辅助 Pod 不受影响。
- **保留卷名前缀：** `lxcfs-` 为保留前缀；若 <RcWorkspaceMount>Workspace 挂载</RcWorkspaceMount>名以 `lxcfs-` 开头，Ready 条件会报告 `ReservedMountName`。

## 已有 Workspace 的变更行为 {#existing-workspaces}

LXCFS 目录参与 <TechLinux /> <RcWorkspace /> 运行时拓扑哈希计算。配置为空时哈希不变，现有 <KubernetesPod /> 保持原状；设置、修改或清空该目录时，运行中的 Linux Workspace 按常规拓扑变更规则滚动：

| Workspace 状态 | `rc` 的处理 |
| --- | --- |
| 无活跃执行 | 删除旧运行时 Pod 并以新挂载重建，Ready 原因为 `Replacing`。 |
| 有活跃执行 | 保留当前 Pod 且保持 Ready，`Outdated` 置为 `True`（原因 `PlanChangePending`），待执行结束后自动替换。 |
| 已挂起 | 下次启动时应用新挂载。 |

替换过程中 home 卷与 Workspace 状态保持不变。

## 下一步 {#next-steps}

- [选择运行时](../runtimes/README.md#set-lxcfs-for-each-runtime)：按运行时配置 LXCFS。
- [存储与 S3 归档](../../operate/storage-archive.md)：选择 PVC 模式与归档策略。
