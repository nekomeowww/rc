# Windows 11

This page helps you run <RcWorkspace>Workspaces</RcWorkspace> and <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> in <TechWindows /> containers on Windows <KubernetesNode>nodes</KubernetesNode>.

::: warning Experimental and headless
Windows container Workspaces are experimental (see the [Support Matrix](../support-matrix.md)). They are headless: processes run in Windows containers without an interactive desktop session. For a desktop (DWM/DXGI capture, GUI automation, or Hyper-V GPU Partitioning), use [Windows (Virtual Kubelet)](for-windows-hyperv-cluster.md).
:::

The `rc` manager still runs on <TechLinux />. Set `spec.os: windows` on a Workspace, and `rc` selects Windows nodes, uses Windows paths and PowerShell lifecycle scripts, and talks to the <RcKube>supervisor</RcKube> through a local named pipe. Linux stays the API default. Use this when you build or test Windows software. For a full interactive desktop session (DWM/DXGI) or Hyper-V GPU Partitioning, use [Windows (Virtual Kubelet)](for-windows-hyperv-cluster.md) instead.

## Prerequisites

- A <TechWindows /> <KubernetesNode>node</KubernetesNode> in the cluster. To attach a Windows 11 machine for development, see [Windows 11 Node Setup](for-windows-11-worker.md).
- A Windows runner image. See [Build a Windows image](#build-a-windows-image).
- A storage driver that supports Windows and the selected node. See [Storage and initialization](#storage-and-initialization).

## Runtime contract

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

## Build a Windows image

The [Windows Dockerfile](../../../../../../docker/images/runner-windows/Dockerfile) has a `runner` target and a derived `codex` target. See its [build instructions](../../../../../../docker/images/runner-windows/README.md). Build these images apart from the <TechLinux /> images, on a runtime that can build <TechWindows /> images. They use the container-local administrator for development tools and credential symlinks, and do not request HostProcess access.

## Configure the default image

Set a <TechWindows /> image on each <RcWorkspace />, or set a default in the manager:

| Install method | Setting |
| --- | --- |
| <TechHelm /> | `managerConfig.config.runtime.windowsRunnerImage` |
| Kustomize or flags | `RC_WINDOWS_RUNNER_IMAGE` or `--windows-runner-image` |

If there is no Windows default and the Workspace sets no image, the Workspace reports `ImageRequired`. `rc` never falls back to the <TechLinux /> runner. A conflict between the OS and the <KubernetesNode>node</KubernetesNode> selector reports `OSPlacementConflict`. The OS is immutable, and an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> clone must use the same OS as its source.

> [!NOTE]
> Upgrade runtime images together with the manager. Generated runtime <KubernetesPod>Pods</KubernetesPod> use `rc-kube health` for readiness, Linux Pods included. A changed runtime template can replace existing <RcWorkspacePod>Workspace Pods</RcWorkspacePod>, so save disposable checkout changes before you roll out the manager.

## Storage and initialization

Use a storage driver that supports <TechWindows /> and the selected <KubernetesNode>node</KubernetesNode>. <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> current and draft promotion and <RcWorkspace /> cloning also need <KubernetesPVC /> cloning. A <TechLinux /> NFS or local-path <KubernetesStorageClass /> that works today does not prove Windows support. `rc` does not install a Windows storage driver.

> [!WARNING]
> An earlier container stack failed directory renames on `hostPath` and `emptyDir` mounts. Windows-native SMB backed by NTFS has since passed directory symlink and minimal pnpm workspace tests. This does not prove compatibility with Samba servers or every <KubernetesCSI>CSI driver</KubernetesCSI>. Test clone, subpath mounts, links, and renames on your storage before you rely on it.

Windows `lifecycle.initialize` actions run in the supervisor container before it accepts requests. This keeps the files they create in the container's writable layer; a separate init container cannot fill that layer. Scripts run in PowerShell with terminating-error handling and return the exit code of the last native command. In a script with several native commands, check each exit code yourself. An exact `command` argv skips the shell.

Pod replacement and suspension discard the local checkout and caches. Initialize from a <RcRepository /> or a kept home snapshot on each start, and save the changes you want before you suspend. `rc` does not copy local changes back to storage. <RcWorktree /> PVC contents survive Pod replacement; container-local caches do not.

## Repository and Worktree mounts

Windows <RcWorkspace>Workspaces</RcWorkspace> accept the same <RcRepository /> and <RcWorktree /> mount API as <TechLinux />.

- Mount paths stay relative and slash-separated (for example `source`) and render as `C:\workspace\source`.
- Repository mounts stay read-only. Writable Worktrees keep the same exclusive write access as on Linux.
- Repository sync and explicit Worktree bootstrap <KubernetesJob>Jobs</KubernetesJob> still run on Linux. Use a <KubernetesStorageClass /> that supports both Linux and Windows mounts and <KubernetesCSI /> <KubernetesPVC /> cloning for the parent and child volumes. Changing the child StorageClass does not convert an existing ext4 parent into a filesystem Windows can use.
- Linked Worktree volumes also mount at `C:\mnt\rc\worktrees\<name>`, so Git for Windows can resolve their existing `/mnt/rc/worktrees/...` metadata on drive C. `rc` does not rewrite that metadata or reset the checkout on each start.
- Generated root checkouts set up their branch with PowerShell in the main runtime container. Worktree readiness follows a successful runtime initialization.

Keep rebuildable stores outside mounted source directories and use a separate virtual store per Worktree. Persistent `node_modules` links can break when their container-local targets disappear after a runtime replacement; reinstall and check dependency resolution before reuse. CSI cloning is not an instant snapshot, and `rc` does not set per-PVC SMB directory quotas.

## Create a Windows Workspace

Edit the image and <KubernetesStorageClass /> in the [Windows sample](../../../../../../config/samples/workspaces_v1alpha1_workspace_windows.yaml). Then run these commands from the repository root in a POSIX shell:

```sh
kubectl apply -f config/samples/workspaces_v1alpha1_workspace_windows.yaml
kubectl wait workspace/windows --for=condition=Ready --timeout=180s
rcctl exec windows -- powershell.exe -NoProfile -Command '$PSVersionTable.PSVersion'
```

The sample creates a generic runtime with `C:\workspace` as the default working directory. Application source, dependencies, development commands, and screenshot tools belong to the application's repository. For example, an Electron application installs its own Electron version and brings its own capture tools.

## Use `rcctl` and agent images

`rcctl workspace create` and `rcctl run` accept `--os windows`, `--node-selector key=value`, and repeated `--toleration os=windows:NoSchedule`. A <RcWorkspace /> created from an <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> inherits its OS and placement when you omit these flags. Temporary runs inherit the same defaults. Process lifecycle, kept transcripts, environment projection, and agent credential selection work as on <TechLinux />.

The Codex image puts its native executable and companion tools on `PATH`, so `rcctl exec <name> -- codex ...` runs the exact argv. `.cmd` and `.bat` scripts need an explicit shell, such as `cmd.exe /d /s /c ...`, or a PowerShell lifecycle script. Process creation without a shell cannot run a batch shim.

## Troubleshooting

### Git SSH authentication fails

1. Allow the <TechSSH /> Private Key <RcCredential /> on the <RcWorkspace /> and select it on the process.
2. Use an SSH remote and check access with `git ls-remote <remote> HEAD`.
3. Git for Windows' bundled SSH can resolve home and drive-qualified `Include` paths differently from native SSH. `rc` gives a temporary configuration with the selected SSH fragments through `GIT_SSH_COMMAND` and removes it on exit.
4. An explicit or inherited `GIT_SSH_COMMAND` or `GIT_SSH` wins. If authentication still fails, check these overrides and any custom `Include` paths.

### A command fails before it writes output

Check that the client, controller, and runner versions are compatible. Then read the process termination reason and transcript.

| Exit code | Meaning |
| --- | --- |
| `125` | Preparation failed after the transcript opened. |
| `127` | The command is missing. |
| `126` | The command cannot run. |

Fix the configuration and create a new process: retrying the same identity returns its kept failure. A cancel before launch rolls back preparation instead.

## What is tested

Tests cover <TechWindows /> Job Object descendant cleanup, named-pipe requests, ConPTY start, resize, and stop, credential lifetime, PowerShell Unicode and failure handling, OS-aware <KubernetesPod /> generation, and <KubernetesCRD /> OS immutability. Native runtime tests run on Windows. Controller tests use envtest and fake <Kubernetes /> clients. The isolated Kind e2e suite does not include Windows <KubernetesNode>nodes</KubernetesNode>. See the [historical rendering experiment](../../../../../research/windows-electron-experiment.md).

Application integration fixtures belong in separate repositories and should use real <RcWorkspace /> <RcRepository /> and <RcWorktree /> mounts: checkout layout, dependency installation, filesystem operations, source reload, artifacts, and process cleanup across suspension or Pod replacement. Copying a demo into the container's writable layer does not test that path. The earlier Electron experiment proved native rendering and process supervision only, not the Repository and Worktree mount path.

## Next steps

- [Windows 11 Node Setup](for-windows-11-worker.md): attach a Windows 11 node for development.
- [Windows (Virtual Kubelet)](for-windows-hyperv-cluster.md): a full desktop session.
- [Support Matrix](../support-matrix.md): what Windows Workspaces support.
