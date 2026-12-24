# LXCFS for Linux Workspaces

> [!NOTE]
> LXCFS is an **optional `runc`-only feature**. Kata CLH microVMs and gVisor sandboxes already isolate `/proc` and `/sys`; omit `runtime.lxcfsDir` on Kata/gVisor-only clusters (missing host `/var/lib/lxcfs` causes `FailedMount`), or clear it per runtime via `rollouts.lxcfsDir` on mixed clusters. See [Runtimes & Isolation](runtimes.md#3-runc-with-lxcfs-and-mixed-runc--katagvisor).

Without LXCFS, a Linux Workspace reads node values from `/proc` and `/sys`. Tools such as `free`, `top`, `nproc`, and `uptime` then show the memory, CPUs, uptime, and load of the whole node, not of the Workspace.

[LXCFS](https://github.com/lxc/lxcfs) is a FUSE file system that serves container-aware copies of these files. When you enable LXCFS in `rc`, each Linux Workspace sees these values:

- Its own memory limit in `/proc/meminfo` and `/proc/swaps`.
- A CPU count from its CFS quota in `/proc/cpuinfo`, `/proc/stat`, and `/sys/devices/system/cpu/online`.
- Its own uptime in `/proc/uptime`.
- Its own load average in `/proc/loadavg`.
- Its own I/O counters in `/proc/diskstats`.

## Enable LXCFS

With Helm, set `managerConfig.config.runtime.lxcfsDir` to the LXCFS directory on your `runc` nodes (empty by default, which disables LXCFS):

```yaml
managerConfig:
  config:
    runtime:
      lxcfsDir: /var/lib/lxcfs
```

On mixed `runc` + Kata/gVisor clusters, clear `lxcfsDir` for microVM and sandbox runtimes via `rollouts.lxcfsDir`:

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
<summary>Kustomize / CLI flag configuration (<code>RC_LXCFS_DIR</code> / <code>--lxcfs-dir</code>)</summary>

Set the `--lxcfs-dir` manager flag to the LXCFS directory. With the Kustomize manifests, set the `RC_LXCFS_DIR` environment variable on the manager container:

```yaml
env:
  - name: RC_LXCFS_DIR
    value: /var/lib/lxcfs
```

An empty value disables LXCFS. This is the default.

</details>

When LXCFS is enabled, the `lxcfs-` prefix is reserved for volume names. If a Workspace mount name starts with `lxcfs-`, the Ready reason is `ReservedMountName`.

The setting changes only Linux Workspace runtime Pods. Windows and Darwin Workspaces, `WorkspaceEnvironment` editor Pods, and helper Pods do not get these mounts.

## Node requirements

> [!WARNING]
> - **Missing host file causes `FailedMount`**: `rc` mounts each file with `hostPath` type `File`. If a node does not serve a file, kubelet does not start the Pod and reports a `FailedMount` event (the Pod does not start with an empty file).
> - **LXCFS daemon restarts break running mounts**: When LXCFS restarts on a node, the mounts in running containers on that node stop working. Suspend and start the affected Workspaces to get new mounts.

<details>
<summary>LXCFS daemon setup and Pod Security notes</summary>

LXCFS must run on every node that runs Linux `runc` Workspace runtime Pods. `rc` does not install or start LXCFS.

- Start LXCFS with `--enable-cfs` and `--enable-loadavg`. Without `--enable-cfs`, the CPU count is the node CPU count. Without `--enable-loadavg`, `/proc/loadavg` shows the node load.
- Serve LXCFS at one directory that is the same on all nodes, for example `/var/lib/lxcfs`. `rc` reads `<dir>/proc/<file>` and `<dir>/sys/devices/system/cpu/online`.

Linux runtime Pods already use `hostPath` volumes for Worktree hot mounts. Thus, LXCFS adds no new Pod Security requirement.

</details>

## Existing Workspaces

<details>
<summary>Runtime topology hash and Pod replacement behavior</summary>

The LXCFS directory is part of the runtime topology hash of a Linux Workspace. When the setting is empty, the hash does not change, so existing Pods stay as they are.

When you set, change, or clear it, each running Linux Workspace follows the usual topology rules:

- If the Workspace has no active executions, `rc` deletes the runtime Pod and creates a new Pod with the new mounts. The Ready reason is `Replacing`.
- If the Workspace has active executions, `rc` keeps the Pod, and the Workspace stays Ready. The `Outdated` condition is True with reason `PlanChangePending`. `rc` replaces the Pod after the executions stop.

Suspended Workspaces get the mounts when they start again. The home volume and the Workspace state stay the same through the replacement.

</details>

**Next**: Review [Runtimes & Isolation](runtimes.md) or [Storage & S3 Archival](storage-and-archival.md).
