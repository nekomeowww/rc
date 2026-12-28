# LXCFS

This page helps you turn on <TechLXCFS />, so that tools inside a <TechLinux /> `runc` <RcWorkspace /> show the Workspace's own memory, CPUs, uptime, and load instead of the <KubernetesNode>node</KubernetesNode>'s.

Without LXCFS, a Linux Workspace reads node values from `/proc` and `/sys`. Then `free`, `top`, `nproc`, and `uptime` show the memory, CPUs, uptime, and load of the whole node. [LXCFS](https://github.com/lxc/lxcfs) is a FUSE file system that serves container-aware copies of these files.

LXCFS is a node feature. A cluster operator installs it on the `runc` nodes
and sets `runtime.lxcfsDir` once. Then every Linux Workspace on those nodes
gets it, with no change to the Workspace.

> [!NOTE]
> LXCFS is optional and for `runc` only. <TechKata>Kata</TechKata> CLH microVMs and <TechGvisor /> sandboxes already isolate `/proc` and `/sys`. On Kata or gVisor only clusters, do not set `runtime.lxcfsDir`: a missing host `/var/lib/lxcfs` causes `FailedMount`. On mixed clusters, see [Mixed `runc`, Kata, and gVisor clusters](#mixed-runc-kata-and-gvisor-clusters).

With LXCFS on, each Linux Workspace sees:

| Value | Files |
| --- | --- |
| Its own memory limit | `/proc/meminfo`, `/proc/swaps` |
| A CPU count from its CFS quota | `/proc/cpuinfo`, `/proc/stat`, `/sys/devices/system/cpu/online` |
| Its own uptime | `/proc/uptime` |
| Its own load average | `/proc/loadavg` |
| Its own I/O counters | `/proc/diskstats` |

## Prerequisites {#prerequisites}

`rc` does not install or start LXCFS. Run it yourself on every <KubernetesNode>node</KubernetesNode> that runs <TechLinux /> `runc` <RcWorkspacePod>Workspace Pods</RcWorkspacePod>, then run these checks on each of those nodes. They assume `/var/lib/lxcfs`; use your directory.

<Prerequisites check="findmnt /var/lib/lxcfs
ps -o args= -C lxcfs
ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">
<Prerequisite title="LXCFS is mounted at the same directory on every runc node" command="findmnt /var/lib/lxcfs">

Run it on the node. The file system type is `fuse.lxcfs`. `rc` reads `<dir>/proc/<file>` and `<dir>/sys/devices/system/cpu/online`.

</Prerequisite>
<Prerequisite title="LXCFS runs with --enable-cfs and --enable-loadavg" command="ps -o args= -C lxcfs">

Run it on the node. Without `--enable-cfs`, the CPU count is the node CPU count. Without `--enable-loadavg`, `/proc/loadavg` shows the node load.

</Prerequisite>
<Prerequisite title="LXCFS serves the files rc mounts" command="ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">

Run it on the node. The `proc` directory lists `meminfo`, `cpuinfo`, `stat`, `uptime`, `loadavg`, `diskstats`, and `swaps`.

</Prerequisite>
</Prerequisites>

Linux runtime <KubernetesPod>Pods</KubernetesPod> already use `hostPath` volumes for <RcWorktree /> hot mounts, so LXCFS adds no new Pod Security requirement.

> [!WARNING]
> - **A missing host file causes `FailedMount`.** `rc` mounts each file with `hostPath` type `File`. If a node does not serve a file, kubelet does not start the Pod and reports a `FailedMount` event. The Pod does not start with an empty file.
> - **An LXCFS restart breaks running mounts.** When LXCFS restarts on a node, the mounts in running containers on that node stop working. Suspend and start the affected Workspaces to get new mounts.

## Turn on LXCFS

With <TechHelm />, set `managerConfig.config.runtime.lxcfsDir` to the LXCFS directory on your `runc` <KubernetesNode>nodes</KubernetesNode>. The default is empty, which turns LXCFS off.

```yaml
managerConfig:
  config:
    runtime:
      lxcfsDir: /var/lib/lxcfs
```

### Mixed `runc`, Kata, and gVisor clusters

Clear `lxcfsDir` for microVM and sandbox runtimes with `rollouts.lxcfsDir`:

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
<summary>Kustomize or manager flag (<code>RC_LXCFS_DIR</code> / <code>--lxcfs-dir</code>)</summary>

Set the `--lxcfs-dir` <RcManager>manager</RcManager> flag to the LXCFS directory. With the Kustomize manifests, set the `RC_LXCFS_DIR` environment variable on the manager container:

```yaml
env:
  - name: RC_LXCFS_DIR
    value: /var/lib/lxcfs
```

An empty value turns LXCFS off. This is the default.

</details>

### What changes

- The setting changes only <TechLinux /> <RcWorkspace /> runtime <KubernetesPod>Pods</KubernetesPod>. <TechWindows /> and Darwin Workspaces, `WorkspaceEnvironment` editor Pods, and helper Pods do not get these mounts.
- The `lxcfs-` prefix is reserved for volume names. If a <RcWorkspaceMount>Workspace mount</RcWorkspaceMount> name starts with `lxcfs-`, the Ready reason is `ReservedMountName`.

## Existing Workspaces

The LXCFS directory is part of the runtime topology hash of a <TechLinux /> <RcWorkspace />. When the setting is empty, the hash does not change, so existing <KubernetesPod>Pods</KubernetesPod> stay as they are.

When you set, change, or clear it, each running Linux Workspace follows the normal topology rules:

| Workspace state | What `rc` does |
| --- | --- |
| No active executions | Deletes the runtime Pod and creates a new one with the new mounts. The Ready reason is `Replacing`. |
| Active executions | Keeps the Pod, and the Workspace stays Ready. `Outdated` is `True` with reason `PlanChangePending`. `rc` replaces the Pod after the executions stop. |
| Suspended | Gets the mounts when it starts again. |

The home volume and the Workspace state stay the same through the replacement.

## Next steps

- [Choose a Runtime](../runtimes/README.md#set-lxcfs-for-each-runtime): set LXCFS for each runtime.
- [Storage archives](../../operate/storage-archive.md): choose PVC modes and archives.
