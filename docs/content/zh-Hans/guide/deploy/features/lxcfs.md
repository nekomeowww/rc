# LXCFS

本页帮助你启用 <TechLXCFS />，让 <TechLinux /> `runc` <RcWorkspace /> 中的工具显示该 Workspace 自己的内存、CPU、运行时长和负载，而不是<KubernetesNode>节点</KubernetesNode>的。

没有 LXCFS 时，Linux Workspace 会从 `/proc` 和 `/sys` 读取节点的值。于是 `free`、`top`、`nproc` 和 `uptime` 显示的是整个节点的内存、CPU、运行时长和负载。[LXCFS](https://github.com/lxc/lxcfs) 是一个 FUSE 文件系统，它提供这些文件的容器感知副本。

LXCFS 是一项节点功能。集群运维人员在 `runc` 节点上安装它，并一次性设置 `runtime.lxcfsDir`。之后这些节点上的每个 Linux Workspace 都会用上它，无需修改 Workspace。

> [!NOTE]
> LXCFS 是可选的，并且只用于 `runc`。<TechKata>Kata</TechKata> CLH microVM 和 <TechGvisor /> 沙箱本身已经隔离了 `/proc` 和 `/sys`。在只有 Kata 或 gVisor 的集群上，不要设置 `runtime.lxcfsDir`：宿主机上缺少 `/var/lib/lxcfs` 会导致 `FailedMount`。在混合集群上，见[混合 `runc`、Kata 和 gVisor 的集群](#mixed-runc-kata-and-gvisor-clusters)。

启用 LXCFS 后，每个 Linux Workspace 看到的是：

| 值 | 文件 |
| --- | --- |
| 自己的内存上限 | `/proc/meminfo`、`/proc/swaps` |
| 根据 CFS 配额计算出的 CPU 数 | `/proc/cpuinfo`、`/proc/stat`、`/sys/devices/system/cpu/online` |
| 自己的运行时长 | `/proc/uptime` |
| 自己的平均负载 | `/proc/loadavg` |
| 自己的 I/O 计数 | `/proc/diskstats` |

## 前提条件 {#prerequisites}

`rc` 不会安装或启动 LXCFS。你需要在每个运行 <TechLinux /> `runc` <RcWorkspacePod /> 的<KubernetesNode>节点</KubernetesNode>上自行运行它，然后在这些节点上逐一运行下面的检查。命令假定目录为 `/var/lib/lxcfs`，请换成你的目录。

<Prerequisites check="findmnt /var/lib/lxcfs
ps -o args= -C lxcfs
ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">
<Prerequisite title="每个 runc 节点都在同一目录挂载了 LXCFS" command="findmnt /var/lib/lxcfs">

在节点上运行。文件系统类型为 `fuse.lxcfs`。`rc` 读取 `<dir>/proc/<file>` 和 `<dir>/sys/devices/system/cpu/online`。

</Prerequisite>
<Prerequisite title="LXCFS 带 --enable-cfs 和 --enable-loadavg 运行" command="ps -o args= -C lxcfs">

在节点上运行。没有 `--enable-cfs` 时，CPU 数就是节点的 CPU 数。没有 `--enable-loadavg` 时，`/proc/loadavg` 显示的是节点负载。

</Prerequisite>
<Prerequisite title="LXCFS 提供了 rc 挂载的文件" command="ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">

在节点上运行。`proc` 目录中应有 `meminfo`、`cpuinfo`、`stat`、`uptime`、`loadavg`、`diskstats` 和 `swaps`。

</Prerequisite>
</Prerequisites>

Linux 运行时 <KubernetesPod /> 已经为 <RcWorktree /> 热挂载使用了 `hostPath` 卷，所以 LXCFS 不会带来新的 Pod Security 要求。

> [!WARNING]
> - **宿主机缺少文件会导致 `FailedMount`。** `rc` 以 `File` 类型的 `hostPath` 挂载每个文件。如果某个节点没有提供某个文件，kubelet 不会启动该 Pod，并报告一个 `FailedMount` 事件。Pod 不会带着空文件启动。
> - **LXCFS 重启会破坏正在使用的挂载。** 当某个节点上的 LXCFS 重启时，该节点上运行中容器的挂载会失效。挂起并重新启动受影响的 Workspace，以获得新的挂载。

## 启用 LXCFS {#turn-on-lxcfs}

使用 <TechHelm /> 时，把 `managerConfig.config.runtime.lxcfsDir` 设置为 `runc` <KubernetesNode>节点</KubernetesNode>上的 LXCFS 目录。默认值为空，即关闭 LXCFS。

```yaml
managerConfig:
  config:
    runtime:
      lxcfsDir: /var/lib/lxcfs
```

### 混合 `runc`、Kata 和 gVisor 的集群 {#mixed-runc-kata-and-gvisor-clusters}

用 `rollouts.lxcfsDir` 为 microVM 和沙箱运行时清空 `lxcfsDir`：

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

把 <RcManager>manager</RcManager> 参数 `--lxcfs-dir` 设置为 LXCFS 目录。使用 Kustomize 清单时，在 manager 容器上设置环境变量 `RC_LXCFS_DIR`：

```yaml
env:
  - name: RC_LXCFS_DIR
    value: /var/lib/lxcfs
```

空值表示关闭 LXCFS。这是默认值。

</details>

### 会改变什么 {#what-changes}

- 该设置只影响 <TechLinux /> <RcWorkspace /> 的运行时 <KubernetesPod />。<TechWindows /> 和 Darwin Workspace、`WorkspaceEnvironment` 编辑器 Pod 以及辅助 Pod 都不会获得这些挂载。
- `lxcfs-` 前缀保留给卷名使用。如果 <RcWorkspaceMount>Workspace 的挂载</RcWorkspaceMount>名以 `lxcfs-` 开头，Ready 的原因为 `ReservedMountName`。

## 已有的 Workspace {#existing-workspaces}

LXCFS 目录是 <TechLinux /> <RcWorkspace /> 运行时拓扑哈希的一部分。该设置为空时，哈希不变，所以已有 <KubernetesPod /> 保持原样。

当你设置、修改或清空它时，每个运行中的 Linux Workspace 都遵循常规的拓扑规则：

| Workspace 状态 | `rc` 的处理 |
| --- | --- |
| 没有活跃的执行 | 删除运行时 Pod，并用新的挂载创建一个新 Pod。Ready 的原因为 `Replacing`。 |
| 有活跃的执行 | 保留 Pod，Workspace 保持 Ready。`Outdated` 为 `True`，原因为 `PlanChangePending`。执行结束后，`rc` 替换 Pod。 |
| 已挂起 | 再次启动时获得这些挂载。 |

替换过程中，home 卷和 Workspace 状态保持不变。

## 后续步骤 {#next-steps}

- [选择运行时](../runtimes/README.md#set-lxcfs-for-each-runtime)：为每种运行时设置 LXCFS。
- [存储与 S3 归档](../../operate/storage-archive.md)：选择 PVC 模式和归档方式。
