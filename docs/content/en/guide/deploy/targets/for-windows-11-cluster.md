# Windows 11

Setting `spec.os: windows` runs <RcWorkspace>Workspaces</RcWorkspace> and <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> as native <TechWindows /> containers on Windows <KubernetesNode>nodes</KubernetesNode>.

::: warning Experimental and headless
Windows container Workspaces are experimental (see the [Support Matrix](../support-matrix.md)). They are headless: processes run in Windows containers without an interactive desktop session. For a desktop (DWM/DXGI capture, GUI automation, or Hyper-V GPU Partitioning), use [Windows (Virtual Kubelet)](for-windows-hyperv-cluster.md).
:::

The `rc` <RcManager>manager</RcManager> remains on <TechLinux /> (which stays the API default). When a Workspace sets `spec.os: windows`, `rc` schedules onto Windows nodes, uses Windows paths and PowerShell lifecycle scripts, and communicates with the <RcKube>supervisor</RcKube> over a local named pipe. Use this target to build and test Windows software headlessly.

## Prerequisites {#prerequisites}

- A <TechWindows /> <KubernetesNode>node</KubernetesNode> in the cluster (for attaching a Windows 11 host during development, see [Windows 11 Node Setup](for-windows-11-worker.md)).
- A Windows <RcRunnerImage>runner image</RcRunnerImage> ([Build a Windows image](#build-a-windows-image)).
- A storage driver that supports Windows and the selected node ([Storage and initialization](#storage-and-initialization)).

## Runtime contract {#runtime-contract}

| Behavior | Windows implementation |
| --- | --- |
| Runtime image | Native `rc-kube.exe` and `rcctl.exe` on `PATH`; the entrypoint runs the given argv |
| Home and transcripts | Persistent volume at `C:\home\agent` |
| Development checkout | <RcWorktree /> <KubernetesPVC /> at `C:\workspace\<mount>`; paths that are not mounted stay container-local |
| Temporary credentials | `C:\run\rc`; removed when the owning process exits |
| <RcKube>Supervisor</RcKube> connection | Owner-restricted `\\.\pipe\rc-kube` |
| Interactive processes | ConPTY, including attach and resize |
| Process cleanup | A nested Job Object per process tree; the process is assigned before it runs |
| Readiness | `rc-kube.exe health`, after lifecycle initialization succeeds |

## Build a Windows image {#build-a-windows-image}

The [Windows Dockerfile](../../../../../../docker/images/runner-windows/Dockerfile) defines a `runner` target and a derived `codex` target (see its [build instructions](../../../../../../docker/images/runner-windows/README.md)):

- Build separately from <TechLinux /> images on a runtime capable of building <TechWindows /> images.
- Images run under the container-local administrator for development tools and credential symlinks, without requesting HostProcess access.

## Configure the default image {#configure-the-default-image}

Specify a <TechWindows /> image per <RcWorkspace />, or set a cluster default in the manager:

| Install method | Setting |
| --- | --- |
| <TechHelm /> | `managerConfig.config.runtime.windowsRunnerImage` |
| Kustomize or flags | `RC_WINDOWS_RUNNER_IMAGE` or `--windows-runner-image` |

Validation and immutability rules:

- **No Linux fallback:** If neither a Windows default nor `spec.image` is set, the Workspace reports `ImageRequired`; `rc` never falls back to the <TechLinux /> runner.
- **Placement conflicts:** Conflicting OS and <KubernetesNode>node</KubernetesNode> selectors report `OSPlacementConflict`.
- **Immutable OS:** `spec.os` cannot change after creation, and an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> clone must share its source OS.

> [!NOTE]
> Upgrade runtime images together with the manager. Generated runtime <KubernetesPod>Pods</KubernetesPod> use `rc-kube health` for readiness, Linux Pods included. A changed runtime template can replace existing <RcWorkspacePod>Workspace Pods</RcWorkspacePod>, so save disposable checkout changes before you roll out the manager.

## Storage and initialization {#storage-and-initialization}

- **Storage driver:** Select a driver that supports <TechWindows /> on the target <KubernetesNode>node</KubernetesNode>. <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> current/draft promotion and <RcWorkspace /> cloning also require <KubernetesPVC /> cloning. A working <TechLinux /> NFS or local-path <KubernetesStorageClass /> does not imply Windows support, and `rc` does not install a Windows storage driver.
- **Lifecycle scripts:** Windows `lifecycle.initialize` actions run inside the supervisor container before it accepts requests so created files land in the container's writable layer (a separate init container cannot populate that layer). Scripts run in PowerShell with terminating-error handling and return the last native command's exit code—check intermediate exit codes explicitly in multi-command scripts. An exact `command` argv bypasses the shell.
- **Persistence boundary:** Pod replacement and suspension discard container-local checkouts and caches; `rc` never copies local changes back to storage. Initialize from a <RcRepository /> or retained home snapshot on start and save changes before suspending. <RcWorktree /> PVC contents survive Pod replacement, while container-local caches do not.

> [!WARNING]
> An earlier container stack failed directory renames on `hostPath` and `emptyDir` mounts. Windows-native SMB backed by NTFS has since passed directory symlink and minimal pnpm workspace tests. This does not prove compatibility with Samba servers or every <KubernetesCSI>CSI driver</KubernetesCSI>. Test clone, subpath mounts, links, and renames on your storage before you rely on it.

## Repository and Worktree mounts {#repository-and-worktree-mounts}

Windows <RcWorkspace>Workspaces</RcWorkspace> accept the same <RcRepository /> and <RcWorktree /> mount API as <TechLinux />:

- **Path rendering:** Mount paths stay relative and slash-separated (e.g., `source`) and render as `C:\workspace\source`.
- **Access modes:** Repository mounts stay read-only; writable Worktrees keep the same exclusive write access as on Linux.
- **Cross-OS Jobs & StorageClass:** Repository sync and explicit Worktree bootstrap <KubernetesJob>Jobs</KubernetesJob> still run on Linux. Use a <KubernetesStorageClass /> that supports both Linux and Windows mounts plus <KubernetesCSI /> <KubernetesPVC /> cloning for parent and child volumes. Changing the child StorageClass does not convert an existing ext4 parent into a Windows-readable filesystem.
- **Linked Worktree metadata:** Linked Worktree volumes also mount at `C:\mnt\rc\worktrees\<name>` so Git for Windows resolves existing `/mnt/rc/worktrees/...` metadata on drive C. `rc` does not rewrite metadata or reset checkouts on start.
- **Root checkouts:** Generated root checkouts initialize their branch via PowerShell in the main runtime container; Worktree readiness follows successful runtime initialization.
- **Caches & links:** Keep rebuildable stores outside mounted source directories with a separate virtual store per Worktree. Persistent `node_modules` links can break when container-local targets vanish after runtime replacement—reinstall and verify dependency resolution before reuse. CSI cloning is not an instant snapshot, and `rc` does not set per-PVC SMB directory quotas.

## Create a Windows Workspace {#create-a-windows-workspace}

Update the image and <KubernetesStorageClass /> in the [Windows sample](../../../../../../config/samples/workspaces_v1alpha1_workspace_windows.yaml), then run from the repository root in a POSIX shell:

```sh
kubectl apply -f config/samples/workspaces_v1alpha1_workspace_windows.yaml
kubectl wait workspace/windows --for=condition=Ready --timeout=180s
rcctl exec windows -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
```

The sample creates a generic runtime with `C:\workspace` as the default working directory. Application source, dependencies, build commands, and capture tools belong in the application repository (e.g., an Electron app installs its own Electron version and capture tools).

## Use `rcctl` and agent images {#use-rcctl-and-agent-images}

- **CLI flags & inheritance:** `rcctl workspace create` and `rcctl run` accept `--os windows`, `--node-selector key=value`, and repeatable `--toleration os=windows:NoSchedule`. Workspaces (and temporary runs) created from an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> inherit its OS and placement when those flags are omitted. Process lifecycle, retained transcripts, environment projection, and agent credential selection behave as on <TechLinux />.
- **Executables vs. batch shims:** The Codex image places its native executable and companion tools on `PATH`, so `rcctl exec <name> -- codex ...` runs the exact argv. `.cmd` and `.bat` scripts require an explicit shell (`cmd.exe /d /s /c ...`) or a PowerShell lifecycle script—shell-free process creation cannot launch a batch shim.

## Troubleshooting {#troubleshooting}

### Git SSH authentication fails {#git-ssh-authentication-fails}

1. Allow the <TechSSH /> Private Key <RcCredential /> on the <RcWorkspace /> and select it on the process.
2. Use an SSH remote and verify access with `git ls-remote <remote> HEAD`.
3. Git for Windows' bundled SSH can resolve home and drive-qualified `Include` paths differently from native SSH. `rc` supplies a temporary configuration containing the selected SSH fragments via `GIT_SSH_COMMAND` and deletes it on exit.
4. An explicit or inherited `GIT_SSH_COMMAND` or `GIT_SSH` takes precedence; inspect those overrides and any custom `Include` paths if authentication still fails.

### A command fails before it writes output {#a-command-fails-before-it-writes-output}

Verify version compatibility across client, controller, and runner, then inspect the process termination reason and transcript:

| Exit code | Meaning |
| --- | --- |
| `125` | Preparation failed after the transcript opened. |
| `127` | The command is missing. |
| `126` | The command cannot run. |

Fix the configuration and create a new process: retrying the same process identity returns its stored failure, whereas cancelling before launch rolls back preparation.

## What is tested {#what-is-tested}

- **Automated coverage:** Native Windows tests cover <TechWindows /> Job Object descendant cleanup, named-pipe requests, ConPTY start/resize/stop, credential lifetime, and PowerShell Unicode and failure handling. Controller tests (envtest and fake <Kubernetes /> clients) cover OS-aware <KubernetesPod /> generation and <KubernetesCRD /> OS immutability. The isolated Kind e2e suite does not include Windows <KubernetesNode>nodes</KubernetesNode> (see the [historical rendering experiment](../../../../../research/windows-electron-experiment.md)).
- **Application fixtures:** Integration fixtures belong in separate repositories and should exercise real <RcWorkspace /> <RcRepository /> and <RcWorktree /> mounts—checkout layout, dependency install, filesystem operations, reload, artifacts, and process cleanup across suspension or Pod replacement. Copying a demo into the writable layer does not test that path; the earlier Electron experiment verified native rendering and process supervision only.

## Next steps {#next-steps}

- [Windows 11 Node Setup](for-windows-11-worker.md): attach a Windows 11 node for development.
- [Windows (Virtual Kubelet)](for-windows-hyperv-cluster.md): interactive desktop session via Hyper-V.
- [Support Matrix](../support-matrix.md): feature coverage for Windows Workspaces.
