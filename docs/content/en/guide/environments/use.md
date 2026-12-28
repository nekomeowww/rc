# Attach and Activate Environments

Attach <RcWorkspaceEnvironment>Environments</RcWorkspaceEnvironment> to a <RcWorkspace />, activate them in a shell, and keep them up
to date. This page also covers moving a Workspace to a newer <RcEnvironmentRevision>revision</RcEnvironmentRevision>, and
inspecting and deleting Environments.

## Prerequisites {#prerequisites}

<Prerequisites check="rcctl -n <namespace> env list
kubectl -n <namespace> get workspaceenvironments
kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io">
<Prerequisite title="rcctl reaches the namespace" command="rcctl -n <namespace> env list">

`rcctl` is installed and your kubeconfig points at the cluster. See [Command Line Interface](../cli/README.md#install).

</Prerequisite>
<Prerequisite title="The Environments are Ready" command="kubectl -n <namespace> get workspaceenvironments">

The `Ready` column is `True`. See [Create and Build Environments](../environments/build.md) or [Interactive Setup](../environments/capture.md).

</Prerequisite>
<Prerequisite title="You may create Workspaces" command="kubectl -n <namespace> auth can-i create workspaces.workspaces.rc.ayaka.io">

The command prints `yes`.

</Prerequisite>
</Prerequisites>

## Attach environments to a Workspace {#attach-environments-to-a-workspace}

A <RcWorkspace /> mounts at most one <RcHomeEnvironment /> and any
number of <RcPrefixEnvironment>Prefix environments</RcPrefixEnvironment>. Name each one with `--env`. `--default-env` names the Prefix
environment that new shells activate:

```sh
rcctl -n development workspace create dev --env ubuntu-dev --env py --env node --default-env py
```

In the Workspace resource, this is `spec.environments`: each entry has a
`name` and an optional `default: true` for one Prefix environment:

```yaml
spec:
  environments:
    - name: ubuntu-dev     # Home: provides the image and the home volume
    - name: py             # Prefix
      default: true
    - name: node           # Prefix
```

An <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> must be `Ready` before a Workspace can use it. What a
Workspace gets:

- **From a Home environment:** its <RcRunnerImage>runner image</RcRunnerImage> (or captured image)
  and a <KubernetesCSIVolumeClone>clone</KubernetesCSIVolumeClone> of its home volume. Without `--storage-class` and `--size`, the
  Workspace inherits the Environment's storage. A larger `--size` is allowed.
- **From each Prefix environment:** its own clone of the Environment's volume,
  mounted read-only at `/opt/rc/envs/<name>`.

For <RcTemporaryWorkspace>temporary runs</RcTemporaryWorkspace>, `rcctl run --environment NAME` creates the Workspace from
an Environment. `rcctl env default NAME` stores a default Environment for the
current kubeconfig context and namespace, which `rcctl run` uses when you pass
no `--environment`.

To add an Environment to an existing Workspace, add it to
`spec.environments`. It pins that Environment's current <RcEnvironmentRevision>revision</RcEnvironmentRevision>, and the
change takes effect at the next <RcWorkspacePod /> start.

## Update an environment {#update-an-environment}

An <RcWorkspaceEnvironment>Environment</RcWorkspaceEnvironment> changes by new <RcEnvironmentRevision>revisions</RcEnvironmentRevision>. Existing <RcWorkspace>Workspaces</RcWorkspace> keep the
revision they pinned; new Workspaces get the current one.

| You changed | Do this | Result |
| --- | --- | --- |
| The <RcEnvSpec /> file | `rcctl env build NAME --file FILE --wait` | A new revision, built on blank storage. An EnvSpec that the current revision already has is not built again. |
| Nothing, but the last build failed for a transient reason | `rcctl env build NAME --retry --wait` | The last failed EnvSpec is built again. |
| Something by hand | `rcctl env edit NAME`, then `rcctl env commit NAME` | The <RcEnvironmentDraft>draft</RcEnvironmentDraft> starts from the current revision. The <RcEnvironmentCommit>commit</RcEnvironmentCommit> makes the next revision. |
| Only `spec.pathPrepend` or `spec.shellHooks` | `kubectl patch workspaceenvironment NAME ...` | A new revision with the same volume and new <RcActivation>activation</RcActivation>. Nothing runs again. |
| The <KubernetesConfigMap /> that `spec.envSpec` names | Edit it (for example with GitOps) | A change of its content starts a build. |

To move an existing Workspace to the new revision, see
[Move a Workspace to a newer revision](#move-a-workspace-to-a-newer-revision).

## Activate environments in a shell {#activate-environments-in-a-shell}

Activation is what a shell gets from an environment. rc works it out when the
revision is made, in this order:

1. `userSpace.tools` (installed with `mise`) and overlays (`pixi`, `proto`,
   `mise`) add their own variables and `PATH` entries, for example from
   `pixi shell-hook` or `mise env --json`;
2. the <RcEnvSpec />'s `runtime` adds variables, `PATH` entries, and a shell hook;
3. the environment's `spec.pathPrepend` and `spec.shellHooks` come last.

Plain setup steps add nothing to activation. What they change lives in your
dotfiles, which your shell reads anyway.

In a <RcWorkspace />, the <RcHomeEnvironment /> is always active. A new shell also
activates the default <RcPrefixEnvironment />. Processes started without a shell,
such as `rcctl exec dev -- python3 script.py`, get the Home environment and
the default as well.

### Switch with `enva` {#switch-with-enva}

To inspect, enter, or run commands in another mounted Prefix environment, use
`enva`:

```sh
enva list                          # every Prefix environment; * marks active ones (--json for scripts)
enva status                        # active, default, and mounted environments (--json for scripts)
enva shell node                    # start a subshell with node active (exit or Ctrl-D to leave)
enva shell py,node                 # stack multiple environments (later names layer on top)
enva run node -- npm --version     # run a single command in node without changing the current shell
enva env node                      # print POSIX export/unset statements (use with eval "$(enva env node)")
enva env node --shell fish         # fish syntax (also supports --shell pwsh and --json)
```

`enva` is installed next to `rc-kube` on `PATH`, so it works in any shell
(including `bash`, `zsh`, `sh`, `fish`, and PowerShell) and in non-interactive
`rcctl exec` commands, without shell function injection. You can also call it
as `rc-kube enva`.

### Shell startup files {#shell-startup-files}

On shell startup, `/run/rc/env/profile.sh` (and `C:\run\rc\env\profile.ps1`
on <TechWindows />) restores `PATH` after login shells reset it, and runs the shell hooks
of the Home environment and the active environments:

| Shell | How it reads the profile |
| --- | --- |
| `sh` | Through `ENV`, which <RcKube /> sets |
| `bash` | When the image's startup files source it. The rc <RcRunnerImage>runner image</RcRunnerImage> does this from `/etc/profile.d/zz-rc-env.sh` and `/etc/bash.bashrc`. With another image, add `. /run/rc/env/profile.sh` to its startup files or to your `~/.bashrc`. |
| `zsh` | Add `. /run/rc/env/profile.sh` to `~/.zshrc` |
| PowerShell (Windows) | Dot-source `C:\run\rc\env\profile.ps1` |

Edit sessions do not depend on these files: the editor's rc-kube snapshots
the files of the session, whatever shell you use.

### What is and is not isolated {#what-is-and-is-not-isolated}

Environments are not containers inside the <RcWorkspace />. They change what your
shell finds first, and nothing else:

- Activation puts directories in front of `PATH` and sets variables. Tools
  from the <RcRunnerImage>runner image</RcRunnerImage> stay visible behind them. For example, the rc runner
  image ships <TechNodejs /> and <TechPython /> 3, so when no <RcPrefixEnvironment /> overrides
  them (or after exiting an `enva shell`), `node` and `python3` fall back to
  the image's.
- Every Prefix environment of a Workspace is mounted all the time. Only
  activation changes, so a program can still use another environment by its
  full path.
- Every process of a Workspace shares the home, `/workspace`, and the network.
- A Prefix environment cannot change the system. Its `system` part never
  reaches a Workspace.

## Move a Workspace to a newer revision {#move-a-workspace-to-a-newer-revision}

A <RcWorkspace /> keeps the <RcEnvironmentRevision>revisions</RcEnvironmentRevision> it pinned. To move to a newer revision, create
a new Workspace. There is no upgrade in place yet. Keep these points in mind:

- A <RcHomeEnvironment /> is cloned into the Workspace's home, so a new Workspace
  starts from the new revision's home. Anything the old Workspace changed in
  its home is not carried over.
- Removing a <RcPrefixEnvironment /> from a Workspace and adding it back does not
  pick up a newer revision. The Workspace keeps the volume it made for that
  environment.

`rcctl workspace get` lists the pinned revisions under `Pinned environments`,
for example `dev@2 (Clone), py@3 (Clone)`. When a Home environment has a newer
revision, the Workspace's `Outdated` condition is `True` with reason
`EnvironmentAdvanced`.

## Inspect environments {#inspect-environments}

```sh
rcctl -n development env list
rcctl -n development env get py
rcctl -n development env show py              # the EnvSpec of the current revision
rcctl -n development env show py --revision 2
```

- `env list` shows each environment's scope, current <RcEnvironmentRevision>revision</RcEnvironmentRevision>, readiness, and
  latest build. An environment defined by an <RcEnvSpec /> is `False
  (AwaitingBuild)` until its first build replaces the blank revision.
- `env get` adds the image, the revisions with their EnvSpec digests,
  volumes, and images, the <RcActivation>activation</RcActivation> of the current revision, the latest
  build with the step and message that failed it, and the conditions.
  When <RcWorkspace>Workspaces</RcWorkspace> pin an older revision, it says how many. New Workspaces get the
  current one.
- `env show` prints the EnvSpec that a revision stores.

The same data is on the resource, for `kubectl` and other clients:

```sh
kubectl -n development get workspaceenvironment py -o yaml     # status.revisions, status.activation, status.build, conditions
kubectl -n development get configmap py-rev-2 -o jsonpath='{.data.envspec\.yaml}'   # the EnvSpec of revision 2
```

### Conditions {#conditions}

The conditions of a <RcWorkspaceEnvironment /> tell you what went wrong:

| Condition | Meaning |
| --- | --- |
| `Ready` | The current revision can be used by Workspaces. An environment with `spec.envSpec` is not `Ready` until its first build succeeds (reason `AwaitingBuild`, or the reason the build failed). After that, a failed rebuild leaves `Ready` `True`: the last good revision stays usable. |
| `Built` | The latest build of `spec.envSpec`, including a failed rebuild that `Ready` does not show. When it is `False`, the reason is one of `Building`, `BuildFailed`, `InvalidEnvSpec`, `EnvSpecNotFound`, `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, `OverlayOutsidePrefix`, or `EmptyPrefix`. |
| `RuntimeResolved`, `RevisionReady`, `StorageReady` | The parts of `Ready`. `Ready` copies the reason of the first of them that is `False`. |
| `Committed` | The latest `rcctl env commit`. A rejected commit reports `NoDraft`, `ActiveProcesses`, `DraftMissing`, `InvalidPendingCommit`, `UnsupportedEnvSpecFields`, `UnsupportedRuntime`, `OverlaysNeedPrefix`, or `EnvSpecConflict`. A commit that captures the system part reports `CapturingSystem`, or `CaptureFailed` (commit again to retry). |
| `DraftReady` | The <RcEnvironmentDraft>draft</RcEnvironmentDraft> volume and the editor <KubernetesPod /> of `rcctl env edit`. |
| `SystemChangesNeedImage` | The current revision of a <TechLinux /> <RcHomeEnvironment /> changes the system without an image, so Workspaces refuse it. See [Add system packages](build.md#add-system-packages). |

## Delete an environment {#delete-an-environment}

```sh
rcctl -n development env delete py
```

`env delete` removes the <RcWorkspaceEnvironment>environment</RcWorkspaceEnvironment> with its <RcEnvironmentRevision>revisions</RcEnvironmentRevision>, volumes, and <RcEnvironmentDraft>draft</RcEnvironmentDraft>.
It asks first on a terminal. Without one, it needs `--yes`.

## Next steps {#next-steps}

- [Examples](examples/README.md): complete Environments attached to Workspaces.
- [`rcctl workspace`](../cli/workspace.md): the other Workspace flags.
- [`rcctl env`](../../reference/cli/rcctl.md#rcctl-env): every Environment command and flag.
