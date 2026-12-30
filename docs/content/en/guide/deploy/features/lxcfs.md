# LXCFS

Enabling <TechLXCFS /> mounts container-scoped `/proc` and `/sys` views into <TechLinux /> <TechRunc /> <RcWorkspace>Workspaces</RcWorkspace> so tools such as `free`, `top`, `nproc`, and `uptime` report the Workspace's own limits instead of the host <KubernetesNode>node</KubernetesNode>'s. [LXCFS](https://github.com/lxc/lxcfs) is a node-level FUSE filesystem; operators install it on `runc` nodes and set `runtime.lxcfsDir` once, and every Linux Workspace on those nodes inherits the mounts automatically.

> [!NOTE]
> LXCFS is optional and intended for `runc` only. <TechKata>Kata</TechKata> CLH microVMs and <TechGvisor /> sandboxes already isolate `/proc` and `/sys`. On Kata-only or gVisor-only clusters, leave `runtime.lxcfsDir` empty: a missing host `/var/lib/lxcfs` causes `FailedMount`. For mixed clusters, see [Mixed `runc`, Kata, and gVisor clusters](#mixed-runc-kata-and-gvisor-clusters).

Mounted views per Linux Workspace:

| Value | Files |
| --- | --- |
| Its own memory limit | `/proc/meminfo`, `/proc/swaps` |
| A CPU count from its CFS quota | `/proc/cpuinfo`, `/proc/stat`, `/sys/devices/system/cpu/online` |
| Its own uptime | `/proc/uptime` |
| Its own load average | `/proc/loadavg` |
| Its own I/O counters | `/proc/diskstats` |

## Prerequisites {#prerequisites}

`rc` does not install or manage the LXCFS daemon. Install and start LXCFS on every <KubernetesNode>node</KubernetesNode> running <TechLinux /> `runc` <RcWorkspacePod>Workspace Pods</RcWorkspacePod>, then run these checks on each node (substitute your path if not `/var/lib/lxcfs`):

<Prerequisites check="findmnt /var/lib/lxcfs
ps -o args= -C lxcfs
ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">
<Prerequisite title="LXCFS is mounted at the same directory on every runc node" command="findmnt /var/lib/lxcfs">

Run on the node. Confirm filesystem type `fuse.lxcfs`; `rc` reads `<dir>/proc/<file>` and `<dir>/sys/devices/system/cpu/online`.

</Prerequisite>
<Prerequisite title="LXCFS runs with --enable-cfs and --enable-loadavg" command="ps -o args= -C lxcfs">

Run on the node. Without `--enable-cfs`, CPU counts reflect the whole node; without `--enable-loadavg`, `/proc/loadavg` reflects host load.

</Prerequisite>
<Prerequisite title="LXCFS serves the files rc mounts" command="ls /var/lib/lxcfs/proc /var/lib/lxcfs/sys/devices/system/cpu/online">

Run on the node. Confirm `proc` exposes `meminfo`, `cpuinfo`, `stat`, `uptime`, `loadavg`, `diskstats`, and `swaps`.

</Prerequisite>
</Prerequisites>

LXCFS mounts `hostPath` volumes into Linux runtime <KubernetesPod>Pods</KubernetesPod>, so the Workspace <KubernetesNamespace>namespace</KubernetesNamespace> must allow `hostPath` volumes: the `baseline` and `restricted` Pod Security levels reject them. <RcWorktree /> hot mounts do not need `hostPath`.

> [!WARNING]
> - **A missing host file causes `FailedMount`.** `rc` mounts each file with `hostPath` type `File`. If a node does not serve a file, kubelet refuses to start the Pod and emits `FailedMount`; the Pod never starts with an empty fallback file.
> - **An LXCFS restart breaks running mounts.** Restarting LXCFS on a node invalidates active mounts inside running containers on that node. Suspend and start affected Workspaces to re-establish mounts.

## Turn on LXCFS {#turn-on-lxcfs}

Set `managerConfig.config.runtime.lxcfsDir` in <TechHelm /> (empty by default, disabling LXCFS):

```yaml
managerConfig:
  config:
    runtime:
      lxcfsDir: /var/lib/lxcfs
```

### Mixed `runc`, Kata, and gVisor clusters {#mixed-runc-kata-and-gvisor-clusters}

Clear `lxcfsDir` for microVM and sandbox runtimes via `rollouts.lxcfsDir`:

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

An empty value disables LXCFS (default).

</details>

### What changes {#what-changes}

- **Scope:** Applies only to <TechLinux /> <RcWorkspace /> runtime <KubernetesPod>Pods</KubernetesPod>. <TechWindows /> and Darwin Workspaces, `WorkspaceEnvironment` editor Pods, and helper Pods receive no LXCFS mounts.
- **Reserved mount prefix:** The `lxcfs-` volume-name prefix is reserved. A <RcWorkspaceMount>Workspace mount</RcWorkspaceMount> named `lxcfs-*` fails readiness with reason `ReservedMountName`.

## Existing Workspaces {#existing-workspaces}

The LXCFS directory is included in each <TechLinux /> <RcWorkspace />'s runtime topology hash. When unset, the hash is unchanged and running <KubernetesPod>Pods</KubernetesPod> remain untouched. Setting, changing, or clearing it follows normal topology rollover:

| Workspace state | What `rc` does |
| --- | --- |
| No active executions | Deletes the runtime Pod and creates a new one with the new mounts. The Ready reason is `Replacing`. |
| Active executions | Keeps the Pod, and the Workspace stays Ready. `Outdated` is `True` with reason `PlanChangePending`. `rc` replaces the Pod after the executions stop. |
| Suspended | Gets the mounts when it starts again. |

The home volume and Workspace state are preserved across replacement.

## Next steps {#next-steps}

- [Choose a Runtime](../runtimes/README.md#set-lxcfs-for-each-runtime): configure LXCFS per runtime.
- [Storage archives](../../operate/storage-archive.md): choose PVC modes and archives.
